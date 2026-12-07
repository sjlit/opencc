package ivr

import "context"

type Next struct {
	Result string `json:"result"`
	Target string `json:"target"`
}

type Node struct {
	ID      string         `json:"id"`
	Title   string         `json:"title"`
	Runable string         `json:"runable"`
	Args    map[string]any `json:"args"`
	Nexts   []Next         `json:"nexts"`
}

type Flow struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Nodes []Node `json:"nodes"`
}

type Engine interface {
	Start(ctx context.Context, callID string, flow *Flow) error
}
