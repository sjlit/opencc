package cdr

import (
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

// Sink adapts telephony snapshots to the CDR writer. Both methods must be
// non-blocking because they run in the call actor.
type Sink struct {
	writer *Writer
}

func NewSink(writer *Writer) *Sink {
	return &Sink{writer: writer}
}

func (s *Sink) CallUpdated(info telephony.CallInfo) {
	if s == nil || s.writer == nil {
		return
	}
	s.writer.Enqueue(FromCallInfo(info))
}

func (s *Sink) CallClosed(info telephony.CallInfo) {
	if s == nil || s.writer == nil {
		return
	}
	record := FromCallInfo(info)
	record.Final = true
	s.writer.Enqueue(record)
}

func FromCallInfo(info telephony.CallInfo) Record {
	status := info.State
	if info.State == telephony.StateEnded.String() {
		switch info.EndReason {
		case "", "normal":
			status = "completed"
		case "shutdown", "max_duration":
			status = "interrupted"
		default:
			status = info.EndReason
		}
	}
	now := time.Now()
	firstAgentAnswer := firstAgentAnswerAt(info.LegDetails)
	lastAgent, lastQueue := lastAgentAndQueue(info.LegDetails)
	record := Record{
		Call: CallRecord{
			Node:                  info.Node,
			CallUUID:              info.ID,
			Domain:                info.Domain,
			Direction:             info.Direction,
			Caller:                info.Caller,
			Callee:                info.Callee,
			Device:                callDevice(info.LegDetails),
			LastAgent:             lastAgent,
			LastQueue:             lastQueue,
			Status:                status,
			EndReason:             info.EndReason,
			StartEpoch:            epoch(info.StartedAt),
			AnswerEpoch:           epochPtr(info.AnsweredAt),
			FirstAgentAnswerEpoch: epochPtr(firstAgentAnswer),
			HangupEpoch:           epochPtr(info.HangupAt),
			AgentTalkSeconds:      agentTalkSeconds(info.LegDetails, now),
			TransferCount:         transferCount(info.LegDetails),
			HangupCause:           info.HangupCause,
		},
	}
	if info.AnsweredAt != nil && info.HangupAt != nil {
		if duration := info.HangupAt.Sub(*info.AnsweredAt); duration > 0 {
			record.Call.BillSeconds = int64(duration / time.Second)
		}
	}
	record.Legs = make([]LegRecord, 0, len(info.LegDetails))
	for _, leg := range info.LegDetails {
		record.Legs = append(record.Legs, LegRecord{
			Node:           info.Node,
			CallUUID:       info.ID,
			LegUUID:        leg.ID,
			Domain:         leg.Domain,
			Device:         leg.Extension,
			Role:           leg.Role,
			Trunk:          leg.Trunk,
			Gateway:        leg.Gateway,
			Direction:      leg.Direction,
			Status:         leg.State,
			QueueAttemptID: leg.QueueAttemptID,
			Queue:          leg.QueueName,
			RecordingID:    leg.RecordingID,
			Primary:        leg.Primary,
			StartEpoch:     epoch(leg.StartedAt),
			AnswerEpoch:    epochPtr(leg.AnsweredAt),
			BridgedEpoch:   epochPtr(leg.BridgedAt),
			HangupEpoch:    epochPtr(leg.HangupAt),
			BillSeconds:    legBillSeconds(leg),
			HangupCause:    leg.HangupCause,
		})
	}
	return record
}

func isAgentLeg(leg telephony.LegInfo) bool {
	if leg.Extension == "" {
		return false
	}
	return leg.Role == "agent" || leg.Role == "callee"
}

func firstAgentAnswerAt(legs []telephony.LegInfo) *time.Time {
	var first *time.Time
	for _, leg := range legs {
		if !isAgentLeg(leg) || leg.AnsweredAt == nil {
			continue
		}
		if first == nil || leg.AnsweredAt.Before(*first) {
			value := *leg.AnsweredAt
			first = &value
		}
	}
	return first
}

func lastAgentAndQueue(legs []telephony.LegInfo) (string, string) {
	var (
		lastAgent string
		lastQueue string
		lastAt    time.Time
	)
	for _, leg := range legs {
		if !isAgentLeg(leg) {
			continue
		}
		at := legStartedForAgent(leg)
		if at.IsZero() {
			continue
		}
		if lastAt.IsZero() || at.After(lastAt) || (at.Equal(lastAt) && leg.Extension > lastAgent) {
			lastAt = at
			lastAgent = leg.Extension
			lastQueue = leg.QueueName
		}
	}
	return lastAgent, lastQueue
}

func agentTalkSeconds(legs []telephony.LegInfo, now time.Time) int64 {
	var total time.Duration
	for _, leg := range legs {
		if !isAgentLeg(leg) || leg.BridgedAt == nil {
			continue
		}
		end := now
		if leg.HangupAt != nil {
			end = *leg.HangupAt
		}
		if end.After(*leg.BridgedAt) {
			total += end.Sub(*leg.BridgedAt)
		}
	}
	return int64(total / time.Second)
}

func transferCount(legs []telephony.LegInfo) int {
	bridged := 0
	for _, leg := range legs {
		if isAgentLeg(leg) && leg.BridgedAt != nil {
			bridged++
		}
	}
	if bridged <= 1 {
		return 0
	}
	return bridged - 1
}

func legStartedForAgent(leg telephony.LegInfo) time.Time {
	if leg.BridgedAt != nil {
		return *leg.BridgedAt
	}
	if leg.AnsweredAt != nil {
		return *leg.AnsweredAt
	}
	return time.Time{}
}

func legBillSeconds(leg telephony.LegInfo) int64 {
	if leg.AnsweredAt == nil || leg.HangupAt == nil {
		return 0
	}
	if duration := leg.HangupAt.Sub(*leg.AnsweredAt); duration > 0 {
		return int64(duration / time.Second)
	}
	return 0
}

// callDevice picks the extension that identifies the call in CDR queries.
// ACD/agent legs win over the caller leg; the primary leg is the next best
// candidate for outbound calls originated from an extension.
func callDevice(legs []telephony.LegInfo) string {
	for _, leg := range legs {
		if leg.Role == "agent" && leg.Extension != "" {
			return leg.Extension
		}
	}
	for _, leg := range legs {
		if leg.Primary && leg.Extension != "" {
			return leg.Extension
		}
	}
	for _, leg := range legs {
		if leg.Extension != "" {
			return leg.Extension
		}
	}
	return ""
}

func epoch(value time.Time) int64 {
	if value.IsZero() {
		return 0
	}
	return value.Unix()
}

func epochPtr(value *time.Time) int64 {
	if value == nil {
		return 0
	}
	return epoch(*value)
}
