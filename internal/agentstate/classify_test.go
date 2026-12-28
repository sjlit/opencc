package agentstate

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/telephony"
)

func TestClassifyAgentState(t *testing.T) {
	now := time.Unix(1700000000, 0)
	until := now.Add(10 * time.Second)
	connected := now.Add(-5 * time.Second)
	cases := []struct {
		name string
		view telephony.AgentView
		want string
	}{
		{"logged out", telephony.AgentView{Domain: "example.com", ACDState: telephony.AcdLoggedOut}, reports.StateLoggedOut},
		{"paused", telephony.AgentView{ACDState: telephony.AcdPaused, PauseReason: "break"}, reports.StatePaused},
		{"ringing", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true, Assignment: &telephony.AcdAssignmentInfo{CallID: "c1", OfferedAt: now}}, reports.StateRinging},
		{"talking", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true, Assignment: &telephony.AcdAssignmentInfo{CallID: "c1", ConnectedAt: &connected}}, reports.StateTalking},
		{"wrap up state", telephony.AgentView{ACDState: telephony.AcdWrapUp, Registered: true, WrapUpUntil: &until}, reports.StateWrapUp},
		{"cooldown", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true, NextEligibleAt: &until}, reports.StateWrapUp},
		{"unavailable", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: false}, reports.StateUnavailable},
		{"idle", telephony.AgentView{ACDState: telephony.AcdAvailable, Registered: true}, reports.StateIdle},
	}
	for _, tc := range cases {
		got := Classify(tc.view, now)
		if got.State != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.name, got.State, tc.want)
		}
	}
	ring := Classify(telephony.AgentView{ACDState: telephony.AcdAvailable, Assignment: &telephony.AcdAssignmentInfo{CallID: "call-9"}}, now)
	if ring.CallID != "call-9" {
		t.Fatalf("ringing call_id = %q", ring.CallID)
	}
	pause := Classify(telephony.AgentView{ACDState: telephony.AcdPaused, PauseReason: "break"}, now)
	if pause.PauseReason != "break" {
		t.Fatalf("pause reason = %q", pause.PauseReason)
	}
}
