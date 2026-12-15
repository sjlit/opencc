package ivr

import "context"

// assignmentArgs writes one flow variable.
type assignmentArgs struct {
	ArgsBase
	Variable string `json:"variable" v:"required;pattern=variable"`
	Value    Scalar `json:"value" v:"required;template"`
}

func init() {
	Register(Def[*assignmentArgs]{
		Name: "assignment",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			failOutcome(ResultError),
		},
		Execute: executeAssignment,
	})
}

func (a *assignmentArgs) Writes() []string { return []string{a.Variable} }

func executeAssignment(_ context.Context, run *Run, args *assignmentArgs) (Step, error) {
	value, err := run.Expand(string(args.Value))
	if err != nil {
		run.Warn("assignment value cannot be expanded", "variable", args.Variable, "error", err)
		return Step{Result: ResultError}, nil
	}
	if err := run.Scope().SetTyped(args.Variable, value); err != nil {
		run.Warn("assignment type check failed", "variable", args.Variable, "error", err)
		return Step{Result: ResultError}, nil
	}
	return Step{Result: ResultSuccess}, nil
}
