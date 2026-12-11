package ivr

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

func TestFlowMetricsRecorded(t *testing.T) {
	domain := "metrics-test.example.com"
	flow := &Flow{ID: "metrics-flow", Version: 42}
	node := &Node{ID: "welcome", Runnable: "playback"}
	labels := map[string]string{
		"domain":       domain,
		"flow_id":      flow.ID,
		"flow_version": "42",
		"node_id":      node.ID,
		"runnable":     node.Runnable,
		"result":       ResultSuccess,
	}
	before := metrics.Counter("ivr_flow_node_total", labels).Load()
	recordNodeMetric(domain, flow, node, ResultSuccess, 1500*time.Millisecond)
	after := metrics.Counter("ivr_flow_node_total", labels).Load()
	if after != before+1 {
		t.Fatalf("node counter = %d, want %d", after, before+1)
	}
	if duration := metrics.Counter("ivr_flow_node_duration_ms_total", labels).Load(); duration < 1500 {
		t.Fatalf("duration counter = %d, want >= 1500", duration)
	}

	fallbackLabels := map[string]string{
		"domain":       domain,
		"flow_id":      flow.ID,
		"flow_version": "42",
		"reason":       "no_route",
	}
	beforeFallback := metrics.Counter("ivr_flow_fallback_total", fallbackLabels).Load()
	recordFlowFallbackMetric(domain, flow, "no_route")
	if afterFallback := metrics.Counter("ivr_flow_fallback_total", fallbackLabels).Load(); afterFallback != beforeFallback+1 {
		t.Fatalf("fallback counter = %d, want %d", afterFallback, beforeFallback+1)
	}

	completedLabels := map[string]string{
		"domain":       domain,
		"flow_id":      flow.ID,
		"flow_version": "42",
		"result":       "hangup",
	}
	beforeCompleted := metrics.Counter("ivr_flow_completed_total", completedLabels).Load()
	recordFlowCompletedMetric(domain, flow, "hangup")
	if afterCompleted := metrics.Counter("ivr_flow_completed_total", completedLabels).Load(); afterCompleted != beforeCompleted+1 {
		t.Fatalf("completed counter = %d, want %d", afterCompleted, beforeCompleted+1)
	}
}

func TestFlowMetricNormalizesInputResult(t *testing.T) {
	domain := "metrics-input.example.com"
	flow := &Flow{ID: "input-flow", Version: 1}
	node := &Node{ID: "account", Runnable: "getdigit"}

	normalized := map[string]string{
		"domain":       domain,
		"flow_id":      flow.ID,
		"flow_version": "1",
		"node_id":      node.ID,
		"runnable":     node.Runnable,
		"result":       "input",
	}
	raw := map[string]string{
		"domain":       domain,
		"flow_id":      flow.ID,
		"flow_version": "1",
		"node_id":      node.ID,
		"runnable":     node.Runnable,
		"result":       "918273645",
	}
	beforeNormalized := metrics.Counter("ivr_flow_node_total", normalized).Load()
	beforeRaw := metrics.Counter("ivr_flow_node_total", raw).Load()

	recordNodeMetric(domain, flow, node, "918273645", time.Millisecond)

	if after := metrics.Counter("ivr_flow_node_total", normalized).Load(); after != beforeNormalized+1 {
		t.Fatalf("normalized counter = %d, want %d", after, beforeNormalized+1)
	}
	if after := metrics.Counter("ivr_flow_node_total", raw).Load(); after != beforeRaw {
		t.Fatalf("raw digit series was created: %d -> %d", beforeRaw, after)
	}
}
