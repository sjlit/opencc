package esl

import (
	"testing"
	"time"
)

func TestParsePlainEvent(t *testing.T) {
	e := parsePlainEvent([]byte("Event-Name: CHANNEL_ANSWER\nUnique-ID: abc\nEvent-Date-Timestamp: 1700000000000000\nvariable_cc_call_id: call-1\n"))
	if e.Name() != "CHANNEL_ANSWER" {
		t.Fatalf("unexpected name %q", e.Name())
	}
	if e.UniqueID() != "abc" {
		t.Fatalf("unexpected id %q", e.UniqueID())
	}
	if e.Get("variable_cc_call_id") != "call-1" {
		t.Fatalf("unexpected call id")
	}
	if got := e.Timestamp().Unix(); got != 1700000000 {
		t.Fatalf("unexpected timestamp %d", got)
	}
	if e.Timestamp().IsZero() || time.Since(e.Timestamp()) < 0 {
		t.Fatal("invalid timestamp")
	}
}

func TestEventGetterSkipsEmpty(t *testing.T) {
	e := NewEvent()
	e.Set("a", "")
	e.Set("b", "value")
	if got := e.Getter("a", "b"); got != "value" {
		t.Fatalf("unexpected getter result %q", got)
	}
}

func TestEventGetIsCaseInsensitive(t *testing.T) {
	e := NewEvent()
	e.Set("Bridge-A-Unique-ID", "leg-a")
	if got := e.Get("Bridge-A-Unique-Id"); got != "leg-a" {
		t.Fatalf("unexpected case-insensitive value %q", got)
	}
}

func TestParsePlainEventKeepsLiteralPlus(t *testing.T) {
	e := parsePlainEvent([]byte("Caller-Caller-ID-Number: +8613800138000%40example.com\n"))
	if got := e.Get("Caller-Caller-ID-Number"); got != "+8613800138000@example.com" {
		t.Fatalf("unexpected decoded value %q", got)
	}
}

func TestParsePlainEventDecodesEncodedPlus(t *testing.T) {
	e := parsePlainEvent([]byte("Caller-Caller-ID-Number: %2B8613800138000\n"))
	if got := e.Get("Caller-Caller-ID-Number"); got != "+8613800138000" {
		t.Fatalf("unexpected decoded value %q", got)
	}
}

func TestParsePlainEventKeepsInvalidPercentValue(t *testing.T) {
	e := parsePlainEvent([]byte("variable_note: 100%25 done%zz\n"))
	if got := e.Get("variable_note"); got != "100%25 done%zz" {
		t.Fatalf("unexpected decoded value %q", got)
	}
}
