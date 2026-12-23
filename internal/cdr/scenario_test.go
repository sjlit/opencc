package cdr

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

// TestFromCallInfoScenarioMatrix pins the CDR output for the call scenarios
// used in stage-3 acceptance. Each snapshot is the final CallInfo emitted by
// the call actor for that scenario.
func TestFromCallInfoScenarioMatrix(t *testing.T) {
	start := time.Unix(1700000000, 0)
	answered := start.Add(3 * time.Second)
	hangup := start.Add(30 * time.Second)
	timeout := start.Add(60 * time.Second)

	leg := func(id, direction, extension, role string, legAnswered, legHangup *time.Time, cause string) telephony.LegInfo {
		info := telephony.LegInfo{
			LegID:        id,
			State:        string(telephony.LegEnded),
			Direction:    direction,
			Domain:       "ssa.dialme.cn",
			DeviceNumber: extension,
			LegRole:      role,
			StartedAt:    start,
			AnsweredAt:   legAnswered,
			HangupAt:     legHangup,
			HangupCause:  cause,
		}
		if role == "agent" {
			info.UserID = 7001
			info.Username = "agent"
		}
		return info
	}

	cases := []struct {
		name       string
		info       telephony.CallInfo
		wantStatus string
		wantDevice string
		wantLegs   int
		wantBill   int64
	}{
		{
			name: "inbound ivr to queue agent answered",
			info: telephony.CallInfo{
				CallID: "call-normal", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				HangupCause: "NORMAL_CLEARING",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", &answered, &hangup, "NORMAL_CLEARING"),
				},
			},
			wantStatus: "ended",
			wantDevice: "15625229038",
			wantLegs:   2,
			wantBill:   27,
		},
		{
			name: "agent does not answer",
			info: telephony.CallInfo{
				CallID: "call-no-answer", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, HangupAt: &timeout, EndReason: "no_answer",
				HangupCause: "NO_ANSWER",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &timeout, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", nil, &timeout, "NO_ANSWER"),
				},
			},
			wantStatus: "ended",
			wantDevice: "",
			wantLegs:   2,
			wantBill:   0,
		},
		{
			name: "queue timeout without agent",
			info: telephony.CallInfo{
				CallID: "call-queue-timeout", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &timeout,
				EndReason: "timeout", HangupCause: "ALLOTTED_TIMEOUT",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &timeout, "ALLOTTED_TIMEOUT"),
				},
			},
			wantStatus: "ended",
			wantDevice: "",
			wantLegs:   1,
			wantBill:   57,
		},
		{
			name: "caller hangs up in ivr",
			info: telephony.CallInfo{
				CallID: "call-ivr-hangup", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				EndReason: "normal", HangupCause: "NORMAL_CLEARING",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
				},
			},
			wantStatus: "ended",
			wantDevice: "",
			wantLegs:   1,
			wantBill:   27,
		},
		{
			name: "agent transfer to second extension",
			info: telephony.CallInfo{
				CallID: "call-transfer", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				HangupCause: "NORMAL_CLEARING",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-target", "outbound", "1001", "callee", &answered, &hangup, "NORMAL_CLEARING"),
				},
			},
			wantStatus: "ended",
			wantDevice: "15625229038",
			wantLegs:   3,
			wantBill:   27,
		},
		{
			name: "caller abandons while waiting",
			info: telephony.CallInfo{
				CallID: "call-canceled", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &timeout,
				EndReason: "canceled", HangupCause: "ORIGINATOR_CANCEL",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &timeout, "ORIGINATOR_CANCEL"),
				},
			},
			wantStatus: "ended",
			wantDevice: "",
			wantLegs:   1,
			wantBill:   57,
		},
		{
			name: "agent rejects the call",
			info: telephony.CallInfo{
				CallID: "call-agent-busy", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				EndReason: "busy", HangupCause: "CALL_REJECTED",
				Legs: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", nil, &hangup, "CALL_REJECTED"),
				},
			},
			wantStatus: "ended",
			wantDevice: "",
			wantLegs:   2,
			wantBill:   27,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := FromCallInfo(tc.info)
			if record.Call.State != tc.wantStatus {
				t.Fatalf("status = %q, want %q", record.Call.State, tc.wantStatus)
			}
			if record.Call.LastAgentDeviceNumber != tc.wantDevice {
				t.Fatalf("device = %q, want %q", record.Call.LastAgentDeviceNumber, tc.wantDevice)
			}
			if len(record.Legs) != tc.wantLegs {
				t.Fatalf("legs = %d, want %d", len(record.Legs), tc.wantLegs)
			}
			if record.Call.BillSeconds != tc.wantBill {
				t.Fatalf("bill_seconds = %d, want %d", record.Call.BillSeconds, tc.wantBill)
			}
			if !record.Call.StartedAt.Equal(start) {
				t.Fatalf("started_at = %v, want %v", record.Call.StartedAt, start)
			}
		})
	}
}
