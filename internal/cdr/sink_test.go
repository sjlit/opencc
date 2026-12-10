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

	info := telephony.CallInfo{
		CallID:      "call-1",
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
		Legs: []telephony.LegInfo{
			{
				LegID:        "leg-1",
				State:        string(telephony.LegEnded),
				Direction:    "inbound",
				Domain:       "example.com",
				DeviceNumber: "1000",
				Primary:      true,
				StartedAt:    start,
				AnsweredAt:   &answered,
				HangupAt:     &hangup,
				HangupCause:  "NORMAL_CLEARING",
			},
		},
	}

	record := FromCallInfo(info)
	if record.Call.Node != "fs1" || record.Call.CallID != "call-1" {
		t.Fatalf("unexpected call identity: %+v", record.Call)
	}
	if record.Call.CallerDeviceNumber != "1000" {
		t.Fatalf("unexpected caller device %q", record.Call.CallerDeviceNumber)
	}
	if record.Call.State != "ended" {
		t.Fatalf("unexpected state %q", record.Call.State)
	}
	if record.Call.StartedEpoch != 1700000000 || record.Call.AnsweredEpoch != 1700000005 || record.Call.HangupEpoch != 1700000030 {
		t.Fatalf("unexpected epochs: %+v", record.Call)
	}
	if record.Call.BillSeconds != 25 {
		t.Fatalf("unexpected bill seconds %d", record.Call.BillSeconds)
	}
	if len(record.Legs) != 1 {
		t.Fatalf("legs = %d, want 1", len(record.Legs))
	}
	if record.Legs[0].LegID != "leg-1" || record.Legs[0].State != string(telephony.LegEnded) {
		t.Fatalf("unexpected leg: %+v", record.Legs[0])
	}
	if record.Legs[0].DeviceNumber != "1000" {
		t.Fatalf("unexpected leg device %q", record.Legs[0].DeviceNumber)
	}
}

func timePtr(t time.Time) *time.Time { return &t }

func TestFromCallInfoPrefersAgentDevice(t *testing.T) {
	info := telephony.CallInfo{
		CallID: "call-1",
		Node:   "fs1",
		State:  telephony.StateEnded.String(),
		Caller: "1000",
		Callee: "2000",
		Legs: []telephony.LegInfo{
			{LegID: "leg-caller", Primary: true, DeviceNumber: "1000", LegRole: "caller", AnsweredAt: timePtr(time.Unix(1700000001, 0))},
			{LegID: "leg-agent", LegRole: "agent", DeviceNumber: "2000", UserID: 2000, Username: "agent-2000", AnsweredAt: timePtr(time.Unix(1700000002, 0))},
		},
	}
	record := FromCallInfo(info)
	if record.Call.LastAgentDeviceNumber != "2000" {
		t.Fatalf("agent device = %q, want 2000", record.Call.LastAgentDeviceNumber)
	}
	if record.Call.LastAgentUserID != 2000 || record.Call.LastAgentUsername != "agent-2000" {
		t.Fatalf("unexpected last agent: %+v", record.Call)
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
		CallID:     "call-agent",
		Node:       "fs1",
		State:      telephony.StateEnded.String(),
		Domain:     "example.com",
		Direction:  "inbound",
		Caller:     "1000",
		Callee:     "2000",
		StartedAt:  start,
		AnsweredAt: &systemAnswer,
		HangupAt:   &callHangup,
		Legs: []telephony.LegInfo{
			{
				LegID:        "leg-caller",
				State:        string(telephony.LegEnded),
				LegRole:      "caller",
				DeviceNumber: "1000",
				Primary:      true,
				StartedAt:    start,
				AnsweredAt:   &systemAnswer,
				HangupAt:     &callHangup,
				HangupCause:  "NORMAL_CLEARING",
			},
			{
				LegID:          "leg-agent-a",
				State:          string(telephony.LegEnded),
				LegRole:        "agent",
				DeviceNumber:   "2000",
				UserID:         2000,
				Username:       "agent-a",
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
				LegID:          "leg-agent-b",
				State:          string(telephony.LegEnded),
				LegRole:        "agent",
				DeviceNumber:   "2001",
				UserID:         2001,
				Username:       "agent-b",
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
	if record.Call.FirstAgentAnsweredEpoch != firstAnswer.Unix() {
		t.Fatalf("first agent answer = %d, want %d", record.Call.FirstAgentAnsweredEpoch, firstAnswer.Unix())
	}
	if record.Call.LastAgentUserID != 2001 || record.Call.LastAgentUsername != "agent-b" || record.Call.LastQueueName != "vip" {
		t.Fatalf("last agent/queue = %d/%q/%q", record.Call.LastAgentUserID, record.Call.LastAgentUsername, record.Call.LastQueueName)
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

func TestFromCallInfoEndReasons(t *testing.T) {
	cases := []string{"", "normal", "busy", "no_answer", "canceled", "failed", "timeout", "shutdown", "max_duration"}
	for _, reason := range cases {
		info := telephony.CallInfo{
			CallID:    "call-" + reason,
			Node:      "fs1",
			State:     telephony.StateEnded.String(),
			EndReason: reason,
		}
		record := FromCallInfo(info)
		if record.Call.State != "ended" {
			t.Errorf("end reason %q -> state %q", reason, record.Call.State)
		}
		if record.Call.EndReason != reason {
			t.Errorf("end reason = %q, want %q", record.Call.EndReason, reason)
		}
	}
}
