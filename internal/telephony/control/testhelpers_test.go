package control

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony/runtime"
)

type ManagerOptions = runtime.ManagerOptions

var NewManager = runtime.NewManager

const testDomain = "example.com"

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func event(name, leg, callID string) *esl.Event {
	e := esl.NewEvent()
	e.Set("Event-Name", name)
	e.Set("Unique-ID", leg)
	e.Set("variable_cc_call_id", callID)
	e.Set("Caller-Caller-ID-Number", "1000")
	e.Set("Caller-Destination-Number", "2000")
	e.Set("variable_domain_name", "example.com")
	e.Set("Call-Direction", "inbound")
	return e
}

func eventOnNode(name, leg, callID, node string) *esl.Event {
	e := event(name, leg, callID)
	e.Node = node
	return e
}

func bridgeEvent(leg, callID, aLeg, bLeg string) *esl.Event {
	e := event("CHANNEL_BRIDGE", leg, callID)
	e.Set("Bridge-A-Unique-ID", aLeg)
	e.Set("Bridge-B-Unique-ID", bLeg)
	return e
}

func waitFor(t *testing.T, d time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timeout waiting for condition")
}
