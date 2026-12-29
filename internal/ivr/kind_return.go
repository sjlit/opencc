package ivr

import "context"

// returnArgs ends a subflow and returns control to its caller.
type returnArgs struct {
	ArgsBase
}

func registerReturn(r *Registry) {
	RegisterKind(r, Def[*returnArgs]{
		Name:     "return",
		Outcomes: []Outcome{okOutcome(ResultSuccess)},
		EndsRun:  true,
		Execute: func(context.Context, *Run, *returnArgs) (Step, error) {
			return Step{Result: ResultSuccess}, nil
		},
	})
}
