package ivr

import "context"

type Transition struct {
	Result string `json:"result"`
	Next   string `json:"next"`
}

type Node struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Runnable    string         `json:"runnable"`
	Arguments   map[string]any `json:"arguments"`
	Transitions []Transition   `json:"transitions"`
}

type Flow struct {
	ID       string `json:"id"`
	Domain   string `json:"domain,omitempty"`
	Name     string `json:"name"`
	Version  int    `json:"version"`
	Start    string `json:"start"`
	Fallback string `json:"fallback,omitempty"`
	Nodes    []Node `json:"nodes"`
}

type Engine interface {
	Start(ctx context.Context, callID string, flow *Flow) error
}
