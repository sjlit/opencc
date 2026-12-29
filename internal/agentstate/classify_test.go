package agentstate

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/reports"
	tpregistry "github.com/sjlit/opencc/internal/telephony/registry"
)

func TestClassifyAgentState(t *testing.T) {
	now := time.Unix(1700000000, 0)
	until := now.Add(10 * time.Second)
	connected := now.Add(-5 * time.Second)
	cases := []struct {
		name string
		view tpregistry.AgentView
		want string
	}{
		{"logged out", tpregistry.AgentView{Domain: "example.com", ACDState: tpregistry.AcdStateLoggedOut}, reports.StateLoggedOut},
		{"paused", tpregistry.AgentView{ACDState: tpregistry.AcdStatePaused, PauseReason: "break"}, reports.StatePaused},
		{"ringing", tpregistry.AgentView{ACDState: tpregistry.AcdStateAvailable, Registered: true, Assignment: &tpregistry.AcdAssignmentInfo{CallID: "c1", OfferedAt: now}}, reports.StateRinging},
		{"talking", tpregistry.AgentView{ACDState: tpregistry.AcdStateAvailable, Registered: true, Assignment: &tpregistry.AcdAssignmentInfo{CallID: "c1", ConnectedAt: &connected}}, reports.StateTalking},
		{"wrap up state", tpregistry.AgentView{ACDState: tpregistry.AcdStateWrapUp, Registered: true, WrapUpUntil: &until}, reports.StateWrapUp},
		{"cooldown", tpregistry.AgentView{ACDState: tpregistry.AcdStateAvailable, Registered: true, NextEligibleAt: &until}, reports.StateWrapUp},
		{"unavailable", tpregistry.AgentView{ACDState: tpregistry.AcdStateAvailable, Registered: false}, reports.StateUnavailable},
		{"idle", tpregistry.AgentView{ACDState: tpregistry.AcdStateAvailable, Registered: true}, reports.StateIdle},
	}
	for _, tc := range cases {
		got := Classify(tc.view, now)
		if got.State != tc.want {
			t.Errorf("%s: state = %q, want %q", tc.name, got.State, tc.want)
		}
	}
	ring := Classify(tpregistry.AgentView{ACDState: tpregistry.AcdStateAvailable, Assignment: &tpregistry.AcdAssignmentInfo{CallID: "call-9"}}, now)
	if ring.CallID != "call-9" {
		t.Fatalf("ringing call_id = %q", ring.CallID)
	}
	pause := Classify(tpregistry.AgentView{ACDState: tpregistry.AcdStatePaused, PauseReason: "break"}, now)
	if pause.PauseReason != "break" {
		t.Fatalf("pause reason = %q", pause.PauseReason)
	}
}
