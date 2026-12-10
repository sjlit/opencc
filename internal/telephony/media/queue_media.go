package media

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type CallKey = types.CallKey

var (
	ErrNodeUnavailable = types.ErrNodeUnavailable
	ErrInvalidArgument = types.ErrInvalidArgument
)

var (
	mediaLegPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	mediaSoundPattern  = regexp.MustCompile(`^[A-Za-z0-9_./:@%+\-~]{1,255}$`)
	mediaEnginePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	mediaVoicePattern  = regexp.MustCompile(`^[A-Za-z0-9_.:+\-]{0,64}$`)
)

// QueueMedia plays and stops queue audio on the caller leg. It is intentionally
// a small ESL gateway; ACD owns the queue/waiter lifecycle and calls these
// methods from its media worker.
type QueueMedia struct {
	nodes  *esl.NodeManager
	logger *slog.Logger
}

func NewQueueMedia(nodes *esl.NodeManager, logger *slog.Logger) *QueueMedia {
	if logger == nil {
		logger = slog.Default()
	}
	return &QueueMedia{nodes: nodes, logger: logger}
}

func (m *QueueMedia) Start(ctx context.Context, key CallKey, leg, sound string) error {
	if m == nil || m.nodes == nil {
		return ErrNodeUnavailable
	}
	leg = strings.TrimSpace(leg)
	sound = strings.TrimSpace(sound)
	if !mediaLegPattern.MatchString(leg) {
		return fmt.Errorf("%w: invalid queue media leg", ErrInvalidArgument)
	}
	if !mediaSoundPattern.MatchString(sound) {
		return fmt.Errorf("%w: invalid queue media sound", ErrInvalidArgument)
	}
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return ErrNodeUnavailable
	}
	if _, err := node.API(ctx, "uuid_broadcast "+leg+" "+sound+" aleg"); err != nil {
		return fmt.Errorf("queue media broadcast: %w", err)
	}
	m.logger.Debug("queue media started", "call_id", key.ID, "leg_id", leg, "sound", sound)
	return nil
}

func (m *QueueMedia) Announce(ctx context.Context, key CallKey, leg, engine, voice, text string) error {
	if m == nil || m.nodes == nil {
		return ErrNodeUnavailable
	}
	leg = strings.TrimSpace(leg)
	engine = strings.TrimSpace(engine)
	voice = strings.TrimSpace(voice)
	text = strings.TrimSpace(text)
	if !mediaLegPattern.MatchString(leg) {
		return fmt.Errorf("%w: invalid queue media leg", ErrInvalidArgument)
	}
	if !mediaEnginePattern.MatchString(engine) {
		return fmt.Errorf("%w: invalid tts engine", ErrInvalidArgument)
	}
	if !mediaVoicePattern.MatchString(voice) {
		return fmt.Errorf("%w: invalid tts voice", ErrInvalidArgument)
	}
	if text == "" || len(text) > 512 || strings.ContainsAny(text, "\"|\\\r\n$") {
		return fmt.Errorf("%w: invalid tts text", ErrInvalidArgument)
	}
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return ErrNodeUnavailable
	}
	command := "uuid_broadcast " + leg + " \"speak:" + engine + "|" + voice + "|" + text + "\" aleg"
	if _, err := node.API(ctx, command); err != nil {
		return fmt.Errorf("queue media announce: %w", err)
	}
	m.logger.Debug("queue media announced", "call_id", key.ID, "leg_id", leg, "engine", engine, "voice", voice)
	return nil
}

func (m *QueueMedia) Stop(ctx context.Context, key CallKey, leg string) error {
	if m == nil || m.nodes == nil {
		return ErrNodeUnavailable
	}
	leg = strings.TrimSpace(leg)
	if !mediaLegPattern.MatchString(leg) {
		return fmt.Errorf("%w: invalid queue media leg", ErrInvalidArgument)
	}
	node, ok := m.nodes.Get(key.Node)
	if !ok || !node.Connected() {
		return ErrNodeUnavailable
	}
	if _, err := node.API(ctx, "uuid_break "+leg+" all"); err != nil {
		return fmt.Errorf("queue media break: %w", err)
	}
	m.logger.Debug("queue media stopped", "call_id", key.ID, "leg_id", leg)
	return nil
}
