package esl_test

import (
	"context"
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
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if !client.Connected() {
		t.Fatal("client not connected")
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

	deadline = time.Now().Add(3 * time.Second)
	for client.Stats().WriterCount == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := client.API(ctx, "status"); err != nil {
		t.Fatal(err)
	}
}
