package ivr

import (
	"context"
	"strings"
)

// switchArgs selects a result by matching a flow variable against cases.
// Unmatched values produce @success, which acts as the default branch.
type switchArgs struct {
	ArgsBase
	Variable string   `json:"variable" v:"required;ref"`
	Cases    []Scalar `json:"cases"`
}

func registerSwitch(r *Registry) {
	RegisterKind(r, Def[*switchArgs]{
		Name: "switch",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
		},
		Accepts: (*switchArgs).accepts,
		Execute: executeSwitch,
	})
}

func (a *switchArgs) Validate() []ArgError {
	if len(a.Cases) == 0 {
		return []ArgError{{Field: "cases", Code: "SWITCH_NO_CASES",
			Message: "cases must list at least one value"}}
	}
	seen := make(map[string]bool, len(a.Cases))
	for _, value := range a.Cases {
		text := string(value)
		if text == "" || strings.TrimSpace(text) != text {
			return []ArgError{{Field: "cases", Code: "INVALID_SWITCH_CASE",
				Message: "case values must be non-empty and have no surrounding whitespace"}}
		}
		if strings.HasPrefix(text, "@") {
			return []ArgError{{Field: "cases", Code: "INVALID_SWITCH_CASE",
				Message: "case values must not start with @"}}
		}
		if seen[text] {
			return []ArgError{{Field: "cases", Code: "DUPLICATE_SWITCH_CASE",
				Message: "duplicate case value " + text}}
		}
		seen[text] = true
	}
	return nil
}

func (a *switchArgs) accepts(value string) bool {
	for _, candidate := range a.Cases {
		if string(candidate) == value {
			return true
		}
	}
	return false
}

func executeSwitch(_ context.Context, run *Run, args *switchArgs) (Step, error) {
	value, known := run.Scope().Lookup(args.Variable)
	if !known || !args.accepts(value) {
		return Step{Result: ResultSuccess}, nil
	}
	return Step{Result: value}, nil
}
