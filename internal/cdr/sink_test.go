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

func TestFromCallInfoAgentTimeline(t *testing.T) {
	start := time.Unix(1700000000, 0)
	systemAnswer := start.Add(1 * time.Second)
	firstAnswer := start.Add(10 * time.Second)
	firstBridge := start.Add(11 * time.Second)
	firstHangup := start.Add(30 * time.Second)
	secondAnswer := start.Add(35 * time.Second)
	secondBridge := start.Add(36 * time.Second)
	secondHangup := start.Add(50 * time.Second)
	callHangup := start.Add(50 * time.Second)

	info := telephony.CallInfo{
		ID:         "call-agent",
		Node:       "fs1",
		State:      telephony.StateEnded.String(),
		Domain:     "example.com",
		Direction:  "inbound",
		Caller:     "1000",
		Callee:     "2000",
		StartedAt:  start,
		AnsweredAt: &systemAnswer,
		HangupAt:   &callHangup,
		LegDetails: []telephony.LegInfo{
			{
				ID:          "leg-caller",
				State:       string(telephony.LegEnded),
				Role:        "caller",
				Extension:   "1000",
				Primary:     true,
				StartedAt:   start,
				AnsweredAt:  &systemAnswer,
				HangupAt:    &callHangup,
				HangupCause: "NORMAL_CLEARING",
			},
			{
				ID:             "leg-agent-a",
				State:          string(telephony.LegEnded),
				Role:           "agent",
				Extension:      "2000",
				QueueAttemptID: "attempt-1",
				QueueName:      "support",
				RecordingID:    "rec-a",
				StartedAt:      start.Add(5 * time.Second),
				AnsweredAt:     &firstAnswer,
				BridgedAt:      &firstBridge,
				HangupAt:       &firstHangup,
				HangupCause:    "NORMAL_CLEARING",
			},
			{
				ID:             "leg-agent-b",
				State:          string(telephony.LegEnded),
				Role:           "agent",
				Extension:      "2001",
				QueueAttemptID: "attempt-2",
				QueueName:      "vip",
				RecordingID:    "rec-b",
				StartedAt:      start.Add(31 * time.Second),
				AnsweredAt:     &secondAnswer,
				BridgedAt:      &secondBridge,
				HangupAt:       &secondHangup,
				HangupCause:    "NORMAL_CLEARING",
			},
		},
	}

	record := FromCallInfo(info)
	if record.Call.FirstAgentAnswerEpoch != firstAnswer.Unix() {
		t.Fatalf("first agent answer = %d, want %d", record.Call.FirstAgentAnswerEpoch, firstAnswer.Unix())
	}
	if record.Call.LastAgent != "2001" || record.Call.LastQueue != "vip" {
		t.Fatalf("last agent/queue = %q/%q", record.Call.LastAgent, record.Call.LastQueue)
	}
	wantTalk := int64((firstHangup.Sub(firstBridge) + secondHangup.Sub(secondBridge)) / time.Second)
	if record.Call.AgentTalkSeconds != wantTalk {
		t.Fatalf("agent talk = %d, want %d", record.Call.AgentTalkSeconds, wantTalk)
	}
	if record.Call.TransferCount != 1 {
		t.Fatalf("transfer count = %d, want 1", record.Call.TransferCount)
	}
	if record.Call.BillSeconds != int64(callHangup.Sub(systemAnswer)/time.Second) {
		t.Fatalf("bill seconds = %d", record.Call.BillSeconds)
	}
	if len(record.Legs) != 3 {
		t.Fatalf("legs = %d, want 3", len(record.Legs))
	}
	if record.Legs[1].QueueAttemptID != "attempt-1" || record.Legs[1].RecordingID != "rec-a" {
		t.Fatalf("unexpected agent leg: %+v", record.Legs[1])
	}
	if record.Legs[1].BridgedEpoch != firstBridge.Unix() || record.Legs[1].BillSeconds != int64(firstHangup.Sub(firstAnswer)/time.Second) {
		t.Fatalf("unexpected agent timings: %+v", record.Legs[1])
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
