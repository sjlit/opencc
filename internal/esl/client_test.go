package esl_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/esl/fake"
	"github.com/sjlit/opencc/internal/metrics"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestClientAPIAndEvent(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client := esl.NewClient(esl.Options{
		Name:           "test",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    16,
		WriterPool:     2,
		CommandTimeout: time.Second,
		Logger:         testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if !client.Connected() {
		t.Fatal("client not connected")
	}

	body, err := client.API(ctx, "status")
	if err != nil {
		t.Fatal(err)
	}
	if body != "OK" {
		t.Fatalf("unexpected api body %q", body)
	}

	event := esl.NewEvent()
	event.Set("Event-Name", "CHANNEL_CREATE")
	event.Set("Unique-ID", "test-uuid")
	event.Set("Caller-Caller-ID-Number", "1000")
	if err := server.SendEvent(event); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-client.Events():
		if got.Name() != "CHANNEL_CREATE" {
			t.Fatalf("unexpected event name %q", got.Name())
		}
		if got.UniqueID() != "test-uuid" {
			t.Fatalf("unexpected unique id %q", got.UniqueID())
		}
		if got.Node != "test" {
			t.Fatalf("unexpected node %q", got.Node)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for event")
	}
}

func TestClientCommandTimeout(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.APIHandler = func(string) (string, error) {
		time.Sleep(150 * time.Millisecond)
		return "late", nil
	}

	client := esl.NewClient(esl.Options{
		Name:           "test",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    8,
		WriterPool:     1,
		CommandTimeout: 20 * time.Millisecond,
		Logger:         testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if _, err := client.API(context.Background(), "slow"); err == nil {
		t.Fatal("expected timeout")
	}
}

func TestClientAuthFailure(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.Password = "correct"

	client := esl.NewClient(esl.Options{
		Name:           "test",
		Addr:           server.Addr(),
		Password:       "wrong",
		EventBuffer:    8,
		WriterPool:     1,
		CommandTimeout: 100 * time.Millisecond,
		ReconnectMin:   20 * time.Millisecond,
		ReconnectMax:   50 * time.Millisecond,
		Logger:         testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if client.Connected() {
		t.Fatal("client should not be connected with a wrong password")
	}
	_ = client.Close()
}

func TestClientChannels(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	server.APIHandler = func(command string) (string, error) {
		if command != "show channels as json" {
			return "-ERR unexpected command", nil
		}
		return `{"row_count":1,"rows":[{"uuid":"uuid-1","call_uuid":"call-1","name":"1000","direction":"inbound","created_epoch":"1700000000"}]}`, nil
	}

	client := esl.NewClient(esl.Options{
		Name:           "test",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    8,
		WriterPool:     1,
		CommandTimeout: time.Second,
		Logger:         testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	channels, err := client.Channels(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 1 || channels[0].UUID != "uuid-1" || channels[0].CallUUID != "call-1" {
		t.Fatalf("unexpected channels: %+v", channels)
	}
}

func TestClientExecuteAndHangup(t *testing.T) {
	server, err := fake.Start("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()

	client := esl.NewClient(esl.Options{
		Name:           "test",
		Addr:           server.Addr(),
		Password:       "test",
		EventBuffer:    8,
		WriterPool:     1,
		CommandTimeout: time.Second,
		Logger:         testLogger(),
	})
	ctx := t.Context()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	if err := client.Execute(ctx, "uuid-1", "playback", "demo.wav"); err != nil {
		t.Fatal(err)
	}
	if err := client.Hangup(ctx, "uuid-1", "NORMAL_CLEARING"); err != nil {
		t.Fatal(err)
	}
}

func TestClientCommandDurationMetricRecordsError(t *testing.T) {
	client := esl.NewClient(esl.Options{Name: "esl-metric-test-node"})
	if _, err := client.API(context.Background(), "show channels"); err == nil {
		t.Fatal("expected unstarted client API to fail")
	}
	var buf bytes.Buffer
	if err := metrics.WritePrometheus(&buf); err != nil {
		t.Fatal(err)
	}
	want := `esl_command_duration_seconds_count{command="api:show",node="esl-metric-test-node",result="error"} 1`
	if !strings.Contains(buf.String(), want) {
		t.Fatalf("missing %q in metrics:\n%s", want, buf.String())
	}
}
