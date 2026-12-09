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
	record := Record{
		Call: CallRecord{
			Node:        info.Node,
			CallUUID:    info.ID,
			Domain:      info.Domain,
			Direction:   info.Direction,
			Caller:      info.Caller,
			Callee:      info.Callee,
			Device:      callDevice(info.LegDetails),
			Status:      status,
			StartEpoch:  epoch(info.StartedAt),
			AnswerEpoch: epochPtr(info.AnsweredAt),
			HangupEpoch: epochPtr(info.HangupAt),
			HangupCause: info.HangupCause,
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
			Node:        info.Node,
			CallUUID:    info.ID,
			LegUUID:     leg.ID,
			Domain:      leg.Domain,
			Device:      leg.Extension,
			Direction:   leg.Direction,
			Status:      leg.State,
			StartEpoch:  epoch(leg.StartedAt),
			AnswerEpoch: epochPtr(leg.AnsweredAt),
			HangupEpoch: epochPtr(leg.HangupAt),
			HangupCause: leg.HangupCause,
		})
	}
	return record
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
