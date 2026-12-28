package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/recording"
)

type recordingTicketResponse struct {
	Ticket    string    `json:"ticket"`
	ExpiresAt time.Time `json:"expires_at"`
	StreamURL string    `json:"stream_url"`
}

type fakeRecordingStore struct {
	records map[string]*recording.Recording
	missing []string
}

func (f *fakeRecordingStore) GetRecording(_ context.Context, domain, id string) (*recording.Recording, error) {
	rec, ok := f.records[domain+"/"+id]
	if !ok {
		return nil, recording.ErrRecordingNotFound
	}
	copy := *rec
	return &copy, nil
}

func (f *fakeRecordingStore) MarkRecordingMissing(_ context.Context, domain, id string) error {
	f.missing = append(f.missing, domain+"/"+id)
	if rec := f.records[domain+"/"+id]; rec != nil {
		rec.Status = recording.StatusMissing
	}
	return nil
}

func newRecordingsTestServer(t *testing.T, root string, records []*recording.Recording) (*Server, *fakeRecordingStore) {
	t.Helper()
	cfg := config.Default()
	cfg.Recording.Root = root
	cfg.Recording.Enabled = true
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	fake := &fakeRecordingStore{records: make(map[string]*recording.Recording)}
	for _, rec := range records {
		fake.records[rec.Domain+"/"+rec.RecordingID] = rec
	}
	server := New(Deps{
		Config:     cfg,
		Logger:     logger,
		Auth:       &fakeAuthService{principal: testPrincipal("example.com", "admin", "1001")},
		Recordings: fake,
	})
	return server, fake
}

func writeRecordingFixture(t *testing.T, root, rel string) {
	t.Helper()
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("RIFF12345678WAVE"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRecordingMetadataAndTicketPlayback(t *testing.T) {
	root := t.TempDir()
	rel := "example.com/fs1/20261221/call-1/rec-1.wav"
	writeRecordingFixture(t, root, rel)
	rec := &recording.Recording{
		RecordingID: "rec-1", Domain: "example.com", Node: "fs1", CallID: "call-1",
		LegID: "leg-1", FilePath: rel, Status: recording.StatusCompleted,
		StartedAt: time.Now().Add(-time.Minute), SizeBytes: 16,
	}
	server, fake := newRecordingsTestServer(t, root, []*recording.Recording{rec})

	// Metadata
	req := httptest.NewRequest(http.MethodGet, "/api/v1/recordings/rec-1", nil)
	req = authorizeTestRequest(req, "example.com")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("metadata status = %d: %s", recorder.Code, recorder.Body.String())
	}
	var meta recordingResponse
	if err := decodeAPIData(t, recorder, &meta); err != nil {
		t.Fatal(err)
	}
	if !meta.Available || meta.RecordingID != "rec-1" || meta.Status != recording.StatusCompleted {
		t.Fatalf("unexpected metadata: %+v", meta)
	}

	// Cross-domain is 404.
	req = authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/recordings/rec-1", nil), "other.com")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "RECORDING_NOT_FOUND") {
		t.Fatalf("cross-domain metadata: %d %s", recorder.Code, recorder.Body.String())
	}

	// Ticket requires auth (through handler principal) and returns a stream URL.
	req = authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/recordings/rec-1/ticket", strings.NewReader(`{}`)), "example.com")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("ticket status = %d: %s", recorder.Code, recorder.Body.String())
	}
	var ticket recordingTicketResponse
	if err := decodeAPIData(t, recorder, &ticket); err != nil {
		t.Fatal(err)
	}
	if ticket.Ticket == "" || !strings.Contains(ticket.StreamURL, "ticket=") {
		t.Fatalf("unexpected ticket: %+v", ticket)
	}

	// Stream via ticket supports Range and is reusable for seeking.
	for _, run := range []int{1, 2} {
		req = httptest.NewRequest(http.MethodGet, ticket.StreamURL, nil)
		req.Header.Set("Range", "bytes=0-3")
		recorder = httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, req)
		if recorder.Code != http.StatusPartialContent {
			t.Fatalf("stream #%d status = %d: %s", run, recorder.Code, recorder.Body.String())
		}
		if recorder.Body.String() != "RIFF" {
			t.Fatalf("stream #%d body = %q", run, recorder.Body.String())
		}
		if recorder.Header().Get("Content-Type") != "audio/wav" {
			t.Fatalf("content-type = %q", recorder.Header().Get("Content-Type"))
		}
		if !strings.HasPrefix(recorder.Header().Get("Content-Disposition"), "inline;") {
			t.Fatalf("disposition = %q", recorder.Header().Get("Content-Disposition"))
		}
	}

	// Download ticket returns attachment disposition.
	req = authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/recordings/rec-1/ticket", strings.NewReader(`{"download":true}`)), "example.com")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("download ticket status = %d", recorder.Code)
	}
	if err := decodeAPIData(t, recorder, &ticket); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodGet, ticket.StreamURL, nil)
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK || !strings.HasPrefix(recorder.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatalf("download stream: %d disposition=%q", recorder.Code, recorder.Header().Get("Content-Disposition"))
	}

	// Expired ticket is rejected.
	server.recordingTickets.now = func() time.Time { return time.Now().Add(10 * time.Minute) }
	req = httptest.NewRequest(http.MethodGet, ticket.StreamURL, nil)
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "RECORDING_TICKET_INVALID") {
		t.Fatalf("expired ticket: %d %s", recorder.Code, recorder.Body.String())
	}

	// Missing ticket file marks the row missing.
	server.recordingTickets.now = time.Now
	if err := os.Remove(filepath.Join(root, rel)); err != nil {
		t.Fatal(err)
	}
	req = authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/recordings/rec-1/ticket", strings.NewReader(`{}`)), "example.com")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "RECORDING_FILE_MISSING") {
		t.Fatalf("missing file ticket: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.missing) == 0 {
		t.Fatal("missing file did not mark recording missing")
	}
}

func TestRecordingTicketErrors(t *testing.T) {
	root := t.TempDir()
	server, _ := newRecordingsTestServer(t, root, []*recording.Recording{
		{RecordingID: "in-progress", Domain: "example.com", FilePath: "x.wav", Status: recording.StatusRecording},
		{RecordingID: "purged", Domain: "example.com", FilePath: "y.wav", Status: recording.StatusPurged},
		{RecordingID: "missing", Domain: "example.com", FilePath: "gone.wav", Status: recording.StatusCompleted},
	})

	cases := []struct {
		id       string
		wantCode int
		wantErr  string
	}{
		{"in-progress", http.StatusConflict, "RECORDING_NOT_READY"},
		{"purged", http.StatusGone, "RECORDING_PURGED"},
		{"missing", http.StatusNotFound, "RECORDING_FILE_MISSING"},
		{"absent", http.StatusNotFound, "RECORDING_NOT_FOUND"},
	}
	for _, tc := range cases {
		req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/recordings/"+tc.id+"/ticket", strings.NewReader(`{}`)), "example.com")
		recorder := httptest.NewRecorder()
		server.Handler().ServeHTTP(recorder, req)
		if recorder.Code != tc.wantCode || !strings.Contains(recorder.Body.String(), tc.wantErr) {
			t.Errorf("%s: status=%d body=%s", tc.id, recorder.Code, recorder.Body.String())
		}
	}

	// Missing generic error path from the store.
	server.recordings = nil
	req := authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/recordings/rec-1", nil), "example.com")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "RECORDING_UNAVAILABLE") {
		t.Fatalf("unconfigured metadata: %d %s", recorder.Code, recorder.Body.String())
	}
}

func TestRecordingStorageErrorsDoNotMarkMissing(t *testing.T) {
	// Missing root is storage unavailability, not a missing recording file.
	root := filepath.Join(t.TempDir(), "not-mounted")
	rec := &recording.Recording{
		RecordingID: "rec-1", Domain: "example.com", Node: "fs1", CallID: "call-1",
		LegID: "leg-1", FilePath: "example.com/fs1/20261221/call-1/rec-1.wav",
		Status: recording.StatusCompleted,
	}
	server, fake := newRecordingsTestServer(t, root, []*recording.Recording{rec})
	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/recordings/rec-1/ticket", strings.NewReader(`{}`)), "example.com")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "RECORDING_UNAVAILABLE") {
		t.Fatalf("missing root ticket: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.missing) != 0 {
		t.Fatalf("storage error must not mark missing: %v", fake.missing)
	}
	req = authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/recordings/rec-1", nil), "example.com")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusServiceUnavailable || !strings.Contains(recorder.Body.String(), "RECORDING_UNAVAILABLE") {
		t.Fatalf("missing root metadata: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.missing) != 0 {
		t.Fatalf("metadata storage error must not mark missing: %v", fake.missing)
	}

	// A symlink inside the root escaping to another file is rejected instead
	// of being served or marked missing.
	root = t.TempDir()
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "secret.wav")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	rel := "example.com/fs1/20261221/call-1/rec-1.wav"
	linkPath := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(linkPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, linkPath); err != nil {
		t.Fatal(err)
	}
	server, fake = newRecordingsTestServer(t, root, []*recording.Recording{{
		RecordingID: "rec-1", Domain: "example.com", Node: "fs1", CallID: "call-1",
		LegID: "leg-1", FilePath: rel, Status: recording.StatusCompleted,
	}})
	req = authorizeTestRequest(httptest.NewRequest(http.MethodGet, "/api/v1/recordings/rec-1", nil), "example.com")
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusInternalServerError || !strings.Contains(recorder.Body.String(), "RECORDING_STORAGE_ERROR") {
		t.Fatalf("symlink escape metadata: %d %s", recorder.Code, recorder.Body.String())
	}
	if len(fake.missing) != 0 {
		t.Fatalf("symlink escape must not mark missing: %v", fake.missing)
	}
}

func TestRecordingTicketRevalidatesCurrentPermissionAndSession(t *testing.T) {
	root := t.TempDir()
	rel := "example.com/fs1/20261221/call-1/rec-1.wav"
	writeRecordingFixture(t, root, rel)
	rec := &recording.Recording{
		RecordingID: "rec-1", Domain: "example.com", Node: "fs1", CallID: "call-1",
		LegID: "leg-1", FilePath: rel, Status: recording.StatusCompleted,
		StartedAt: time.Now().Add(-time.Minute), SizeBytes: 16,
	}
	server, _ := newRecordingsTestServer(t, root, []*recording.Recording{rec})
	authSvc := server.authService.(*fakeAuthService)

	req := authorizeTestRequest(httptest.NewRequest(http.MethodPost, "/api/v1/recordings/rec-1/ticket", strings.NewReader(`{}`)), "example.com")
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("ticket status = %d: %s", recorder.Code, recorder.Body.String())
	}
	var ticket recordingTicketResponse
	if err := decodeAPIData(t, recorder, &ticket); err != nil {
		t.Fatal(err)
	}

	// Revoking the recording permission must invalidate an already-issued ticket.
	authSvc.principal = testPrincipal("example.com", "agent", "1001")
	req = httptest.NewRequest(http.MethodGet, ticket.StreamURL, nil)
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusForbidden || !strings.Contains(recorder.Body.String(), "FORBIDDEN") {
		t.Fatalf("revoked ticket stream: %d %s", recorder.Code, recorder.Body.String())
	}

	// A revoked session/disabled account must also invalidate the ticket.
	authSvc.principal = testPrincipal("example.com", "admin", "1001")
	authSvc.principalErr = auth.ErrTokenInvalid
	req = httptest.NewRequest(http.MethodGet, ticket.StreamURL, nil)
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusUnauthorized || !strings.Contains(recorder.Body.String(), "UNAUTHORIZED") {
		t.Fatalf("invalid session ticket stream: %d %s", recorder.Code, recorder.Body.String())
	}

	// Restoring the session still works (ticket stays reusable for seeking).
	authSvc.principalErr = nil
	req = httptest.NewRequest(http.MethodGet, ticket.StreamURL, nil)
	recorder = httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, req)
	if recorder.Code != http.StatusOK {
		t.Fatalf("restored ticket stream: %d %s", recorder.Code, recorder.Body.String())
	}
}
