package ivr

import (
	"strconv"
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
