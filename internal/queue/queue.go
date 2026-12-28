// Package queue contains the pure queue configuration model and validation
// shared by the store, HTTP API, and ACD runtime.
package queue

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

var (
	ErrInvalidArgument  = errors.New("invalid argument")
	ErrQueueUnavailable = errors.New("queue is not available")
	ErrQueueNotFound    = errors.New("queue not found")
	ErrQueueExists      = errors.New("queue already exists")
	ErrQueueFull        = errors.New("queue is full")
	ErrQueueTimeout     = errors.New("queue wait timeout")
	ErrQueueCanceled    = errors.New("queue wait canceled")
	// ErrQueueMemberInvalid is returned when a queue member references a missing
	// user or a user from a different domain.
	ErrQueueMemberInvalid = errors.New("queue member must belong to the queue domain")
)

// QueueMember is one user in a queue. Penalty is ordered ascending: a lower
// number is selected before a higher one.
type QueueMember struct {
	UserID  uint64 `json:"user_id"`
	Penalty int    `json:"penalty"`
	Enabled bool   `json:"enabled"`
}

// Strategy selects the next agent for a waiting caller.
type Strategy string

const (
	StrategyLongestIdle   Strategy = "longest_idle_agent"
	StrategyRoundRobin    Strategy = "round_robin"
	StrategyFewestCalls   Strategy = "fewest_calls"
	StrategyLeastTalkTime Strategy = "least_talk_time"
	StrategyRandom        Strategy = "random"
)

// QueueDefinition is the immutable configuration snapshot used by ACD. A
// definition belongs to exactly one domain; there is no cross-domain fallback.
type QueueDefinition struct {
	Domain             string        `json:"domain"`
	Name               string        `json:"name"`
	Revision           uint64        `json:"revision"`
	Strategy           Strategy      `json:"strategy"`
	MaxWait            time.Duration `json:"-"`
	RingTimeout        time.Duration `json:"-"`
	RetryDelay         time.Duration `json:"-"`
	WrapUp             time.Duration `json:"-"`
	MaxWaitingCalls    int           `json:"max_waiting_calls"`
	ServiceLevelTarget time.Duration `json:"-"`
	MOH                string        `json:"moh"`
	TTSEngine          string        `json:"tts_engine"`
	TTSVoice           string        `json:"tts_voice"`
	AnnounceTemplate   string        `json:"announce_template"`
	AnnounceInterval   time.Duration `json:"-"`
	// DispositionRequired makes the agent pick a disposition code before the
	// wrap-up of a call from this queue can be finished.
	DispositionRequired bool          `json:"disposition_required"`
	Enabled             bool          `json:"enabled"`
	Members             []QueueMember `json:"members"`
}

const (
	DefaultMaxWait     = 120 * time.Second
	DefaultRingTimeout = 30 * time.Second
	DefaultRetryDelay  = 5 * time.Second
	// MaxQueueWait is the longest wait the ACD allows, whatever a queue or a
	// caller asks for.
	MaxQueueWait   = 3600 * time.Second
	MaxRingTimeout = 55 * time.Second
	MaxRetryDelay  = 60 * time.Second
	MaxWrapUp      = 5 * time.Minute

	DefaultMOH           = "local_stream://default"
	MOHNone              = "none"
	DefaultTTSEngine     = "tts_commandline"
	DefaultAnnounceText  = "您当前排在第{position}位，请稍候。"
	MaxAnnounceTextBytes = 255
	MaxQueueWaitingCalls = 10000
)

var (
	queueNamePattern       = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	queueMOHPattern        = regexp.MustCompile(`^[A-Za-z0-9_./:@%+\-~]{1,255}$`)
	queueTTSEnginePattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	queueTTSVoicePattern   = regexp.MustCompile(`^[A-Za-z0-9_.:+\-]{0,64}$`)
	queueTemplateDenyChars = "\"|\\\r\n$"
)

// ValidQueueName reports whether name can identify a queue.
func ValidQueueName(name string) bool {
	return queueNamePattern.MatchString(strings.TrimSpace(name))
}

// NormalizeQueueDefinition applies defaults, validates values and normalizes
// members. It is shared by the DB loader, the HTTP API and the ACD scheduler so
// there is only one interpretation of queue configuration.
func NormalizeQueueDefinition(def *QueueDefinition) error {
	if def == nil {
		return fmt.Errorf("%w: queue definition is required", ErrInvalidArgument)
	}
	def.Domain = tenantdomain.Normalize(def.Domain)
	if def.Domain == "" {
		return fmt.Errorf("%w: queue domain is required", ErrInvalidArgument)
	}
	def.Name = strings.TrimSpace(def.Name)
	if !queueNamePattern.MatchString(def.Name) {
		return fmt.Errorf("%w: invalid queue name %q", ErrInvalidArgument, def.Name)
	}
	strategy := Strategy(strings.ToLower(strings.TrimSpace(string(def.Strategy))))
	switch strategy {
	case "":
		strategy = StrategyLongestIdle
	case StrategyLongestIdle, StrategyRoundRobin, StrategyFewestCalls, StrategyLeastTalkTime, StrategyRandom:
	default:
		return fmt.Errorf("%w: invalid strategy %q", ErrInvalidArgument, def.Strategy)
	}
	def.Strategy = strategy
	if def.MaxWait <= 0 {
		def.MaxWait = DefaultMaxWait
	}
	if def.MaxWait > MaxQueueWait {
		def.MaxWait = MaxQueueWait
	}
	if def.RingTimeout <= 0 {
		def.RingTimeout = DefaultRingTimeout
	}
	if def.RingTimeout > MaxRingTimeout {
		def.RingTimeout = MaxRingTimeout
	}
	if def.RetryDelay <= 0 {
		def.RetryDelay = DefaultRetryDelay
	}
	if def.RetryDelay > MaxRetryDelay {
		def.RetryDelay = MaxRetryDelay
	}
	if def.WrapUp < 0 {
		def.WrapUp = 0
	}
	if def.WrapUp > MaxWrapUp {
		def.WrapUp = MaxWrapUp
	}
	if def.MaxWaitingCalls < -1 {
		def.MaxWaitingCalls = -1
	}
	if def.MaxWaitingCalls > MaxQueueWaitingCalls {
		def.MaxWaitingCalls = MaxQueueWaitingCalls
	}
	if def.ServiceLevelTarget <= 0 {
		def.ServiceLevelTarget = 20 * time.Second
	}
	if def.AnnounceInterval < 0 {
		def.AnnounceInterval = 0
	}
	def.MOH = strings.TrimSpace(def.MOH)
	if def.MOH == "" {
		def.MOH = DefaultMOH
	}
	if !strings.EqualFold(def.MOH, MOHNone) && !queueMOHPattern.MatchString(def.MOH) {
		return fmt.Errorf("%w: invalid moh %q", ErrInvalidArgument, def.MOH)
	}
	if strings.EqualFold(def.MOH, MOHNone) {
		def.MOH = MOHNone
	}

	def.TTSEngine = strings.TrimSpace(def.TTSEngine)
	if def.TTSEngine == "" {
		def.TTSEngine = DefaultTTSEngine
	}
	if !queueTTSEnginePattern.MatchString(def.TTSEngine) {
		return fmt.Errorf("%w: invalid tts engine %q", ErrInvalidArgument, def.TTSEngine)
	}
	def.TTSVoice = strings.TrimSpace(def.TTSVoice)
	if !queueTTSVoicePattern.MatchString(def.TTSVoice) {
		return fmt.Errorf("%w: invalid tts voice %q", ErrInvalidArgument, def.TTSVoice)
	}
	def.AnnounceTemplate = strings.TrimSpace(def.AnnounceTemplate)
	if def.AnnounceTemplate == "" {
		def.AnnounceTemplate = DefaultAnnounceText
	}
	if len(def.AnnounceTemplate) > MaxAnnounceTextBytes || strings.ContainsAny(def.AnnounceTemplate, queueTemplateDenyChars) {
		return fmt.Errorf("%w: invalid announce template", ErrInvalidArgument)
	}

	members, err := NormalizeQueueMembers(def.Members)
	if err != nil {
		return err
	}
	def.Members = members
	return nil
}

// NormalizeQueueMembers validates and deduplicates queue members.
func NormalizeQueueMembers(members []QueueMember) ([]QueueMember, error) {
	seen := make(map[uint64]struct{}, len(members))
	out := make([]QueueMember, 0, len(members))
	for _, member := range members {
		if member.UserID == 0 {
			return nil, fmt.Errorf("%w: invalid queue member user_id", ErrInvalidArgument)
		}
		if _, ok := seen[member.UserID]; ok {
			continue
		}
		seen[member.UserID] = struct{}{}
		if member.Penalty < 0 {
			member.Penalty = 0
		}
		if member.Penalty > 10000 {
			member.Penalty = 10000
		}
		out = append(out, member)
	}
	return out, nil
}

type QueueListFilter struct {
	Domain  string
	Query   string
	Enabled *bool
	Limit   int
	Offset  int
}
