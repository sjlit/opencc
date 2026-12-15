package ivr

import "strings"

// Flow is a compiled definition: every node is decoded into its kind's
// arguments and indexed by id. It is immutable and shared by every call that
// runs it.
type Flow struct {
	ID      string
	Domain  string
	Version int

	def      *FlowDef
	start    *Node
	fallback *Node
	nodes    []*Node
	byID     map[string]*Node
	defaults map[string]string
	varTypes map[string]string
	exports  []ExportDef
}

// Node is a compiled definition node: the authored fields plus the kind and
// its decoded arguments.
type Node struct {
	NodeDef
	Kind Kind
	Args Args

	failures map[string]bool
	input    bool
}

func (f *Flow) Def() *FlowDef        { return f.def }
func (f *Flow) Start() *Node         { return f.start }
func (f *Flow) Fallback() *Node      { return f.fallback }
func (f *Flow) Node(id string) *Node { return f.byID[id] }
func (f *Flow) Nodes() []*Node       { return f.nodes }

// Defaults returns a copy of the flow's declared variable defaults.
func (f *Flow) Defaults() map[string]string {
	result := make(map[string]string, len(f.defaults))
	for name, value := range f.defaults {
		result[name] = value
	}
	return result
}

// Exports returns the declared variable exports.
func (f *Flow) Exports() []ExportDef { return append([]ExportDef(nil), f.exports...) }

// VariableTypes returns a copy of the declared variable types.
func (f *Flow) VariableTypes() map[string]string {
	result := make(map[string]string, len(f.varTypes))
	for name, kind := range f.varTypes {
		result[name] = kind
	}
	return result
}

// Next routes result through node's transitions:
//   - a failure result with no transition of its own takes the node's
//     @error transition;
//   - caller input that no key transition claims takes @success.
//
// Compile guarantees that a transition's target exists and that results are
// unique, so the first match is the only one.
func (f *Flow) Next(node *Node, result string) (*Node, bool) {
	if node == nil {
		return nil, false
	}
	if next, ok := f.edge(node, result); ok {
		return next, true
	}
	if node.failures[result] {
		if next, ok := f.edge(node, ResultError); ok {
			return next, true
		}
	}
	if node.input && !strings.HasPrefix(result, "@") {
		if next, ok := f.edge(node, ResultSuccess); ok {
			return next, true
		}
	}
	return nil, false
}

func (f *Flow) edge(node *Node, result string) (*Node, bool) {
	for _, transition := range node.Transitions {
		if transition.Result == result {
			if next := f.byID[transition.Next]; next != nil {
				return next, true
			}
		}
	}
	return nil, false
}
