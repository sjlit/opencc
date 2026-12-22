package recording

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/telephony/runtime"
)

func TestManagerStartsAndStopsRecording(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	var (
		mutex    sync.Mutex
		commands []string
	)
	server.APIHandler = func(command string) (string, error) {
		mutex.Lock()
		commands = append(commands, command)
		mutex.Unlock()
		return "+OK", nil
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	client := esl.NewClient(esl.Options{
		Name: "fs1", Addr: server.Addr(), Password: "test",
		EventBuffer: 32, WriterPool: 1, CommandTimeout: time.Second, Logger: logger,
	})
	nodes := esl.NewNodeManager(32, client)
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(nodes.Close)

	calls := runtime.NewManager(ctx, logger, runtime.ManagerOptions{DefaultDomain: "example.com"})
	manager := NewManager(calls, nodes, logger, Options{Enabled: true, Root: t.TempDir()})
	calls.AddEventSink(manager)
	t.Cleanup(func() {
		manager.Close()
		calls.Close()
	})

	calls.HandleEvent(event("CHANNEL_CREATE", "caller-leg", map[string]string{
		"variable_cc_call_id":       "call-1",
		"variable_cc_domain":        "example.com",
		"variable_cc_leg_role":      "caller",
		"variable_cc_device_number": "1000",
		"Call-Direction":            "inbound",
	}))
	calls.HandleEvent(event("CHANNEL_CREATE", "agent-leg", map[string]string{
		"variable_cc_call_id":       "call-1",
		"variable_cc_domain":        "example.com",
		"variable_cc_leg_role":      "agent",
		"variable_cc_device_number": "2000",
		"Call-Direction":            "outbound",
	}))
	calls.HandleEvent(event("CHANNEL_ANSWER", "agent-leg", map[string]string{
		"variable_cc_call_id":       "call-1",
		"variable_cc_domain":        "example.com",
		"variable_cc_leg_role":      "agent",
		"variable_cc_device_number": "2000",
	}))
	bridge := event("CHANNEL_BRIDGE", "agent-leg", map[string]string{
		"variable_cc_call_id":       "call-1",
		"variable_cc_domain":        "example.com",
		"variable_cc_leg_role":      "agent",
		"variable_cc_device_number": "2000",
	})
	bridge.Set("Bridge-A-Unique-ID", "caller-leg")
	bridge.Set("Bridge-B-Unique-ID", "agent-leg")
	calls.HandleEvent(bridge)

	waitForCommand(t, &mutex, &commands, "uuid_record caller-leg start ")
	waitForSnapshot(t, calls, "agent-leg", true)

	unbridge := event("CHANNEL_UNBRIDGE", "agent-leg", nil)
	unbridge.Set("Bridge-A-Unique-ID", "caller-leg")
	unbridge.Set("Bridge-B-Unique-ID", "agent-leg")
	calls.HandleEvent(unbridge)
	waitForCommand(t, &mutex, &commands, "uuid_record caller-leg stop ")
}

func event(name, id string, values map[string]string) *esl.Event {
	e := esl.NewEvent()
	e.Node = "fs1"
	e.Set("Event-Name", name)
	e.Set("Unique-ID", id)
	for key, value := range values {
		e.Set(key, value)
	}
	return e
}

func waitForCommand(
	t *testing.T,
	mutex *sync.Mutex,
	commands *[]string,
	prefix string,
) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mutex.Lock()
		found := false
		for _, command := range *commands {
			if strings.HasPrefix(command, prefix) {
				found = true
				break
			}
		}
		mutex.Unlock()
		if found {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("command %q not observed", prefix)
}

func waitForSnapshot(t *testing.T, calls *runtime.Manager, legID string, want bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snapshots := calls.Snapshots("example.com", "fs1")
		for _, snapshot := range snapshots {
			for _, leg := range snapshot.Legs {
				if leg.LegID == legID {
					if (leg.RecordingID != "") == want {
						return
					}
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("leg %s recording state did not become %v", legID, want)
}
