package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/events"
	"github.com/sjlit/opencc/internal/push"
)

type wsTestFrame struct {
	Op       string          `json:"op"`
	ID       string          `json:"id"`
	Type     string          `json:"type"`
	Code     string          `json:"code"`
	Revision uint64          `json:"revision"`
	Data     json.RawMessage `json:"data"`
}

func readWSFrame(t *testing.T, conn *websocket.Conn) wsTestFrame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	typ, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read websocket frame: %v", err)
	}
	if typ != websocket.MessageText {
		t.Fatalf("unexpected websocket message type %v", typ)
	}
	var frame wsTestFrame
	if err := json.Unmarshal(data, &frame); err != nil {
		t.Fatalf("decode frame %s: %v", data, err)
	}
	return frame
}

func writeWSFrame(t *testing.T, conn *websocket.Conn, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := conn.Write(ctx, websocket.MessageText, data); err != nil {
		t.Fatalf("write websocket frame: %v", err)
	}
}

func TestEventPushEndToEnd(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	broker := events.NewMemoryBroker(64)
	hub := push.NewHub(push.HubOptions{Broker: broker, Logger: logger})
	hub.RegisterSnapshot(events.TypeDeviceState, push.SnapshotProviderFunc(
		func(context.Context, string, string, events.Filter) (push.Snapshot, error) {
			return push.Snapshot{
				Items:    []json.RawMessage{json.RawMessage(`{"user_id":1,"acd_state":"available","revision":5}`)},
				Revision: 5,
			}, nil
		},
	))
	if err := hub.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	tickets := push.NewTicketStore(time.Minute)
	server := New(Deps{
		Config:  config.Default(),
		Logger:  logger,
		Auth:    &fakeAuthService{},
		Push:    hub,
		Tickets: tickets,
	})
	httpServer := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		hub.Close()
		_ = broker.Close()
		httpServer.Close()
	})

	// Ticket issuance requires an authenticated principal.
	resp, err := http.Post(httpServer.URL+"/api/v1/events/tickets", "application/json", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated ticket status = %d", resp.StatusCode)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/events/tickets", nil)
	req = authorizeTestRequest(req, "example.com")
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("ticket status = %d: %s", rec.Code, rec.Body.String())
	}
	var ticketResp struct {
		Ticket    string    `json:"ticket"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ticketResp); err != nil {
		t.Fatal(err)
	}
	if ticketResp.Ticket == "" || ticketResp.ExpiresAt.Before(time.Now()) {
		t.Fatalf("unexpected ticket response: %+v", ticketResp)
	}

	// Missing ticket is rejected with a JSON 401.
	resp, err = http.Get(httpServer.URL + "/api/v1/events/ws")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing ticket status = %d", resp.StatusCode)
	}

	wsURL := "ws" + strings.TrimPrefix(httpServer.URL, "http") +
		"/api/v1/events/ws?ticket=" + ticketResp.Ticket
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, dialResp, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		status := 0
		if dialResp != nil {
			status = dialResp.StatusCode
		}
		t.Fatalf("websocket dial failed (status %d): %v", status, err)
	}
	t.Cleanup(func() { _ = conn.Close(websocket.StatusNormalClosure, "") })

	// The ticket is single use.
	resp, err = http.Get(httpServer.URL + "/api/v1/events/ws?ticket=" + ticketResp.Ticket)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("reused ticket status = %d", resp.StatusCode)
	}

	writeWSFrame(t, conn, map[string]any{
		"op": "subscribe", "id": "calls", "types": []string{"call.*"},
		"filter": map[string]any{"user_ids": []uint64{1}},
	})
	if frame := readWSFrame(t, conn); frame.Op != "ack" || frame.ID != "calls" {
		t.Fatalf("unexpected call subscribe ack: %+v", frame)
	}
	event, err := events.NewEvent(events.TypeCallAnswered, "example.com", events.CallAnswered{
		CallID: "call-1", UserID: 1, DeviceNumber: "1001", LegID: "leg-1",
		QueueName: "sales", AnsweredAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := broker.Publish(context.Background(), event); err != nil {
		t.Fatal(err)
	}
	eventFrame := readWSFrame(t, conn)
	if eventFrame.Op != "event" || eventFrame.Type != events.TypeCallAnswered || eventFrame.ID != event.ID {
		t.Fatalf("unexpected event frame: %+v", eventFrame)
	}

	writeWSFrame(t, conn, map[string]any{
		"op": "subscribe", "id": "state", "types": []string{"device.state.changed"},
		"filter": map[string]any{"user_ids": []uint64{1}}, "interval_ms": 1000,
	})
	if frame := readWSFrame(t, conn); frame.Op != "ack" || frame.ID != "state" {
		t.Fatalf("unexpected state subscribe ack: %+v", frame)
	}
	snapshot := readWSFrame(t, conn)
	if snapshot.Op != "snapshot" || snapshot.Revision != 5 || snapshot.Type != events.TypeDeviceState {
		t.Fatalf("unexpected snapshot frame: %+v", snapshot)
	}

	writeWSFrame(t, conn, map[string]any{
		"op": "subscribe", "id": "bad", "types": []string{"nope.event"},
	})
	if frame := readWSFrame(t, conn); frame.Op != "error" || frame.Code != "INVALID_TYPE" {
		t.Fatalf("unexpected error frame: %+v", frame)
	}
	writeWSFrame(t, conn, map[string]any{"op": "unsubscribe", "id": "calls"})
	if frame := readWSFrame(t, conn); frame.Op != "unsubscribed" || frame.ID != "calls" {
		t.Fatalf("unexpected unsubscribed frame: %+v", frame)
	}
	if err := conn.Close(websocket.StatusNormalClosure, "done"); err != nil {
		t.Fatalf("close websocket: %v", err)
	}
}

func TestEventPushUnavailable(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := New(Deps{Config: config.Default(), Logger: logger, Auth: &fakeAuthService{}})
	req, _ := http.NewRequest(http.MethodPost, "/api/v1/events/tickets", nil)
	req = authorizeTestRequest(req, "example.com")
	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ticket status = %d: %s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/api/v1/events/ws?ticket=x", nil)
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("ws status = %d: %s", rec.Code, rec.Body.String())
	}
}
