package cdr

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/telephony"
)

func TestFromCallInfo(t *testing.T) {
	start := time.Unix(1700000000, 0)
	answered := start.Add(5 * time.Second)
	hangup := start.Add(30 * time.Second)
	legAnswered := start.Add(5 * time.Second)
	legHangup := start.Add(30 * time.Second)

	info := telephony.CallInfo{
		ID:          "call-1",
		Node:        "fs1",
		State:       telephony.StateEnded.String(),
		Caller:      "1000",
		Callee:      "2000",
		Domain:      "example.com",
		Direction:   "inbound",
		StartedAt:   start,
		AnsweredAt:  &answered,
		HangupAt:    &hangup,
		HangupCause: "NORMAL_CLEARING",
		LegDetails: []telephony.LegInfo{
			{
				ID:          "leg-1",
				State:       string(telephony.LegEnded),
				Direction:   "inbound",
				Domain:      "example.com",
				Extension:   "1000",
				StartedAt:   start,
				AnsweredAt:  &legAnswered,
				HangupAt:    &legHangup,
				HangupCause: "NORMAL_CLEARING",
			},
		},
	}

	record := FromCallInfo(info)
	if record.Call.Node != "fs1" || record.Call.CallUUID != "call-1" {
		t.Fatalf("unexpected call identity: %+v", record.Call)
	}
	if record.Call.Device != "1000" {
		t.Fatalf("unexpected call device %q", record.Call.Device)
	}
	if record.Call.Status != "completed" {
		t.Fatalf("unexpected status %q", record.Call.Status)
	}
	if record.Call.StartEpoch != 1700000000 || record.Call.AnswerEpoch != 1700000005 || record.Call.HangupEpoch != 1700000030 {
		t.Fatalf("unexpected epochs: %+v", record.Call)
	}
	if record.Call.BillSeconds != 25 {
		t.Fatalf("unexpected bill seconds %d", record.Call.BillSeconds)
	}
	if len(record.Legs) != 1 {
		t.Fatalf("legs = %d, want 1", len(record.Legs))
	}
	if record.Legs[0].LegUUID != "leg-1" || record.Legs[0].Status != string(telephony.LegEnded) {
		t.Fatalf("unexpected leg: %+v", record.Legs[0])
	}
	if record.Legs[0].Device != "1000" {
		t.Fatalf("unexpected leg device %q", record.Legs[0].Device)
	}
}

func TestFromCallInfoPrefersAgentDevice(t *testing.T) {
	info := telephony.CallInfo{
		ID:     "call-1",
		Node:   "fs1",
		State:  telephony.StateEnded.String(),
		Caller: "1000",
		Callee: "2000",
		LegDetails: []telephony.LegInfo{
			{ID: "leg-caller", Primary: true, Extension: "1000"},
			{ID: "leg-agent", Role: "agent", Extension: "2000"},
		},
	}
	record := FromCallInfo(info)
	if record.Call.Device != "2000" {
		t.Fatalf("device = %q, want agent 2000", record.Call.Device)
	}
}

func TestFromCallInfoShutdownStatus(t *testing.T) {
	info := telephony.CallInfo{
		ID:        "call-1",
		Node:      "fs1",
		State:     telephony.StateEnded.String(),
		EndReason: "shutdown",
	}
	record := FromCallInfo(info)
	if record.Call.Status != "interrupted" {
		t.Fatalf("unexpected status %q", record.Call.Status)
	}
}

func TestFromCallInfoEndReasons(t *testing.T) {
	cases := map[string]string{
		"":             "completed",
		"normal":       "completed",
		"busy":         "busy",
		"no_answer":    "no_answer",
		"canceled":     "canceled",
		"failed":       "failed",
		"timeout":      "timeout",
		"abandoned":    "abandoned",
		"shutdown":     "interrupted",
		"max_duration": "interrupted",
	}
	for reason, want := range cases {
		info := telephony.CallInfo{
			ID:        "call-" + reason,
			Node:      "fs1",
			State:     telephony.StateEnded.String(),
			EndReason: reason,
		}
		if got := FromCallInfo(info).Call.Status; got != want {
			t.Errorf("end reason %q -> status %q, want %q", reason, got, want)
		}
	}
}
