package esl_test

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
)

func TestClientReconnect(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := server.Addr()

	client := esl.NewClient(esl.Options{
		Name:           "test",
		Addr:           addr,
		Password:       "test",
		EventBuffer:    16,
		WriterPool:     2,
		CommandTimeout: time.Second,
		ReconnectMin:   50 * time.Millisecond,
		ReconnectMax:   300 * time.Millisecond,
		Logger:         testLogger(),
	})
	reconnected := make(chan struct{}, 1)
	client.SetReconnectHandler(func() {
		select {
		case reconnected <- struct{}{}:
		default:
		}
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if !client.Connected() {
		t.Fatal("client not connected")
	}
	select {
	case <-reconnected:
		t.Fatal("reconnect handler fired for the initial connection")
	default:
	}

	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for client.Connected() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if client.Connected() {
		t.Fatal("client should be disconnected")
	}

	server, err = fake.Start(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	deadline = time.Now().Add(5 * time.Second)
	for !client.Connected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if !client.Connected() {
		t.Fatal("client did not reconnect")
	}

	select {
	case <-reconnected:
	case <-time.After(time.Second):
		t.Fatal("reconnect handler was not invoked")
	}

	deadline = time.Now().Add(3 * time.Second)
	for client.Stats().WriterCount == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := client.API(ctx, "status"); err != nil {
		t.Fatal(err)
	}
}

func TestNodeManagerReconnectEvents(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := server.Addr()
	client := esl.NewClient(esl.Options{
		Name:           "fs1",
		Addr:           addr,
		Password:       "test",
		EventBuffer:    16,
		WriterPool:     1,
		CommandTimeout: time.Second,
		ReconnectMin:   20 * time.Millisecond,
		ReconnectMax:   100 * time.Millisecond,
		Logger:         testLogger(),
	})
	nodes := esl.NewNodeManager(16, client)
	ctx := t.Context()
	if err := nodes.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer nodes.Close()

	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	server, err = fake.Start(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	select {
	case node := <-nodes.ReconnectEvents():
		if node != "fs1" {
			t.Fatalf("reconnect node = %q", node)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("node manager did not report reconnect")
	}
}
