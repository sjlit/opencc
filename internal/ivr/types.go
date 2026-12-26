package ivr

import (
	"encoding/json"
	"errors"
)

// ErrFlowNotFound is returned when a domain has no usable version of a flow.
var ErrFlowNotFound = errors.New("flow not found")

// Fixed results. A result starting with "@" has a meaning defined by the
// engine, and a kind declares which ones it can produce. Any other result is
// a value chosen by the caller, such as the digits they typed.
const (
	ResultSuccess  = "@success"
	ResultError    = "@error"
	ResultTimeout  = "@timeout"
	ResultInvalid  = "@invalid"
	ResultOverflow = "@overflow"
	ResultNoAnswer = "@no_answer"
	ResultBusy     = "@busy"
	ResultTrue     = "@true"
	ResultFalse    = "@false"
	ResultHangup   = "@hangup"
	ResultEnded    = "@ended"
	ResultDigit    = "@digit"
	// ResultReleased is wait_bridge_end's "the agent gave the caller back to
	// the flow" result, produced only when the flow routes it.
	ResultReleased = "@released"
	// ResultOpen / ResultClosed are the schedule node's calendar outcomes.
	ResultOpen   = "@open"
	ResultClosed = "@closed"
)

// Transition routes one result of a node to the next node.
type Transition struct {
	Result string `json:"result"`
	Next   string `json:"next"`
}

// NodeDef is one node as authored. Arguments stays raw until Compile decodes
// it into the kind's argument struct, so numbers never pass through float64.
type NodeDef struct {
	ID          string          `json:"id"`
	Title       string          `json:"title,omitempty"`
	Runnable    string          `json:"runnable"`
	Arguments   json.RawMessage `json:"arguments,omitempty"`
	Transitions []Transition    `json:"transitions,omitempty"`
}

// VariableDef declares a flow variable and its default value.
type VariableDef struct {
	Name    string  `json:"name"`
	Type    string  `json:"type,omitempty"`
	Default *Scalar `json:"default,omitempty"`
}

// ExportDef exposes one flow variable to handed-off agent/callee legs under
// an explicitly named channel variable. Names must start with cc_var_ so an
// export can never overwrite opencc/FreeSWITCH internal channel variables.
type ExportDef struct {
	Variable string `json:"variable"`
	Name     string `json:"name"`
}

// NodePosition is where the web editor draws one node. The engine ignores
// layout; it travels with the immutable flow version so reopening a flow
// restores the same canvas.
type NodePosition struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// FlowLayout stores editor-only canvas positions keyed by node id.
type FlowLayout struct {
	Nodes map[string]NodePosition `json:"nodes,omitempty"`
}

// FlowDef is a flow definition as stored and exchanged. It is the input of
// Compile; the runtime only ever sees the compiled Flow.
type FlowDef struct {
	ID        string        `json:"id"`
	Domain    string        `json:"domain,omitempty"`
	Name      string        `json:"name"`
	Version   int           `json:"version"`
	Start     string        `json:"start"`
	Fallback  string        `json:"fallback,omitempty"`
	Variables []VariableDef `json:"variables,omitempty"`
	Exports   []ExportDef   `json:"exports,omitempty"`
	Nodes     []NodeDef     `json:"nodes"`
	Layout    *FlowLayout   `json:"layout,omitempty"`
}
