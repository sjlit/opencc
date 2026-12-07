package telephony

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
)

var (
	ErrCallNotFound    = errors.New("call not found")
	ErrCallNotActive   = errors.New("call has no active legs")
	ErrNodeUnavailable = errors.New("esl node is not available")
)

// CallService is the write-side call control API. New commands should be added
// here only when they have a real caller.
type CallService interface {
	Hangup(ctx context.Context, key CallKey, cause string) error
}

type Service struct {
	calls  *Manager
	nodes  *esl.NodeManager
	logger *slog.Logger
}

func NewService(calls *Manager, nodes *esl.NodeManager, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{calls: calls, nodes: nodes, logger: logger}
}

func (s *Service) Hangup(ctx context.Context, key CallKey, cause string) error {
	if s.calls == nil || s.nodes == nil {
		return ErrNodeUnavailable
	}
	call, ok := s.calls.Get(key)
	if !ok {
		return ErrCallNotFound
	}
	info := call.Snapshot()
	if info.State == StateClosed.String() {
		return ErrCallNotFound
	}

	node, ok := s.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return ErrNodeUnavailable
	}
	cause = strings.TrimSpace(cause)
	if cause == "" {
		cause = "NORMAL_CLEARING"
	}

	// Hanging up the primary leg ends the call. Avoid sending one command per
	// leg: a fast bridge teardown would make the following commands fail and
	// turn a successful hangup into an error response.
	var target *LegInfo
	for i := range info.LegDetails {
		leg := &info.LegDetails[i]
		if leg.State == string(LegDestroy) || leg.State == string(LegHangup) {
			continue
		}
		if leg.Primary {
			target = leg
			break
		}
		if target == nil {
			target = leg
		}
	}
	if target == nil {
		return ErrCallNotActive
	}
	if err := node.Hangup(ctx, target.ID, cause); err != nil {
		return fmt.Errorf("hangup leg %s: %w", target.ID, err)
	}
	s.logger.Info("hangup requested", "call_id", key.ID, "node", key.Node, "leg", target.ID, "cause", cause)
	return nil
}
