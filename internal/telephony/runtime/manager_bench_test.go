package runtime

import (
	"fmt"
	"testing"

	"github.com/sjlit/opencc/internal/esl"
)

func BenchmarkManagerLifecycle(b *testing.B) {
	mgr := NewManager(b.Context(), testLogger(), ManagerOptions{DefaultDomain: "example.com"})
	defer mgr.Close()
	mgr.SetNodeReady("fs1", true)

	const callPool = 256
	type lifecycle struct {
		events [4]*esl.Event
	}
	cycles := make([]lifecycle, callPool)
	for i := range cycles {
		callID := fmt.Sprintf("call-%d", i)
		legID := fmt.Sprintf("leg-%d", i)
		for j, name := range []string{
			"CHANNEL_CREATE", "CHANNEL_ANSWER", "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY",
		} {
			e := eventOnNode(name, legID, callID, "fs1")
			e.Set("variable_domain_name", "example.com")
			cycles[i].events[j] = e
		}
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		index := i % callPool
		if i > 0 && index == 0 {
			mgr.mu.Lock()
			clear(mgr.closedCalls)
			mgr.mu.Unlock()
		}
		for _, e := range cycles[index].events {
			mgr.HandleEvent(e)
		}
	}
}
