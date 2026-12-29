package ivr

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"sync"
)

// Outcome is one fixed result a kind can produce. A failure outcome with no
// transition of its own falls through to the node's @error transition.
type Outcome struct {
	Value   string
	Failure bool
}

func okOutcome(result string) Outcome   { return Outcome{Value: result} }
func failOutcome(result string) Outcome { return Outcome{Value: result, Failure: true} }

// Args is a kind's decoded, validated argument set.
type Args interface {
	isArgs()
}

// ArgsBase is embedded by every argument struct to satisfy Args.
type ArgsBase struct{}

func (ArgsBase) isArgs() {}

// CallDisposition reports what one node execution did to the call itself.
type CallDisposition uint8

const (
	// CallActive leaves the call alive for the next node or a handoff.
	CallActive CallDisposition = iota
	// CallHungUp means the node ended the call; no further node may run.
	CallHungUp
	// CallHandedOff means a caller/subflow handed the call off to another
	// subsystem (queue/transfer) and the overall run must end.
	CallHandedOff
)

// Step is how one node execution ended.
type Step struct {
	// Result is routed through the node's transitions.
	Result string
	// Call reports whether the flow ended the call itself.
	Call CallDisposition
}

// Kind is one node type. Implementations live in kind_*.go; the argument
// schema, the outcomes and the executor are defined together there.
type Kind interface {
	Name() string
	// Outcomes lists every fixed result the kind can produce.
	Outcomes() []Outcome
	// Terminal reports that a successful execution ends the flow, so the node
	// needs no outgoing transition.
	EndsRun() bool
	// TakesInput reports whether the caller chooses the result, such as the
	// digits they type. Only such a kind may have a value transition.
	TakesInput() bool
	// Accepts reports whether value is a result the caller can produce with
	// these arguments. It is false for every value when TakesInput is false.
	Accepts(value string, args Args) bool
	// Warnings adds findings of the kind's own that do not stop the flow
	// from compiling.
	Warnings(args Args) []Issue
	// fields describes the arguments for API clients such as the web editor.
	fields() []FieldInfo
	decode(raw json.RawMessage) (Args, []ArgError)
	execute(ctx context.Context, run *Run, args Args) (Step, error)
}

// Def is what a kind author writes; A is a pointer to the kind's argument
// struct. Register erases A so one registry can hold every kind behind Kind.
type Def[A Args] struct {
	Name     string
	Outcomes []Outcome
	EndsRun  bool
	// Accepts decides whether a caller-chosen value can be a result. Leave it
	// nil unless the kind's result is chosen by the caller.
	Accepts func(args A, value string) bool
	// Warnings adds findings that do not stop the flow from compiling.
	Warnings func(args A) []Issue
	// Execute runs the node. It returns a routable Step, or an error for an
	// outcome the flow cannot route: ErrHungUp, ErrCanceled or ErrWatchdog.
	Execute func(ctx context.Context, run *Run, args A) (Step, error)
}

// Registry holds an explicit set of node kinds. Builtins are registered
// through RegisterBuiltins instead of package init side effects.
type Registry struct {
	kinds map[string]Kind
}

func NewRegistry() *Registry {
	return &Registry{kinds: make(map[string]Kind)}
}

// RegisterKind adds a kind under def.Name to registry.
func RegisterKind[A Args](r *Registry, def Def[A]) Kind {
	kind := &kind[A]{def: def}
	if r != nil {
		r.kinds[def.Name] = kind
	}
	return kind
}

// LookupKind returns the kind registered under name.
func (r *Registry) LookupKind(name string) (Kind, bool) {
	if r == nil {
		return nil, false
	}
	kind, ok := r.kinds[name]
	return kind, ok
}

// KindNames lists every kind in registry, sorted.
func (r *Registry) KindNames() []string {
	if r == nil {
		return nil
	}
	names := make([]string, 0, len(r.kinds))
	for name := range r.kinds {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

var (
	builtinOnce sync.Once
	builtinReg  *Registry
)

// BuiltinRegistry returns the shared read-only builtin registry. Use
// NewBuiltinRegistry for an isolated instance.
func BuiltinRegistry() *Registry {
	builtinOnce.Do(func() {
		builtinReg = NewBuiltinRegistry()
	})
	return builtinReg
}

// NewBuiltinRegistry constructs an isolated registry with all builtin kinds.
func NewBuiltinRegistry() *Registry {
	r := NewRegistry()
	RegisterBuiltins(r)
	return r
}

// LookupKind is a convenience wrapper over BuiltinRegistry.
func LookupKind(name string) (Kind, bool) {
	return BuiltinRegistry().LookupKind(name)
}

// KindNames is a convenience wrapper over BuiltinRegistry.
func KindNames() []string {
	return BuiltinRegistry().KindNames()
}

type kind[A Args] struct {
	def Def[A]
}

func (k *kind[A]) Name() string        { return k.def.Name }
func (k *kind[A]) Outcomes() []Outcome { return k.def.Outcomes }
func (k *kind[A]) EndsRun() bool       { return k.def.EndsRun }
func (k *kind[A]) TakesInput() bool    { return k.def.Accepts != nil }

func (k *kind[A]) Accepts(value string, args Args) bool {
	typed, ok := args.(A)
	return ok && k.def.Accepts != nil && k.def.Accepts(typed, value)
}

func (k *kind[A]) Warnings(args Args) []Issue {
	if k.def.Warnings == nil {
		return nil
	}
	if typed, ok := args.(A); ok {
		return k.def.Warnings(typed)
	}
	return nil
}

func (k *kind[A]) fields() []FieldInfo {
	return fieldInfosOf(reflect.TypeOf(newArgs[A]()).Elem())
}

func (k *kind[A]) decode(raw json.RawMessage) (Args, []ArgError) {
	args := newArgs[A]()
	errs := decodeArgs(raw, args)
	if len(errs) > 0 {
		return nil, errs
	}
	if validator, ok := any(args).(Validator); ok {
		if errs = validator.Validate(); len(errs) > 0 {
			return nil, errs
		}
	}
	return args, nil
}

func (k *kind[A]) execute(ctx context.Context, run *Run, args Args) (Step, error) {
	typed, ok := args.(A)
	if !ok {
		return Step{}, fmt.Errorf("kind %s received arguments of type %T", k.def.Name, args)
	}
	return k.def.Execute(ctx, run, typed)
}

// newArgs builds a pointer to a zero value of the struct A points to.
func newArgs[A Args]() A {
	pointer := reflect.TypeOf((*A)(nil)).Elem()
	return reflect.New(pointer.Elem()).Interface().(A)
}

// VariableWriter is implemented by argument structs that assign a flow
// variable, so Compile can tell which references the flow can resolve.
type VariableWriter interface {
	Writes() []string
}
