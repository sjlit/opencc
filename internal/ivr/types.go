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

// FlowDef is a flow definition as stored and exchanged. It is the input of
// Compile; the runtime only ever sees the compiled Flow.
type FlowDef struct {
	ID       string    `json:"id"`
	Domain   string    `json:"domain,omitempty"`
	Name     string    `json:"name"`
	Version  int       `json:"version"`
	Start    string    `json:"start"`
	Fallback string    `json:"fallback,omitempty"`
	Nodes    []NodeDef `json:"nodes"`
}
