package ivr

import (
	"errors"
	"fmt"
	"strings"
)

var ErrFlowNotFound = errors.New("flow not found")

var knownRunables = map[string]struct{}{
	"start":      {},
	"playback":   {},
	"menu":       {},
	"getdigit":   {},
	"condition":  {},
	"assignment": {},
	"sleep":      {},
	"transfer":   {},
	"hangup":     {},
	"queue":      {},
}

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

func (f *Flow) Validate() error {
	if f == nil || len(f.Nodes) == 0 {
		return fmt.Errorf("flow has no nodes")
	}
	if f.Start != "" && f.Node(f.Start) == nil {
		return fmt.Errorf("flow start node %q not found", f.Start)
	}
	seen := make(map[string]struct{}, len(f.Nodes))
	for i := range f.Nodes {
		node := &f.Nodes[i]
		if node.ID == "" {
			return fmt.Errorf("flow node at index %d has no id", i)
		}
		if _, ok := seen[node.ID]; ok {
			return fmt.Errorf("duplicate flow node %q", node.ID)
		}
		seen[node.ID] = struct{}{}
	}
	for i := range f.Nodes {
		node := &f.Nodes[i]
		if node.Runable == "" {
			return fmt.Errorf("flow node %q has no runable", node.ID)
		}
		if _, ok := knownRunables[node.Runable]; !ok {
			return fmt.Errorf("flow node %q has unknown runable %q", node.ID, node.Runable)
		}
		if node.Runable == "queue" {
			value, ok := node.Args["queue"]
			if !ok || strings.TrimSpace(fmt.Sprint(value)) == "" {
				return fmt.Errorf("flow node %q queue is required", node.ID)
			}
		}
		for _, next := range node.Nexts {
			if strings.TrimSpace(next.Result) == "" {
				return fmt.Errorf("flow node %q has empty next result", node.ID)
			}
			if f.Node(next.Target) == nil {
				return fmt.Errorf("flow node %q references missing target %q", node.ID, next.Target)
			}
		}
	}
	return nil
}

func (f *Flow) Next(current *Node, result string) (*Node, bool) {
	if current == nil {
		return nil, false
	}
	for _, next := range current.Nexts {
		if next.Result == result {
			node := f.Node(next.Target)
			if node != nil {
				return node, true
			}
		}
	}
	// A node with an explicit error edge should also catch timeout/overflow
	// unless it defines a dedicated edge.
	if result == ResultTimeout || result == ResultOverflow {
		for _, next := range current.Nexts {
			if next.Result == ResultError {
				if node := f.Node(next.Target); node != nil {
					return node, true
				}
			}
		}
	}
	return nil, false
}
