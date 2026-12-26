package ivr

import (
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/metrics"
)

func flowMetricLabels(domain string, flow *Flow) map[string]string {
	if flow == nil {
		flow = &Flow{}
	}
	return map[string]string{
		"domain":       domain,
		"flow_id":      flow.ID,
		"flow_version": strconv.Itoa(flow.Version),
	}
}

func recordNodeMetric(domain string, flow *Flow, node *Node, result string, elapsed time.Duration) {
	if node == nil {
		return
	}
	labels := flowMetricLabels(domain, flow)
	labels["node_id"] = node.ID
	labels["runnable"] = node.Runnable
	labels["result"] = resultLabel(result)
	metrics.Counter("ivr_flow_node_total", labels).Add(1)
	if elapsed > 0 {
		metrics.Counter("ivr_flow_node_duration_ms_total", labels).Add(uint64(elapsed.Milliseconds()))
	}
}

func recordFlowCompletedMetric(domain string, flow *Flow, result string) {
	labels := flowMetricLabels(domain, flow)
	labels["result"] = result
	metrics.Counter("ivr_flow_completed_total", labels).Add(1)
}

func recordFlowFallbackMetric(domain string, flow *Flow, reason string) {
	labels := flowMetricLabels(domain, flow)
	labels["reason"] = reason
	metrics.Counter("ivr_flow_fallback_total", labels).Add(1)
}

// fixedResults are the results whose spelling the engine defines.
var fixedResults = map[string]bool{
	ResultSuccess:  true,
	ResultError:    true,
	ResultTimeout:  true,
	ResultInvalid:  true,
	ResultOverflow: true,
	ResultNoAnswer: true,
	ResultBusy:     true,
	ResultTrue:     true,
	ResultFalse:    true,
	ResultHangup:   true,
	ResultEnded:    true,
	ResultDigit:    true,
	ResultReleased: true,
	ResultOpen:     true,
	ResultClosed:   true,
}

// resultLabel bounds the metric label cardinality. A value the caller chose
// must not become a Prometheus series; persisted flow_run_steps.result uses it.
func resultLabel(result string) string {
	result = strings.TrimSpace(result)
	switch {
	case fixedResults[result]:
		return result
	case result == "":
		return "unknown"
	}
	return "input"
}
