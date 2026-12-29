package push

import (
	"encoding/json"
	"io"
	"log/slog"
	"testing"

	"github.com/sjlit/opencc/internal/realtime/schema"
)

func BenchmarkHubApplyState100Clients(b *testing.B) {
	const clients = 100
	h := NewHub(HubOptions{
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		SendQueueSize: 64,
	})
	stop := make(chan struct{})
	defer close(stop)
	for i := 0; i < clients; i++ {
		client := &Client{
			hub:    h,
			domain: "example.com",
			send:   make(chan []byte, 64),
			done:   make(chan struct{}),
			subs: map[string]*subscription{
				"sub": {
					id:    "sub",
					types: []string{schema.TypeCallState},
				},
			},
		}
		h.clients[client] = struct{}{}
		if h.domainClients[client.domain] == nil {
			h.domainClients[client.domain] = make(map[*Client]struct{})
		}
		h.domainClients[client.domain][client] = struct{}{}
		go func(c *Client) {
			for {
				select {
				case <-c.send:
				case <-stop:
					return
				}
			}
		}(client)
	}
	items := []json.RawMessage{
		json.RawMessage(`{"call_id":"call-1","node":"fs1","state":"ringing"}`),
		json.RawMessage(`{"call_id":"call-1","node":"fs1","state":"answered"}`),
	}
	change := schema.StateChange{
		Action: schema.ActionUpsert,
		Key:    "fs1/call-1",
		CallID: "call-1",
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		change.Item = items[i&1]
		h.ApplyState("example.com", schema.TypeCallState, []schema.StateChange{change})
	}
}
