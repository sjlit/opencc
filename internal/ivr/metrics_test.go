package ivr

import (
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

func TestFlowMetricsRecorded(t *testing.T) {
	domain := "metrics-test.example.com"
	flow := &Flow{ID: "metrics-flow", Version: 42}
	node := &Node{NodeDef: NodeDef{ID: "welcome", Runnable: "playback"}}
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
	if after := metrics.Counter("ivr_flow_node_total", labels).Load(); after != before+1 {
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
	if after := metrics.Counter("ivr_flow_fallback_total", fallbackLabels).Load(); after != beforeFallback+1 {
		t.Fatalf("fallback counter = %d, want %d", after, beforeFallback+1)
	}

	for _, result := range []string{"hangup", "handoff", "canceled", "no_route", "fallback_failed", "max_steps"} {
		completed := map[string]string{
			"domain": domain, "flow_id": flow.ID, "flow_version": "42", "result": result,
		}
		before := metrics.Counter("ivr_flow_completed_total", completed).Load()
		recordFlowCompletedMetric(domain, flow, result)
		if after := metrics.Counter("ivr_flow_completed_total", completed).Load(); after != before+1 {
			t.Fatalf("completed %s = %d, want %d", result, after, before+1)
		}
	}

	// A flow without an id, as when a node failed before the flow was
	// known, still gets a label set.
	if labels := flowMetricLabels(domain, nil); labels["flow_id"] != "" || labels["flow_version"] != "0" {
		t.Fatalf("labels of a missing flow = %v", labels)
	}
}

func TestFlowMetricsIgnoreANodeThatNeverRan(t *testing.T) {
	before := metrics.Counter("ivr_flow_node_total", map[string]string{"domain": "x", "flow_id": "y", "flow_version": "0", "node_id": "", "runnable": "", "result": "unknown"}).Load()
	recordNodeMetric("x", nil, nil, "", 0)
	after := metrics.Counter("ivr_flow_node_total", map[string]string{"domain": "x", "flow_id": "y", "flow_version": "0", "node_id": "", "runnable": "", "result": "unknown"}).Load()
	if before != after {
		t.Fatalf("a missing node was recorded: %d -> %d", before, after)
	}
}

func TestResultLabelBoundsTheCardinality(t *testing.T) {
	cases := map[string]string{
		// The results the engine defines keep their spelling.
		ResultSuccess: ResultSuccess, ResultError: ResultError, ResultTimeout: ResultTimeout,
		ResultInvalid: ResultInvalid, ResultOverflow: ResultOverflow, ResultNoAnswer: ResultNoAnswer,
		ResultBusy: ResultBusy, ResultTrue: ResultTrue, ResultFalse: ResultFalse, ResultHangup: ResultHangup,
		ResultEnded: ResultEnded, ResultDigit: ResultDigit,
		// A value the caller chose is data, not a Prometheus series.
		"1":     "input",
		"4821":  "input",
		"#":     "input",
		"":      "unknown",
		"  ":    "unknown",
		"@hang": "input",
	}
	for result, want := range cases {
		if got := resultLabel(result); got != want {
			t.Errorf("resultLabel(%q) = %q, want %q", result, got, want)
		}
	}
}

func TestEveryDeclaredResultHasAFixedLabel(t *testing.T) {
	// A result a kind can produce must never be folded into "input".
	for _, name := range KindNames() {
		kind, _ := LookupKind(name)
		for _, outcome := range kind.Outcomes() {
			if resultLabel(outcome.Value) != outcome.Value {
				t.Errorf("%s produces %q, which is labelled %q", name, outcome.Value, resultLabel(outcome.Value))
			}
		}
	}
}
