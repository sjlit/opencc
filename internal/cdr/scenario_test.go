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
		return telephony.LegInfo{
			ID:          id,
			State:       string(telephony.LegEnded),
			Direction:   direction,
			Domain:      "ssa.dialme.cn",
			Extension:   extension,
			Role:        role,
			StartedAt:   start,
			AnsweredAt:  legAnswered,
			HangupAt:    legHangup,
			HangupCause: cause,
		}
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
				ID: "call-normal", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				HangupCause: "NORMAL_CLEARING",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", &answered, &hangup, "NORMAL_CLEARING"),
				},
			},
			wantStatus: "completed",
			wantDevice: "15625229038",
			wantLegs:   2,
			wantBill:   27,
		},
		{
			name: "agent does not answer",
			info: telephony.CallInfo{
				ID: "call-no-answer", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, HangupAt: &timeout, EndReason: "no_answer",
				HangupCause: "NO_ANSWER",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &timeout, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", nil, &timeout, "NO_ANSWER"),
				},
			},
			wantStatus: "no_answer",
			wantDevice: "15625229038",
			wantLegs:   2,
			wantBill:   0,
		},
		{
			name: "queue timeout without agent",
			info: telephony.CallInfo{
				ID: "call-queue-timeout", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &timeout,
				EndReason: "timeout", HangupCause: "ALLOTTED_TIMEOUT",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &timeout, "ALLOTTED_TIMEOUT"),
				},
			},
			wantStatus: "timeout",
			wantDevice: "",
			wantLegs:   1,
			wantBill:   57,
		},
		{
			name: "caller hangs up in ivr",
			info: telephony.CallInfo{
				ID: "call-ivr-hangup", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				EndReason: "normal", HangupCause: "NORMAL_CLEARING",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
				},
			},
			wantStatus: "completed",
			wantDevice: "",
			wantLegs:   1,
			wantBill:   27,
		},
		{
			name: "agent transfer to second extension",
			info: telephony.CallInfo{
				ID: "call-transfer", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				HangupCause: "NORMAL_CLEARING",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-target", "outbound", "1001", "callee", &answered, &hangup, "NORMAL_CLEARING"),
				},
			},
			wantStatus: "completed",
			wantDevice: "15625229038",
			wantLegs:   3,
			wantBill:   27,
		},
		{
			name: "caller abandons while waiting",
			info: telephony.CallInfo{
				ID: "call-abandoned", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &timeout,
				EndReason: "abandoned", HangupCause: "ORIGINATOR_CANCEL",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &timeout, "ORIGINATOR_CANCEL"),
				},
			},
			wantStatus: "abandoned",
			wantDevice: "",
			wantLegs:   1,
			wantBill:   57,
		},
		{
			name: "agent rejects the call",
			info: telephony.CallInfo{
				ID: "call-agent-busy", Node: "fs1", Domain: "ssa.dialme.cn",
				State: telephony.StateEnded.String(), Direction: "inbound",
				Caller: "15626585645", Callee: "9999",
				StartedAt: start, AnsweredAt: &answered, HangupAt: &hangup,
				EndReason: "busy", HangupCause: "CALL_REJECTED",
				LegDetails: []telephony.LegInfo{
					leg("leg-caller", "inbound", "", "caller", &answered, &hangup, "NORMAL_CLEARING"),
					leg("leg-agent", "outbound", "15625229038", "agent", nil, &hangup, "CALL_REJECTED"),
				},
			},
			wantStatus: "busy",
			wantDevice: "15625229038",
			wantLegs:   2,
			wantBill:   27,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			record := FromCallInfo(tc.info)
			if record.Call.Status != tc.wantStatus {
				t.Fatalf("status = %q, want %q", record.Call.Status, tc.wantStatus)
			}
			if record.Call.Device != tc.wantDevice {
				t.Fatalf("device = %q, want %q", record.Call.Device, tc.wantDevice)
			}
			if len(record.Legs) != tc.wantLegs {
				t.Fatalf("legs = %d, want %d", len(record.Legs), tc.wantLegs)
			}
			if record.Call.BillSeconds != tc.wantBill {
				t.Fatalf("bill_seconds = %d, want %d", record.Call.BillSeconds, tc.wantBill)
			}
			if record.Call.StartEpoch != start.Unix() {
				t.Fatalf("start_epoch = %d", record.Call.StartEpoch)
			}
		})
	}
}
