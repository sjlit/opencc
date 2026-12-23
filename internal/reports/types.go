// Package reports collects persisted agent state history and computes
// operational call-center reports from CDR rows.
package reports

import (
	"context"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

const (
	StateLoggedOut   = "logged_out"
	StateIdle        = "idle"
	StateUnavailable = "unavailable"
	StatePaused      = "paused"
	StateRinging     = "ringing"
	StateTalking     = "talking"
	StateWrapUp      = "wrap_up"
)

// Classification is the reporting state derived from one runtime AgentView.
type Classification struct {
	State        string
	PauseReason  string
	CallID       string
	DeviceNumber string
}

// Classify maps the runtime ACD view to a reporting state. The precedence is:
// logged_out > talking/ringing assignment > paused > wrap_up/cooldown >
// unavailable (logged in but not registered) > idle.
func Classify(view telephony.AgentView, now time.Time) Classification {
	result := Classification{State: StateIdle, DeviceNumber: view.CurrentDeviceNumber}
	if view.Domain != "" && view.ACDState == telephony.AcdLoggedOut {
		result.State = StateLoggedOut
		return result
	}
	if view.ACDState == telephony.AcdPaused {
		result.State = StatePaused
		result.PauseReason = view.PauseReason
		return result
	}
	if view.ACDState == telephony.AcdWrapUp {
		result.State = StateWrapUp
		return result
	}
	if view.Assignment != nil {
		result.CallID = view.Assignment.CallID
		if view.Assignment.ConnectedAt != nil {
			result.State = StateTalking
		} else {
			result.State = StateRinging
			result.CallID = view.Assignment.CallID
		}
		return result
	}
	if view.WrapUpUntil != nil && now.Before(*view.WrapUpUntil) {
		result.State = StateWrapUp
		return result
	}
	if view.NextEligibleAt != nil && now.Before(*view.NextEligibleAt) {
		result.State = StateWrapUp
		return result
	}
	if !view.Registered {
		result.State = StateUnavailable
		return result
	}
	result.State = StateIdle
	return result
}

// StateInterval is one persisted agent reporting state segment.
type StateInterval struct {
	ID              uint64
	Domain          string
	UserID          uint64
	DeviceNumber    string
	State           string
	PauseReason     string
	CallID          string
	StartedAt       time.Time
	EndedAt         time.Time
	LastSeenAt      time.Time
	DurationSeconds int64
	EndReason       string
}

// HistoryStore persists agent state intervals. It is implemented by
// store.ReportRepository.
type HistoryStore interface {
	CreateInterval(ctx context.Context, row StateInterval) (uint64, error)
	CloseInterval(ctx context.Context, id uint64, endedAt time.Time, endReason string) error
	TouchIntervals(ctx context.Context, ids []uint64, at time.Time) error
	CloseStaleOpen(ctx context.Context, endReason string) (int64, error)
	DeleteClosedIntervalsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// CallRow is the minimal CDR call projection needed by reports.
type CallRow struct {
	StartedAt            time.Time
	Direction            string
	AnsweredAt           time.Time
	FirstAgentAnsweredAt time.Time
	BillSeconds          int64
	AgentTalkSeconds     int64
}

// QueueAttemptRow is the minimal CDR queue attempt projection needed by
// queue reports, attributed by EnqueuedAt in the system time zone.
type QueueAttemptRow struct {
	QueueName                 string
	EnqueuedAt                time.Time
	WaitSeconds               int64
	ServiceLevelTargetSeconds int64
	Result                    string
	Finished                  bool
}

// AgentLegRow is the minimal CDR agent leg projection needed by agent
// reports. QueueAttemptID/QueueName identify queue-related legs.
type AgentLegRow struct {
	UserID         uint64
	CallID         string
	DeviceNumber   string
	QueueAttemptID string
	QueueName      string
	StartedAt      time.Time
	AnsweredAt     time.Time
	BillSeconds    int64
}

// UserRow is the agent directory entry used in report output.
type UserRow struct {
	UserID      uint64
	Username    string
	DisplayName string
	Enabled     bool
}

// QueryStore provides streaming row access used by report aggregation. Rows
// are delivered one at a time so large ranges do not have to be loaded fully
// into memory. It is implemented by store.ReportRepository.
type QueryStore interface {
	ForEachCallRow(ctx context.Context, domain string, from, to time.Time, fn func(CallRow) error) error
	ForEachQueueAttemptRow(ctx context.Context, domain string, from, to time.Time, queueName string, fn func(QueueAttemptRow) error) error
	ForEachAgentLegRow(ctx context.Context, domain string, from, to time.Time, userID uint64, fn func(AgentLegRow) error) error
	ForEachAgentInterval(ctx context.Context, domain string, userID uint64, from, to time.Time, fn func(StateInterval) error) error
	ReportAgentUsers(ctx context.Context, domain string) ([]UserRow, error)
}

// RetentionStore is the subset used by the retention manager for agent state
// history.
type RetentionStore interface {
	DeleteClosedIntervalsBefore(ctx context.Context, cutoff time.Time, limit int) (int64, error)
}

// Query is one report request. From/To are in the query timezone's wall clock
// boundaries; the caller converts them to a concrete time.Location.
type Query struct {
	Domain    string
	From      time.Time
	To        time.Time
	Interval  string
	QueueName string
	Direction string
	UserID    uint64
	Now       time.Time
}

// CallSummary holds totals for the calls report.
type CallSummary struct {
	Total                    int64   `json:"total"`
	Answered                 int64   `json:"answered"`
	Unanswered               int64   `json:"unanswered"`
	SystemAnswered           int64   `json:"system_answered"`
	TotalBillSeconds         int64   `json:"total_bill_seconds"`
	TotalAgentTalkSeconds    int64   `json:"total_agent_talk_seconds"`
	AnsweredBillSeconds      int64   `json:"answered_bill_seconds"`
	AnsweredAgentTalkSeconds int64   `json:"answered_agent_talk_seconds"`
	AvgBillSeconds           float64 `json:"avg_bill_seconds"`
	AvgAgentTalkSeconds      float64 `json:"avg_agent_talk_seconds"`
}

// CallBucket is one time bucket of the calls report.
type CallBucket struct {
	Bucket                   string  `json:"bucket"`
	Total                    int64   `json:"total"`
	Answered                 int64   `json:"answered"`
	Unanswered               int64   `json:"unanswered"`
	SystemAnswered           int64   `json:"system_answered"`
	TotalBillSeconds         int64   `json:"total_bill_seconds"`
	TotalAgentTalkSeconds    int64   `json:"total_agent_talk_seconds"`
	AnsweredBillSeconds      int64   `json:"answered_bill_seconds"`
	AnsweredAgentTalkSeconds int64   `json:"answered_agent_talk_seconds"`
	AvgBillSeconds           float64 `json:"avg_bill_seconds"`
	AvgAgentTalkSeconds      float64 `json:"avg_agent_talk_seconds"`
}

// CallReport is the calls report response.
type CallReport struct {
	From      string       `json:"from"`
	To        string       `json:"to"`
	DataUntil string       `json:"data_until,omitempty"`
	Truncated bool         `json:"truncated,omitempty"`
	Interval  string       `json:"interval"`
	Timezone  string       `json:"timezone"`
	Summary   CallSummary  `json:"summary"`
	Series    []CallBucket `json:"series"`
}

// QueueStats holds queue attempt aggregates.
type QueueStats struct {
	Offered                int64            `json:"offered"`
	Finished               int64            `json:"finished"`
	Unfinished             int64            `json:"unfinished"`
	Answered               int64            `json:"answered"`
	Abandoned              int64            `json:"abandoned"`
	Timeout                int64            `json:"timeout"`
	Overflow               int64            `json:"overflow"`
	Unavailable            int64            `json:"unavailable"`
	Canceled               int64            `json:"canceled"`
	NodeRestart            int64            `json:"node_restart"`
	Interrupted            int64            `json:"interrupted"`
	Other                  int64            `json:"other"`
	AnsweredWithinTarget   int64            `json:"answered_within_target"`
	ServiceLevelPct        float64          `json:"service_level_pct"`
	AnswerRatePct          float64          `json:"answer_rate_pct"`
	AbandonmentRatePct     float64          `json:"abandonment_rate_pct"`
	AvgWaitSeconds         float64          `json:"avg_wait_seconds"`
	AvgAnsweredWaitSeconds float64          `json:"avg_answered_wait_seconds"`
	MaxWaitSeconds         int64            `json:"max_wait_seconds"`
	ByResult               map[string]int64 `json:"by_result,omitempty"`

	waitSum         int64
	waitCount       int64
	answeredWaitSum int64
}

// QueueRow is one queue's aggregates.
type QueueRow struct {
	QueueName string `json:"queue_name"`
	QueueStats
}

// QueueBucket is one time bucket of the queue report (all selected queues).
type QueueBucket struct {
	Bucket string `json:"bucket"`
	QueueStats
}

// QueueReport is the queue report response.
type QueueReport struct {
	From      string        `json:"from"`
	To        string        `json:"to"`
	DataUntil string        `json:"data_until,omitempty"`
	Truncated bool          `json:"truncated,omitempty"`
	Interval  string        `json:"interval"`
	Timezone  string        `json:"timezone"`
	Summary   QueueStats    `json:"summary"`
	Queues    []QueueRow    `json:"queues"`
	Series    []QueueBucket `json:"series"`
}

// AgentStateDurations is the per-agent state duration breakdown.
type AgentStateDurations struct {
	LoggedInSeconds    int64 `json:"logged_in_seconds"`
	IdleSeconds        int64 `json:"idle_seconds"`
	UnavailableSeconds int64 `json:"unavailable_seconds"`
	PausedSeconds      int64 `json:"paused_seconds"`
	RingingSeconds     int64 `json:"ringing_seconds"`
	TalkingSeconds     int64 `json:"talking_seconds"`
	WrapUpSeconds      int64 `json:"wrap_up_seconds"`
}

// AgentRow is one agent's report row.
type AgentRow struct {
	UserID      uint64 `json:"user_id"`
	Username    string `json:"username,omitempty"`
	DisplayName string `json:"display_name,omitempty"`
	AgentStateDurations
	PauseReasons  map[string]int64 `json:"pause_reasons,omitempty"`
	OccupancyPct  float64          `json:"occupancy_pct"`
	Offered       int64            `json:"offered"`
	Answered      int64            `json:"answered"`
	Missed        int64            `json:"missed"`
	AnsweredCalls int64            `json:"answered_calls"`
	TalkSeconds   int64            `json:"talk_seconds"`
}

// AgentReport is the agent report response.
type AgentReport struct {
	From      string     `json:"from"`
	To        string     `json:"to"`
	DataUntil string     `json:"data_until,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
	Timezone  string     `json:"timezone"`
	Agents    []AgentRow `json:"agents"`
	Summary   AgentRow   `json:"summary"`
}

// TimelineInterval is one agent interval shown in a drill-down timeline.
type TimelineInterval struct {
	ID              uint64 `json:"id"`
	DeviceNumber    string `json:"device_number,omitempty"`
	State           string `json:"state"`
	PauseReason     string `json:"pause_reason,omitempty"`
	CallID          string `json:"call_id,omitempty"`
	StartedAt       string `json:"started_at"`
	EndedAt         string `json:"ended_at,omitempty"`
	DurationSeconds int64  `json:"duration_seconds"`
	Open            bool   `json:"open,omitempty"`
	EndReason       string `json:"end_reason,omitempty"`
}

// TimelineReport is the response of the interval drill-down endpoint.
type TimelineReport struct {
	UserID    uint64             `json:"user_id"`
	From      string             `json:"from"`
	To        string             `json:"to"`
	Intervals []TimelineInterval `json:"intervals"`
}
