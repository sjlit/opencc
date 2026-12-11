package ivr

import (
	"errors"
	"strings"
)

var ErrFlowNotFound = errors.New("flow not found")

const (
	ResultSuccess  = "@success"
	ResultError    = "@error"
	ResultTimeout  = "@timeout"
	ResultOverflow = "@overflow"
	ResultHangup   = "@hangup"
)

func (f *Flow) StartNode() *Node {
	if f == nil || len(f.Nodes) == 0 {
		return nil
	}
	if f.Start != "" {
		if node := f.Node(f.Start); node != nil {
			return node
		}
	}
	if node := f.Node("start"); node != nil {
		return node
	}
	return &f.Nodes[0]
}

// FallbackNode returns the flow-level fallback node, if configured.
func (f *Flow) FallbackNode() *Node {
	if f == nil || f.Fallback == "" {
		return nil
	}
	return f.Node(f.Fallback)
}

func (f *Flow) Node(id string) *Node {
	if f == nil {
		return nil
	}
	for i := range f.Nodes {
		if f.Nodes[i].ID == id {
			return &f.Nodes[i]
		}
	}
	return nil
}

// Validate checks the runtime-safe contract of a flow. It is intentionally
// stricter about types and required arguments than the old structural check,
// but it does not apply publish-time policy (see Lint).
func (f *Flow) Validate() error {
	issues := f.validateStructure()
	if len(issues) == 0 {
		return nil
	}
	return &ValidationError{Issues: issues}
}

func (f *Flow) Next(current *Node, result string) (*Node, bool) {
	if current == nil {
		return nil, false
	}
	for _, next := range current.Transitions {
		if next.Result == result {
			node := f.Node(next.Next)
			if node != nil {
				return node, true
			}
		}
	}
	// A node with an explicit error edge should also catch timeout/overflow
	// unless it defines a dedicated edge.
	if result == ResultTimeout || result == ResultOverflow {
		for _, next := range current.Transitions {
			if next.Result == ResultError {
				if node := f.Node(next.Next); node != nil {
					return node, true
				}
			}
		}
	}
	return nil, false
}

// resultLabel bounds the metric label cardinality. DTMF results are chosen by
// the caller and must not become Prometheus series; the raw value is still
// stored in cdr_flows.result.
func resultLabel(result string) string {
	result = strings.TrimSpace(result)
	switch result {
	case ResultSuccess, ResultError, ResultTimeout, ResultOverflow, ResultHangup:
		return result
	}
	if result == "" {
		return "unknown"
	}
	return "input"
}
