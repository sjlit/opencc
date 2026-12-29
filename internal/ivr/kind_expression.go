package ivr

import (
	"context"
)

type expressionArgs struct {
	ArgsBase
	Expression string `json:"expression" v:"required"`
	parsed     *ParsedExpression
}

func registerExpression(r *Registry) {
	RegisterKind(r, Def[*expressionArgs]{
		Name: "expression",
		Outcomes: []Outcome{
			okOutcome(ResultTrue),
			okOutcome(ResultFalse),
			failOutcome(ResultError),
		},
		Execute: executeExpression,
	})
}

func (a *expressionArgs) Validate() []ArgError {
	parsed, err := ParseExpression(a.Expression)
	if err != nil {
		return []ArgError{{Field: "expression", Code: "INVALID_EXPRESSION", Message: err.Error()}}
	}
	a.parsed = parsed
	return nil
}

func (a *expressionArgs) References() []string {
	if a.parsed == nil {
		return nil
	}
	return a.parsed.References()
}

func executeExpression(_ context.Context, run *Run, args *expressionArgs) (Step, error) {
	if args.parsed == nil {
		return Step{Result: ResultError}, nil
	}
	matched, err := args.parsed.Eval(run.Scope())
	if err != nil {
		run.Warn("expression evaluation failed", "expression", args.Expression, "error", err)
		return Step{Result: ResultError}, nil
	}
	if matched {
		return Step{Result: ResultTrue}, nil
	}
	return Step{Result: ResultFalse}, nil
}
