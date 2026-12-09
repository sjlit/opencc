package esl_test

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

func TestClientHeartbeatTimeoutReconnects(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client := esl.NewClient(esl.Options{
		Name:             "test",
		Addr:             server.Addr(),
		Password:         "test",
		EventBuffer:      16,
		WriterPool:       1,
		CommandTimeout:   time.Second,
		HeartbeatTimeout: 120 * time.Millisecond,
		ReconnectMin:     20 * time.Millisecond,
		ReconnectMax:     50 * time.Millisecond,
		Logger:           testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	deadline := time.Now().Add(3 * time.Second)
	for client.Stats().ReconnectCount == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if client.Stats().ReconnectCount == 0 {
		t.Fatal("client did not reconnect after heartbeat timeout")
	}
}

func TestClientHeartbeatPreventsReconnect(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client := esl.NewClient(esl.Options{
		Name:             "test",
		Addr:             server.Addr(),
		Password:         "test",
		EventBuffer:      16,
		WriterPool:       1,
		CommandTimeout:   time.Second,
		HeartbeatTimeout: 300 * time.Millisecond,
		ReconnectMin:     20 * time.Millisecond,
		ReconnectMax:     50 * time.Millisecond,
		Logger:           testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	// Make sure the fake server has registered the reader before relying on
	// heartbeat delivery.
	probe := esl.NewEvent()
	probe.Set("Event-Name", "HEARTBEAT")
	deadline := time.Now().Add(2 * time.Second)
probeLoop:
	for {
		if err := server.SendEvent(probe); err != nil {
			t.Fatal(err)
		}
		select {
		case <-client.Events():
			break probeLoop
		case <-time.After(20 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("reader did not receive events")
			}
		}
	}

	// Drain events so the fake node cannot block on a full channel.
	go func() {
		for {
			select {
			case <-client.Events():
			case <-ctx.Done():
				return
			}
		}
	}()

	heartbeat := esl.NewEvent()
	heartbeat.Set("Event-Name", "HEARTBEAT")
	for range 6 {
		if err := server.SendEvent(heartbeat); err != nil {
			t.Fatal(err)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if got := client.Stats().ReconnectCount; got != 0 {
		t.Fatalf("unexpected reconnect count %d", got)
	}
	if !client.Connected() {
		t.Fatal("client should still be connected")
	}
}

func TestClientHeartbeatIgnoresOtherEvents(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client := esl.NewClient(esl.Options{
		Name:             "test",
		Addr:             server.Addr(),
		Password:         "test",
		EventBuffer:      32,
		WriterPool:       1,
		CommandTimeout:   time.Second,
		HeartbeatTimeout: 150 * time.Millisecond,
		ReconnectMin:     20 * time.Millisecond,
		ReconnectMax:     50 * time.Millisecond,
		Logger:           testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	heartbeat := esl.NewEvent()
	heartbeat.Set("Event-Name", "HEARTBEAT")
	deadline := time.Now().Add(2 * time.Second)
probe:
	for {
		if err := server.SendEvent(heartbeat); err != nil {
			t.Fatal(err)
		}
		select {
		case <-client.Events():
			break probe
		case <-time.After(20 * time.Millisecond):
			if time.Now().After(deadline) {
				t.Fatal("reader did not receive the heartbeat probe")
			}
		}
	}
	go func() {
		for {
			select {
			case <-client.Events():
			case <-ctx.Done():
				return
			}
		}
	}()

	// Only HEARTBEAT refreshes liveness. Other traffic must not mask a stalled
	// heartbeat channel.
	other := esl.NewEvent()
	other.Set("Event-Name", "CHANNEL_CREATE")
	deadline = time.Now().Add(2 * time.Second)
	for client.Stats().ReconnectCount == 0 && time.Now().Before(deadline) {
		_ = server.SendEvent(other)
		time.Sleep(20 * time.Millisecond)
	}
	if client.Stats().ReconnectCount == 0 {
		t.Fatal("client did not reconnect without heartbeat events")
	}
}
