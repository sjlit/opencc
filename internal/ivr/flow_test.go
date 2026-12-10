package ivr

import "testing"

func TestDefaultFlow(t *testing.T) {
	flow := DefaultFlow()
	if err := flow.Validate(); err != nil {
		t.Fatal(err)
	}
	if flow.StartNode() == nil || flow.StartNode().ID != "start" {
		t.Fatalf("unexpected start node: %+v", flow.StartNode())
	}
	if _, ok := flow.Next(flow.Node("start"), ResultSuccess); !ok {
		t.Fatal("start -> welcome missing")
	}
	if node, ok := flow.Next(flow.Node("menu"), "1"); !ok || node.ID != "pressed" {
		t.Fatalf("menu result 1 -> %+v, ok=%v", node, ok)
	}
	if node, ok := flow.Next(flow.Node("menu"), ResultTimeout); !ok || node.ID != "hangup" {
		t.Fatalf("menu timeout -> %+v, ok=%v", node, ok)
	}
	if _, ok := flow.Next(flow.Node("hangup"), ResultSuccess); ok {
		t.Fatal("hangup must not have a next node")
	}
}

func TestFlowNextTimeoutFallsBackToError(t *testing.T) {
	flow := &Flow{Nodes: []Node{
		{ID: "start", Transitions: []Transition{{Result: ResultError, Next: "error"}}},
		{ID: "error"},
	}}
	node, ok := flow.Next(flow.Node("start"), ResultTimeout)
	if !ok || node.ID != "error" {
		t.Fatalf("timeout fallback = %+v, ok=%v", node, ok)
	}
}

func TestActorExpandAndArgs(t *testing.T) {
	actor := &Actor{vars: map[string]string{"name": "world"}}
	if got := actor.expand("hello ${name}"); got != "hello world" {
		t.Fatalf("expand = %q", got)
	}
	if got := actor.expand("hello ${missing}"); got != "hello ${missing}" {
		t.Fatalf("missing expand = %q", got)
	}
	args := map[string]any{"min": float64(2), "max": "3", "seconds": float64(1.5)}
	if got := argInt(args, "min", 1); got != 2 {
		t.Fatalf("min = %d", got)
	}
	if got := argInt(args, "max", 1); got != 3 {
		t.Fatalf("max = %d", got)
	}
	if got := durationArg(args, "seconds", 0); got.Seconds() != 1.5 {
		t.Fatalf("seconds = %v", got)
	}
}
