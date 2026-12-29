package pipeline

import (
	"time"

	"github.com/sjlit/opencc/internal/cdr"
	teltypes "github.com/sjlit/opencc/internal/telephony/types"

	"github.com/sjlit/opencc/internal/timebase"
)

// Sink adapts telephony snapshots to the CDR archive writer and the
// asynchronous control-plane checkpoint writer. Both callbacks must be
// non-blocking because they run in the call actor.
type Sink struct {
	writer      *Writer
	checkpoints *CheckpointWriter
}

func NewSink(writer *Writer, checkpoints ...*CheckpointWriter) *Sink {
	s := &Sink{writer: writer}
	if len(checkpoints) > 0 {
		s.checkpoints = checkpoints[0]
	}
	return s
}

// CallUpdated only refreshes the short-lived crash-recovery checkpoint. It is
// never written to the CDR archive.
func (s *Sink) CallUpdated(info teltypes.CallInfo) {
	if s == nil || s.checkpoints == nil {
		return
	}
	record := FromCallInfo(info)
	if record.Call.State == "ended" {
		return
	}
	s.checkpoints.EnqueueCall(record)
}

// CallClosed emits the single immutable final call fact. The final record is
// persisted to the spool before the checkpoint is cleared.
func (s *Sink) CallClosed(info teltypes.CallInfo) {
	if s == nil || s.writer == nil {
		return
	}
	record := FromCallInfo(info)
	finalizeRecord(&record, record.Call.HangupAt, timebase.Now())
	if err := s.writer.Enqueue(record); err == nil && s.checkpoints != nil {
		s.checkpoints.ClearCall(record.Call.Node, record.Call.CallID)
	}
}

func finalizeRecord(record *cdr.Record, hangupAt, fallback time.Time) {
	if record == nil {
		return
	}
	at := hangupAt
	if at.IsZero() {
		at = fallback
	}
	if at.IsZero() {
		at = timebase.Now()
	}
	record.Final = true
	if record.FinalizedAt.IsZero() {
		record.FinalizedAt = at
	}
	record.Call.State = "ended"
	if record.Call.HangupAt.IsZero() {
		record.Call.HangupAt = record.FinalizedAt
	}
	for i := range record.Legs {
		leg := &record.Legs[i]
		if leg.HangupAt.IsZero() {
			leg.HangupAt = record.FinalizedAt
		}
		if leg.State == "" || leg.State == "in_progress" || leg.State == "ringing" || leg.State == "answered" || leg.State == "bridged" {
			leg.State = "ended"
		}
	}
}

func FromCallInfo(info teltypes.CallInfo) cdr.Record {
	state := info.State
	if info.State == teltypes.StateEnded.String() {
		state = "ended"
	}
	now := time.Now()
	firstAgentAnswer := firstAgentAnswerAt(info.Legs)
	lastAgentUserID, lastAgentUsername, lastAgentDevice, _ := lastAgentAndQueue(info.Legs)
	record := cdr.Record{
		Call: cdr.CallRecord{
			Node:                  info.Node,
			CallID:                info.CallID,
			Domain:                info.Domain,
			Direction:             info.Direction,
			Caller:                info.Caller,
			Callee:                info.Callee,
			CallerDeviceNumber:    callerDeviceNumber(info.Legs),
			LastAgentUserID:       lastAgentUserID,
			LastAgentUsername:     lastAgentUsername,
			LastAgentDeviceNumber: lastAgentDevice,
			State:                 state,
			EndReason:             info.EndReason,
			StartedAt:             timebase.In(info.StartedAt),
			AnsweredAt:            optTime(valueOfTime(info.AnsweredAt)),
			FirstAgentAnsweredAt:  optTime(valueOfTime(firstAgentAnswer)),
			HangupAt:              optTime(valueOfTime(info.HangupAt)),
			AgentTalkSeconds:      agentTalkSeconds(info.Legs, now),
			TransferCount:         transferCount(info.Legs),
			HangupCause:           info.HangupCause,
		},
	}
	if info.AnsweredAt != nil && info.HangupAt != nil {
		if duration := info.HangupAt.Sub(*info.AnsweredAt); duration > 0 {
			record.Call.BillSeconds = int64(duration / time.Second)
		}
	}
	record.Legs = make([]cdr.LegRecord, 0, len(info.Legs))
	for _, leg := range info.Legs {
		record.Legs = append(record.Legs, cdr.LegRecord{
			Node:           info.Node,
			CallID:         info.CallID,
			LegID:          leg.LegID,
			Domain:         leg.Domain,
			DeviceNumber:   leg.DeviceNumber,
			UserID:         leg.UserID,
			LegRole:        leg.LegRole,
			TrunkName:      leg.TrunkName,
			GatewayName:    leg.GatewayName,
			Direction:      leg.Direction,
			State:          leg.State,
			QueueAttemptID: leg.QueueAttemptID,
			QueueName:      leg.QueueName,
			RecordingID:    leg.RecordingID,
			Primary:        leg.Primary,
			StartedAt:      timebase.In(leg.StartedAt),
			AnsweredAt:     optTime(valueOfTime(leg.AnsweredAt)),
			BridgedAt:      optTime(valueOfTime(leg.BridgedAt)),
			HangupAt:       optTime(valueOfTime(leg.HangupAt)),
			BillSeconds:    legBillSeconds(leg),
			HangupCause:    leg.HangupCause,
		})
	}
	return record
}

func isAgentLeg(leg teltypes.LegInfo) bool {
	return leg.LegRole == "agent"
}

func firstAgentAnswerAt(legs []teltypes.LegInfo) *time.Time {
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

func lastAgentAndQueue(legs []teltypes.LegInfo) (uint64, string, string, string) {
	var (
		lastUserID uint64
		lastName   string
		lastDevice string
		lastQueue  string
		lastAt     time.Time
	)
	for _, leg := range legs {
		if !isAgentLeg(leg) || leg.UserID == 0 {
			continue
		}
		at := legStartedForAgent(leg)
		if at.IsZero() {
			continue
		}
		if lastAt.IsZero() || at.After(lastAt) || (at.Equal(lastAt) && leg.UserID > lastUserID) {
			lastAt = at
			lastUserID = leg.UserID
			lastName = leg.Username
			lastDevice = leg.DeviceNumber
			lastQueue = leg.QueueName
		}
	}
	return lastUserID, lastName, lastDevice, lastQueue
}

func agentTalkSeconds(legs []teltypes.LegInfo, now time.Time) int64 {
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

func transferCount(legs []teltypes.LegInfo) int {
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

func legStartedForAgent(leg teltypes.LegInfo) time.Time {
	if leg.BridgedAt != nil {
		return *leg.BridgedAt
	}
	if leg.AnsweredAt != nil {
		return *leg.AnsweredAt
	}
	return time.Time{}
}

func legBillSeconds(leg teltypes.LegInfo) int64 {
	if leg.AnsweredAt == nil || leg.HangupAt == nil {
		return 0
	}
	if duration := leg.HangupAt.Sub(*leg.AnsweredAt); duration > 0 {
		return int64(duration / time.Second)
	}
	return 0
}

// callerDeviceNumber is the device of the primary leg when the caller is an
// internal device. Inbound external callers leave it empty.
func callerDeviceNumber(legs []teltypes.LegInfo) string {
	for _, leg := range legs {
		if leg.Primary && leg.DeviceNumber != "" {
			return leg.DeviceNumber
		}
	}
	return ""
}

func optTime(value time.Time) time.Time {
	if value.IsZero() {
		return time.Time{}
	}
	return timebase.In(value)
}

func valueOfTime(value *time.Time) time.Time {
	if value == nil {
		return time.Time{}
	}
	return *value
}
