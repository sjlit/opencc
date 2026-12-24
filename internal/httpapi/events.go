package httpapi

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/sjlit/opencc/internal/push"
)

const (
	maxEventWSFrameBytes = 64 * 1024
	eventWSWriteTimeout  = 10 * time.Second
	eventWSHeartbeat     = 20 * time.Second
)

func (s *Server) notifyDirectoryChanged(domain string) {
	if s == nil || s.directoryNotifier == nil {
		return
	}
	s.directoryNotifier.NotifyUserDirectoryChanged(domain)
}

func (s *Server) disconnectPushSession(sessionID, reason string) {
	if s == nil || s.push == nil {
		return
	}
	s.push.DisconnectSession(sessionID, reason)
}

func (s *Server) disconnectPushRole(roleID uint64, reason string) {
	if s == nil || s.push == nil {
		return
	}
	s.push.DisconnectRole(roleID, reason)
}

func (s *Server) disconnectPushUser(userID uint64, exceptSessionID, reason string) {
	if s == nil || s.push == nil {
		return
	}
	s.push.DisconnectUser(userID, exceptSessionID, reason)
}

func (s *Server) handleEventTicket(w http.ResponseWriter, r *http.Request) {
	if s.push == nil || s.tickets == nil {
		writeError(w, http.StatusServiceUnavailable, "PUSH_UNAVAILABLE", "event push is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	ticket, expires, err := s.tickets.Issue(principal)
	if err != nil {
		s.logger.Error("issue event push ticket failed", "user_id", principal.UserID, "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "failed to issue ticket", requestID(r.Context()))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{
		"ticket":     ticket,
		"expires_at": expires,
	})
}

func (s *Server) handleEventWS(w http.ResponseWriter, r *http.Request) {
	if s.push == nil || s.tickets == nil {
		writeError(w, http.StatusServiceUnavailable, "PUSH_UNAVAILABLE", "event push is not configured", requestID(r.Context()))
		return
	}
	ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
	principal, ok := s.tickets.Consume(ticket)
	if !ok {
		writeError(w, http.StatusUnauthorized, "UNAUTHORIZED", "invalid or expired event push ticket", requestID(r.Context()))
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		s.logger.Debug("event websocket accept failed",
			"user_id", principal.UserID,
			"domain", principal.Domain,
			"error", err,
		)
		return
	}
	conn.SetReadLimit(maxEventWSFrameBytes)

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	client, err := s.push.Connect(ctx, principal)
	if err != nil {
		_ = conn.CloseNow()
		return
	}
	defer client.Close()

	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		s.eventWSWriter(ctx, cancel, conn, client)
	}()

	for {
		msgType, data, readErr := conn.Read(ctx)
		if readErr != nil {
			break
		}
		if msgType != websocket.MessageText {
			// Feed malformed input so the hub returns the standard error frame.
			client.HandleFrame(ctx, []byte("{"))
			continue
		}
		client.HandleFrame(ctx, data)
	}
	cancel()
	client.Close()
	<-writerDone
	_ = conn.Close(websocket.StatusNormalClosure, "")
}

func closeEventWS(conn *websocket.Conn, code int, reason string) {
	if code == push.CloseTryAgainLater {
		// A slow consumer may not read the close frame; do not wait for the
		// library's close handshake timeout on a connection we are evicting.
		_ = conn.CloseNow()
		return
	}
	if code == 0 {
		code = push.CloseNormal
	}
	_ = conn.Close(websocket.StatusCode(code), reason)
}

func (s *Server) eventWSWriter(ctx context.Context, cancel context.CancelFunc, conn *websocket.Conn, client *push.Client) {
	heartbeat := time.NewTicker(eventWSHeartbeat)
	defer heartbeat.Stop()
	closeFromDone := func() bool {
		select {
		case <-client.Done():
			code, reason := client.CloseInfo()
			closeEventWS(conn, code, reason)
			cancel()
			return true
		default:
			return false
		}
	}
	for {
		if closeFromDone() {
			return
		}
		select {
		case <-ctx.Done():
			_ = conn.CloseNow()
			return
		case <-client.Done():
			code, reason := client.CloseInfo()
			closeEventWS(conn, code, reason)
			cancel()
			return
		case frame := <-client.Outbound():
			writeCtx, writeCancel := context.WithTimeout(ctx, eventWSWriteTimeout)
			err := conn.Write(writeCtx, websocket.MessageText, frame)
			writeCancel()
			if err != nil {
				cancel()
				client.Close()
				_ = conn.CloseNow()
				return
			}
		case <-heartbeat.C:
			pingCtx, pingCancel := context.WithTimeout(ctx, eventWSWriteTimeout)
			err := conn.Ping(pingCtx)
			pingCancel()
			if err != nil {
				cancel()
				client.Close()
				_ = conn.CloseNow()
				return
			}
		}
	}
}
