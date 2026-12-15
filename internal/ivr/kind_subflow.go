package ivr

import (
	"context"
	"time"
)

// subflowArgs calls another flow as a reusable subroutine.
type subflowArgs struct {
	ArgsBase
	FlowID  string            `json:"flow_id" v:"required;pattern=flow_id"`
	Version int               `json:"version" v:"min=0;default=0"`
	Inputs  map[string]string `json:"inputs,omitempty"`
	Outputs map[string]string `json:"outputs,omitempty"`
}

func init() {
	Register(Def[*subflowArgs]{
		Name: "subflow",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			failOutcome(ResultError),
		},
		Execute: executeSubflow,
	})
}

func (a *subflowArgs) Validate() []ArgError {
	var errs []ArgError
	for name, template := range a.Inputs {
		if !variablePattern.MatchString(name) {
			errs = append(errs, ArgError{Field: "inputs", Code: "INVALID_INPUT_NAME",
				Message: "input variable " + name + " is not a valid variable name"})
		}
		if err := validateTemplate(template); err != nil {
			errs = append(errs, ArgError{Field: "inputs", Code: "INVALID_TEMPLATE",
				Message: "input " + name + " " + err.Error()})
		}
	}
	for caller, child := range a.Outputs {
		if !variablePattern.MatchString(caller) {
			errs = append(errs, ArgError{Field: "outputs", Code: "INVALID_OUTPUT_NAME",
				Message: "output variable " + caller + " is not a valid variable name"})
		}
		if !variablePattern.MatchString(child) {
			errs = append(errs, ArgError{Field: "outputs", Code: "INVALID_OUTPUT_NAME",
				Message: "child variable " + child + " is not a valid variable name"})
		}
	}
	return errs
}

func (a *subflowArgs) Writes() []string {
	result := make([]string, 0, len(a.Outputs))
	for caller := range a.Outputs {
		result = append(result, caller)
	}
	return result
}

func (a *subflowArgs) References() []string {
	var refs []string
	for _, template := range a.Inputs {
		refs = append(refs, TemplateRefs(template)...)
	}
	return refs
}

func executeSubflow(_ context.Context, run *Run, args *subflowArgs) (Step, error) {
	a := run.actor
	if len(a.frames) >= maxSubflowDepth {
		run.Warn("subflow depth limit reached", "subflow", args.FlowID, "depth", len(a.frames))
		return Step{Result: ResultError}, nil
	}
	version := args.Version
	if version == 0 {
		if pinned, ok := a.subflowVersions[args.FlowID]; ok {
			version = pinned
		}
	}
	child, err := a.manager.loadFlow(run.Call().Domain, args.FlowID, version)
	if err != nil {
		run.Warn("subflow load failed", "subflow", args.FlowID, "version", version, "error", err)
		return Step{Result: ResultError}, nil
	}
	if args.Version == 0 && a.subflowVersions != nil {
		a.subflowVersions[args.FlowID] = child.Version
	}

	childScope := NewScope(run.Call())
	for name, kind := range child.VariableTypes() {
		childScope.Declare(name, kind)
	}
	for name, value := range child.Defaults() {
		childScope.Set(name, value)
	}
	parentScope := a.scope
	for name, template := range args.Inputs {
		value, err := parentScope.Expand(template)
		if err != nil {
			run.Warn("subflow input expansion failed", "subflow", args.FlowID, "input", name, "error", err)
			return Step{Result: ResultError}, nil
		}
		if err := childScope.SetTyped(name, value); err != nil {
			run.Warn("subflow input type check failed", "subflow", args.FlowID, "input", name, "error", err)
			return Step{Result: ResultError}, nil
		}
	}

	parentFlow := a.flow
	// The parent flow's current node is the subflow node; the child frame
	// starts at the child's own start node.
	a.setCurrentNode(run.NodeID())
	a.frames = append(a.frames, FlowRunFrame{
		FlowID:      child.ID,
		FlowVersion: child.Version,
		ReturnNode:  run.NodeID(),
		CurrentNode: child.Start().ID,
		Variables:   childScope.FlowVars(),
		StartedAt:   time.Now(),
	})
	a.flow = child
	a.scope = childScope
	defer func() {
		a.frames = a.frames[:len(a.frames)-1]
		a.flow = parentFlow
		a.scope = parentScope
	}()
	a.checkpoint(child.Start().ID, RunRunning, "")

	step, err := a.runSubflowChild(child)
	if err != nil {
		return Step{}, err
	}
	if step.Call == CallHungUp || step.Call == CallHandedOff {
		return step, nil
	}
	if step.Result == ResultError {
		return Step{Result: ResultError}, nil
	}

	resolved := make(map[string]string, len(args.Outputs))
	for caller, childName := range args.Outputs {
		value, ok := childScope.Lookup(childName)
		if !ok || !childScope.Has(childName) {
			run.Warn("subflow output is unset", "subflow", args.FlowID, "output", childName)
			return Step{Result: ResultError}, nil
		}
		if err := parentScope.CheckTyped(caller, value); err != nil {
			run.Warn("subflow output type check failed", "subflow", args.FlowID, "output", caller, "error", err)
			return Step{Result: ResultError}, nil
		}
		resolved[caller] = value
	}
	for caller, value := range resolved {
		parentScope.Set(caller, value)
	}
	return Step{Result: ResultSuccess}, nil
}
