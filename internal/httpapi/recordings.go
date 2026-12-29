package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	auditmodel "github.com/sjlit/opencc/internal/audit"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/authz"
	"github.com/sjlit/opencc/internal/recording"
)

const recordingTicketTTL = 2 * time.Minute

type recordingTicket struct {
	recordingID string
	domain      string
	principal   auth.Principal
	expiresAt   time.Time
	download    bool
}

type recordingTicketStore struct {
	mu      sync.Mutex
	tickets map[string]recordingTicket
	now     func() time.Time
}

func newRecordingTicketStore() *recordingTicketStore {
	return &recordingTicketStore{
		tickets: make(map[string]recordingTicket),
		now:     time.Now,
	}
}

func (s *recordingTicketStore) issue(principal auth.Principal, recordingID string, download bool) (string, time.Time, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", time.Time{}, err
	}
	token := "rt_" + base64.RawURLEncoding.EncodeToString(buf)
	now := s.now()
	expires := now.Add(recordingTicketTTL)
	s.mu.Lock()
	for key, item := range s.tickets {
		if !now.Before(item.expiresAt) {
			delete(s.tickets, key)
		}
	}
	s.tickets[token] = recordingTicket{
		recordingID: recordingID,
		domain:      principal.Domain,
		principal:   principal,
		expiresAt:   expires,
		download:    download,
	}
	s.mu.Unlock()
	return token, expires, nil
}

func (s *recordingTicketStore) lookup(token, recordingID string) (recordingTicket, bool) {
	if s == nil || token == "" {
		return recordingTicket{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.tickets[token]
	if !ok {
		return recordingTicket{}, false
	}
	if !s.now().Before(item.expiresAt) {
		delete(s.tickets, token)
		return recordingTicket{}, false
	}
	if item.recordingID != recordingID {
		return recordingTicket{}, false
	}
	return item, true
}

type recordingResponse struct {
	RecordingID  string `json:"recording_id"`
	Domain       string `json:"domain"`
	Node         string `json:"node"`
	CallID       string `json:"call_id"`
	LegID        string `json:"leg_id"`
	UserID       uint64 `json:"user_id,omitempty"`
	DeviceNumber string `json:"device_number,omitempty"`
	Status       string `json:"status"`
	Available    bool   `json:"available"`
	StartedAt    string `json:"started_at,omitempty"`
	StoppedAt    string `json:"stopped_at,omitempty"`
	SizeBytes    int64  `json:"size_bytes"`
	Error        string `json:"error,omitempty"`
	PurgedAt     string `json:"purged_at,omitempty"`
}

func recordingResponseFrom(rec *recording.Recording, available bool) recordingResponse {
	resp := recordingResponse{
		RecordingID:  rec.RecordingID,
		Domain:       rec.Domain,
		Node:         rec.Node,
		CallID:       rec.CallID,
		LegID:        rec.LegID,
		UserID:       rec.UserID,
		DeviceNumber: rec.DeviceNumber,
		Status:       rec.Status,
		Available:    available,
		SizeBytes:    rec.SizeBytes,
		Error:        rec.Error,
	}
	if !rec.StartedAt.IsZero() {
		resp.StartedAt = rec.StartedAt.Format(time.RFC3339)
	}
	if rec.StoppedAt != nil {
		resp.StoppedAt = rec.StoppedAt.Format(time.RFC3339)
	}
	if rec.PurgedAt != nil {
		resp.PurgedAt = rec.PurgedAt.Format(time.RFC3339)
	}
	return resp
}

func recordingRoot(cfgRecordingRoot string) string {
	return strings.TrimSpace(cfgRecordingRoot)
}

var errRecordingRootUnavailable = errors.New("recording root unavailable")

// resolveRecordingFile checks that the configured root contains a regular file
// for rec. The resolved path must stay within the canonical recording root so
// symlinks cannot escape it.
func (s *Server) resolveRecordingFile(rec *recording.Recording) (path string, available, missing bool, err error) {
	if rec == nil || s.cfg == nil {
		return "", false, false, os.ErrInvalid
	}
	root := recordingRoot(s.cfg.Recording.Root)
	if root == "" {
		return "", false, false, errRecordingRootUnavailable
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", false, false, fmt.Errorf("resolve recording root: %w", err)
	}
	rootReal, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false, false, fmt.Errorf("%w: %v", errRecordingRootUnavailable, err)
		}
		return "", false, false, fmt.Errorf("resolve recording root: %w", err)
	}
	rel := strings.TrimSpace(rec.FilePath)
	if rel == "" {
		return "", false, true, nil
	}
	clean := filepath.Clean(rel)
	if filepath.IsAbs(clean) || clean == "." || clean == ".." ||
		strings.HasPrefix(clean, ".."+string(os.PathSeparator)) {
		return "", false, false, os.ErrInvalid
	}
	full := filepath.Join(rootReal, clean)
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return full, false, true, nil
		}
		return full, false, false, err
	}
	inside, err := filepath.Rel(rootReal, resolved)
	if err != nil || inside == "." || inside == ".." || filepath.IsAbs(inside) ||
		strings.HasPrefix(inside, ".."+string(os.PathSeparator)) {
		return "", false, false, os.ErrInvalid
	}
	info, err := os.Stat(resolved)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return resolved, false, true, nil
		}
		return resolved, false, false, err
	}
	if !info.Mode().IsRegular() {
		return "", false, false, os.ErrInvalid
	}
	return resolved, true, false, nil
}

func (s *Server) writeRecordingResolveError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errRecordingRootUnavailable) || errors.Is(err, os.ErrNotExist) {
		writeError(w, http.StatusServiceUnavailable, "RECORDING_UNAVAILABLE", "recording storage is not available", requestID(r.Context()))
		return
	}
	s.logger.Error("recording storage error", "error", err, "request_id", requestID(r.Context()))
	writeError(w, http.StatusInternalServerError, "RECORDING_STORAGE_ERROR", "recording storage error", requestID(r.Context()))
}

func (s *Server) handleRecordingGet(w http.ResponseWriter, r *http.Request) {
	if s.recordings == nil {
		writeError(w, http.StatusServiceUnavailable, "RECORDING_UNAVAILABLE", "recording storage is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(r.PathValue("recording_id"))
	rec, err := s.recordings.GetRecording(r.Context(), domain, id)
	if err != nil {
		s.writeRecordingError(w, r, err)
		return
	}
	available := false
	if rec.Status != recording.StatusPurged && rec.Status != recording.StatusRecording {
		_, avail, missing, fileErr := s.resolveRecordingFile(rec)
		switch {
		case fileErr != nil:
			s.writeRecordingResolveError(w, r, fileErr)
			return
		case missing:
			if err := s.recordings.MarkRecordingMissing(r.Context(), domain, id); err == nil {
				rec.Status = recording.StatusMissing
			}
		case avail:
			available = true
			if rec.Status == recording.StatusMissing {
				rec.Status = recording.StatusCompleted
			}
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, recordingResponseFrom(rec, available))
}

type recordingTicketBody struct {
	Download bool `json:"download"`
}

func (s *Server) handleRecordingTicket(w http.ResponseWriter, r *http.Request) {
	if s.recordings == nil {
		writeError(w, http.StatusServiceUnavailable, "RECORDING_UNAVAILABLE", "recording storage is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body recordingTicketBody
	if err := decodeJSONBody(w, r, &body); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	id := strings.TrimSpace(r.PathValue("recording_id"))
	rec, err := s.recordings.GetRecording(r.Context(), domain, id)
	if err != nil {
		s.writeRecordingError(w, r, err)
		return
	}
	if rec.Status == recording.StatusPurged {
		writeError(w, http.StatusGone, "RECORDING_PURGED", "recording has been purged", requestID(r.Context()))
		return
	}
	if rec.Status == recording.StatusRecording {
		writeError(w, http.StatusConflict, "RECORDING_NOT_READY", "recording is still in progress", requestID(r.Context()))
		return
	}
	_, available, missing, fileErr := s.resolveRecordingFile(rec)
	if fileErr != nil {
		s.writeRecordingResolveError(w, r, fileErr)
		return
	}
	if missing {
		_ = s.recordings.MarkRecordingMissing(r.Context(), domain, id)
		writeError(w, http.StatusNotFound, "RECORDING_FILE_MISSING", "recording file is missing", requestID(r.Context()))
		return
	}
	if !available {
		writeError(w, http.StatusServiceUnavailable, "RECORDING_UNAVAILABLE", "recording storage is not available", requestID(r.Context()))
		return
	}
	token, expires, err := s.recordingTickets.issue(principal, id, body.Download)
	if err != nil {
		s.logger.Error("issue recording ticket failed", "recording_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "failed to issue recording ticket", requestID(r.Context()))
		return
	}
	streamURL := fmt.Sprintf("/api/v1/recordings/%s/stream?ticket=%s", id, token)
	if body.Download {
		streamURL += "&download=1"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":     token,
		"expires_at": expires,
		"stream_url": streamURL,
	})
}

func (s *Server) handleRecordingStream(w http.ResponseWriter, r *http.Request) {
	if s.recordings == nil {
		writeError(w, http.StatusServiceUnavailable, "RECORDING_UNAVAILABLE", "recording storage is not configured", requestID(r.Context()))
		return
	}
	started := time.Now()
	id := strings.TrimSpace(r.PathValue("recording_id"))
	principal, download, status, code, message := s.authenticateRecordingStream(r, id)
	if status != 0 {
		writeError(w, status, code, message, requestID(r.Context()))
		return
	}
	domain := strings.TrimSpace(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	rec, err := s.recordings.GetRecording(r.Context(), domain, id)
	if err != nil {
		s.writeRecordingError(w, r, err)
		return
	}
	if rec.Domain != domain {
		writeError(w, http.StatusNotFound, "RECORDING_NOT_FOUND", "recording not found", requestID(r.Context()))
		return
	}
	if rec.Status == recording.StatusPurged {
		writeError(w, http.StatusGone, "RECORDING_PURGED", "recording has been purged", requestID(r.Context()))
		return
	}
	if rec.Status == recording.StatusRecording {
		writeError(w, http.StatusConflict, "RECORDING_NOT_READY", "recording is still in progress", requestID(r.Context()))
		return
	}
	path, available, missing, fileErr := s.resolveRecordingFile(rec)
	if fileErr != nil {
		s.writeRecordingResolveError(w, r, fileErr)
		return
	}
	if missing {
		_ = s.recordings.MarkRecordingMissing(r.Context(), domain, id)
		writeError(w, http.StatusNotFound, "RECORDING_FILE_MISSING", "recording file is missing", requestID(r.Context()))
		return
	}
	if !available {
		writeError(w, http.StatusServiceUnavailable, "RECORDING_UNAVAILABLE", "recording storage is not available", requestID(r.Context()))
		return
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			_ = s.recordings.MarkRecordingMissing(r.Context(), domain, id)
			writeError(w, http.StatusNotFound, "RECORDING_FILE_MISSING", "recording file is missing", requestID(r.Context()))
			return
		}
		s.logger.Error("open recording file failed", "recording_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "failed to open recording file", requestID(r.Context()))
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "RECORDING_FILE_MISSING", "recording file is missing", requestID(r.Context()))
		return
	}
	if wantDownload(r) {
		download = "1"
	}
	disposition := "inline"
	if download == "1" {
		disposition = "attachment"
	}
	filename := safeRecordingFilename(id)
	w.Header().Set("Content-Type", "audio/wav")
	w.Header().Set("Content-Disposition", fmt.Sprintf("%s; filename=%q", disposition, filename))
	w.Header().Set("Cache-Control", "private, no-store")
	sw := &statusWriter{ResponseWriter: w}
	http.ServeContent(sw, r, filename, info.ModTime(), file)
	finalStatus := sw.status
	if finalStatus == 0 {
		finalStatus = http.StatusOK
	}
	s.enqueueExplicitAudit(r, principal, r.Method, "/api/v1/recordings/"+id+"/stream", finalStatus, time.Since(started))
}

func wantDownload(r *http.Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("download"))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

func safeRecordingFilename(id string) string {
	var b strings.Builder
	for _, r := range id {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	name := b.String()
	if name == "" {
		name = "recording"
	}
	return name + ".wav"
}

func (s *Server) authenticateRecordingStream(r *http.Request, recordingID string) (principal auth.Principal, download string, status int, code, message string) {
	if ticket := strings.TrimSpace(r.URL.Query().Get("ticket")); ticket != "" {
		item, ok := s.recordingTickets.lookup(ticket, recordingID)
		if !ok {
			return auth.Principal{}, "", http.StatusUnauthorized, "RECORDING_TICKET_INVALID", "invalid or expired recording ticket"
		}
		if s.authService == nil {
			return auth.Principal{}, "", http.StatusUnauthorized, "UNAUTHORIZED", "authentication is not configured"
		}
		principal, err := s.authService.PrincipalBySession(r.Context(), item.principal.SessionID)
		if err != nil {
			return auth.Principal{}, "", http.StatusUnauthorized, "UNAUTHORIZED", "recording session is no longer valid"
		}
		if principal.Domain != item.domain {
			return auth.Principal{}, "", http.StatusForbidden, "FORBIDDEN", "recording ticket domain mismatch"
		}
		if !principal.HasPermission(authz.PermRecordCdrRecording) {
			return auth.Principal{}, "", http.StatusForbidden, "FORBIDDEN", "permission required"
		}
		download = ""
		if item.download || wantDownload(r) {
			download = "1"
		}
		return principal, download, 0, "", ""
	}
	if s.authService == nil {
		return auth.Principal{}, "", http.StatusUnauthorized, "UNAUTHORIZED", "authentication required"
	}
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(strings.ToLower(raw), "bearer ") {
		return auth.Principal{}, "", http.StatusUnauthorized, "UNAUTHORIZED", "authentication required"
	}
	token := strings.TrimSpace(raw[len("Bearer "):])
	principal, err := s.authService.Authenticate(r.Context(), token)
	if err != nil {
		return auth.Principal{}, "", http.StatusUnauthorized, "UNAUTHORIZED", "invalid access token"
	}
	if !principal.HasPermission(authz.PermRecordCdrRecording) {
		return auth.Principal{}, "", http.StatusForbidden, "FORBIDDEN", "permission required"
	}
	if wantDownload(r) {
		download = "1"
	}
	return principal, download, 0, "", ""
}

func (s *Server) writeRecordingError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, recording.ErrRecordingNotFound) {
		writeError(w, http.StatusNotFound, "RECORDING_NOT_FOUND", "recording not found", requestID(r.Context()))
		return
	}
	s.logger.Error("recording operation failed", "error", err, "request_id", requestID(r.Context()))
	writeError(w, http.StatusInternalServerError, "RECORDING_STORE_ERROR", "recording store failed", requestID(r.Context()))
}

func (s *Server) enqueueExplicitAudit(r *http.Request, principal auth.Principal, method, path string, status int, duration time.Duration) {
	if s == nil || s.audit == nil || s.auditCh == nil {
		return
	}
	entry := auditmodel.Log{
		RequestID:  requestID(r.Context()),
		UserID:     principal.UserID,
		Username:   principal.Username,
		Domain:     principal.Domain,
		Method:     method,
		Path:       truncateAudit(path, 512),
		Status:     status,
		RemoteAddr: truncateAudit(r.RemoteAddr, 64),
		UserAgent:  truncateAudit(r.UserAgent(), 255),
		DurationMS: int(duration.Milliseconds()),
	}
	select {
	case s.auditCh <- entry:
	case <-s.auditStop:
	default:
		s.logger.Warn("audit queue full; dropping explicit entry", "path", entry.Path)
	}
}
