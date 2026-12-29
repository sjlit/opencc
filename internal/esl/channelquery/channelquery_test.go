package channelquery

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"reflect"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

type fakeChannelClient struct {
	connected bool
	channels  []esl.ChannelInfo
	err       error
	calls     int
	block     bool
}

func (f *fakeChannelClient) Connected() bool { return f.connected }

func (f *fakeChannelClient) Channels(ctx context.Context) ([]esl.ChannelInfo, error) {
	f.calls++
	if f.block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return f.channels, f.err
}

type fakeLookup struct {
	clients map[string]*fakeChannelClient
}

func (f fakeLookup) Node(name string) (ChannelClient, bool) {
	client, ok := f.clients[name]
	if !ok || client == nil {
		return nil, false
	}
	return client, true
}

func TestListerUnknownOrDisconnectedNode(t *testing.T) {
	disconnected := &fakeChannelClient{connected: false}
	lister := New(fakeLookup{clients: map[string]*fakeChannelClient{
		"off": disconnected,
	}}, nil, time.Second)
	if _, ok := lister.Channels(context.Background(), "missing"); ok {
		t.Fatal("missing node must report ok=false")
	}
	if _, ok := lister.Channels(context.Background(), "off"); ok {
		t.Fatal("disconnected node must report ok=false")
	}
	if disconnected.calls != 0 {
		t.Fatalf("disconnected client was queried %d times", disconnected.calls)
	}
	if _, ok := (Lister{}).Channels(context.Background(), "node"); ok {
		t.Fatal("nil lookup must report ok=false")
	}
}

func TestListerErrorLogsAndFails(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))
	client := &fakeChannelClient{connected: true, err: errors.New("boom")}
	lister := New(fakeLookup{clients: map[string]*fakeChannelClient{"fs1": client}}, logger, time.Second)
	uuids, ok := lister.Channels(context.Background(), "fs1")
	if ok || uuids != nil {
		t.Fatalf("expected failure, got uuids=%v ok=%v", uuids, ok)
	}
	if !bytes.Contains(buf.Bytes(), []byte("cdr janitor channel listing failed")) ||
		!bytes.Contains(buf.Bytes(), []byte("fs1")) {
		t.Fatalf("missing warning log: %s", buf.String())
	}
}

func TestListerTimeout(t *testing.T) {
	client := &fakeChannelClient{connected: true, block: true}
	lister := New(fakeLookup{clients: map[string]*fakeChannelClient{"fs1": client}}, nil, 20*time.Millisecond)
	start := time.Now()
	if _, ok := lister.Channels(context.Background(), "fs1"); ok {
		t.Fatal("timeout must report ok=false")
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
}

func TestListerSuccessExtractsUUIDs(t *testing.T) {
	client := &fakeChannelClient{
		connected: true,
		channels: []esl.ChannelInfo{
			{UUID: "u1", CallUUID: "c1"},
			{UUID: "u2", CallUUID: "u2"},
			{CallUUID: "c3"},
			{UUID: "u4"},
			{},
		},
	}
	lister := New(fakeLookup{clients: map[string]*fakeChannelClient{"fs1": client}}, nil, time.Second)
	uuids, ok := lister.Channels(context.Background(), "fs1")
	if !ok {
		t.Fatal("expected success")
	}
	want := []string{"u1", "c1", "u2", "c3", "u4"}
	if !reflect.DeepEqual(uuids, want) {
		t.Fatalf("uuids=%v, want %v", uuids, want)
	}
}

func TestListerNilContext(t *testing.T) {
	client := &fakeChannelClient{connected: true, channels: []esl.ChannelInfo{{UUID: "u1"}}}
	lister := New(fakeLookup{clients: map[string]*fakeChannelClient{"fs1": client}}, nil, time.Second)
	//nolint:staticcheck // verify defensive nil context handling
	uuids, ok := lister.Channels(nil, "fs1")
	if !ok || len(uuids) != 1 || uuids[0] != "u1" {
		t.Fatalf("unexpected result uuids=%v ok=%v", uuids, ok)
	}
}
