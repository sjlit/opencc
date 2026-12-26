package acd

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

var (
	queueNamePattern       = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	queueMOHPattern        = regexp.MustCompile(`^[A-Za-z0-9_./:@%+\-~]{1,255}$`)
	queueTTSEnginePattern  = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	queueTTSVoicePattern   = regexp.MustCompile(`^[A-Za-z0-9_.:+\-]{0,64}$`)
	queueTemplateDenyChars = "\"|\\\r\n$"
)

const (
	defaultQueueMOH      = "local_stream://default"
	queueMOHNone         = "none"
	defaultTTSEngine     = "tts_commandline"
	defaultAnnounceText  = "您当前排在第{position}位，请稍候。"
	maxAnnounceTextBytes = 255
	maxQueueWaitingCalls = 10000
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
		return fmt.Errorf("%w: queue definition is required", telephony.ErrInvalidArgument)
	}
	def.Domain = telephony.NormalizeDomain(def.Domain)
	if def.Domain == "" {
		return fmt.Errorf("%w: queue domain is required", telephony.ErrInvalidArgument)
	}
	def.Name = strings.TrimSpace(def.Name)
	if !queueNamePattern.MatchString(def.Name) {
		return fmt.Errorf("%w: invalid queue name %q", telephony.ErrInvalidArgument, def.Name)
	}
	strategy := Strategy(strings.ToLower(strings.TrimSpace(string(def.Strategy))))
	switch strategy {
	case "":
		strategy = StrategyLongestIdle
	case StrategyLongestIdle, StrategyRoundRobin, StrategyFewestCalls, StrategyLeastTalkTime, StrategyRandom:
	default:
		return fmt.Errorf("%w: invalid strategy %q", telephony.ErrInvalidArgument, def.Strategy)
	}
	def.Strategy = strategy
	if def.MaxWait <= 0 {
		def.MaxWait = defaultMaxWait
	}
	if def.MaxWait > MaxQueueWait {
		def.MaxWait = MaxQueueWait
	}
	if def.RingTimeout <= 0 {
		def.RingTimeout = defaultRingTimeout
	}
	if def.RingTimeout > maxRingTimeout {
		def.RingTimeout = maxRingTimeout
	}
	if def.RetryDelay <= 0 {
		def.RetryDelay = defaultRetryDelay
	}
	if def.RetryDelay > maxRetryDelay {
		def.RetryDelay = maxRetryDelay
	}
	if def.WrapUp < 0 {
		def.WrapUp = 0
	}
	if def.WrapUp > maxWrapUp {
		def.WrapUp = maxWrapUp
	}
	if def.MaxWaitingCalls < -1 {
		def.MaxWaitingCalls = -1
	}
	if def.MaxWaitingCalls > maxQueueWaitingCalls {
		def.MaxWaitingCalls = maxQueueWaitingCalls
	}
	if def.ServiceLevelTarget <= 0 {
		def.ServiceLevelTarget = 20 * time.Second
	}
	if def.AnnounceInterval < 0 {
		def.AnnounceInterval = 0
	}
	def.MOH = strings.TrimSpace(def.MOH)
	if def.MOH == "" {
		def.MOH = defaultQueueMOH
	}
	if !strings.EqualFold(def.MOH, queueMOHNone) && !queueMOHPattern.MatchString(def.MOH) {
		return fmt.Errorf("%w: invalid moh %q", telephony.ErrInvalidArgument, def.MOH)
	}
	if strings.EqualFold(def.MOH, queueMOHNone) {
		def.MOH = queueMOHNone
	}

	def.TTSEngine = strings.TrimSpace(def.TTSEngine)
	if def.TTSEngine == "" {
		def.TTSEngine = defaultTTSEngine
	}
	if !queueTTSEnginePattern.MatchString(def.TTSEngine) {
		return fmt.Errorf("%w: invalid tts engine %q", telephony.ErrInvalidArgument, def.TTSEngine)
	}
	def.TTSVoice = strings.TrimSpace(def.TTSVoice)
	if !queueTTSVoicePattern.MatchString(def.TTSVoice) {
		return fmt.Errorf("%w: invalid tts voice %q", telephony.ErrInvalidArgument, def.TTSVoice)
	}
	def.AnnounceTemplate = strings.TrimSpace(def.AnnounceTemplate)
	if def.AnnounceTemplate == "" {
		def.AnnounceTemplate = defaultAnnounceText
	}
	if len(def.AnnounceTemplate) > maxAnnounceTextBytes || strings.ContainsAny(def.AnnounceTemplate, queueTemplateDenyChars) {
		return fmt.Errorf("%w: invalid announce template", telephony.ErrInvalidArgument)
	}

	members, err := normalizeQueueMembers(def.Members)
	if err != nil {
		return err
	}
	def.Members = members
	return nil
}

func queueMediaSound(moh string) string {
	moh = strings.TrimSpace(moh)
	if moh == "" || strings.EqualFold(moh, queueMOHNone) {
		return ""
	}
	return moh
}

func normalizeQueueMembers(members []QueueMember) ([]QueueMember, error) {
	seen := make(map[uint64]struct{}, len(members))
	out := make([]QueueMember, 0, len(members))
	for _, member := range members {
		if member.UserID == 0 {
			return nil, fmt.Errorf("%w: invalid queue member user_id", telephony.ErrInvalidArgument)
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
