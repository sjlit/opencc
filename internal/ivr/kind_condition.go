package ivr

import (
	"context"
	"regexp"
)

// conditionArgs compares a variable. Exactly one operator is set.
type conditionArgs struct {
	ArgsBase
	Variable  string   `json:"variable" v:"required;ref"`
	Equals    *Scalar  `json:"equals"`
	NotEquals *Scalar  `json:"not_equals"`
	In        []Scalar `json:"in"`
	Matches   string   `json:"matches" v:"pattern=regexp"`
	Empty     *bool    `json:"empty"`

	match *regexp.Regexp
}

func registerCondition(r *Registry) {
	RegisterKind(r, Def[*conditionArgs]{
		Name: "condition",
		Outcomes: []Outcome{
			okOutcome(ResultTrue),
			okOutcome(ResultFalse),
		},
		Execute: executeCondition,
	})
}

func (a *conditionArgs) Validate() []ArgError {
	operators := 0
	for _, set := range []bool{a.Equals != nil, a.NotEquals != nil, a.In != nil, a.Matches != "", a.Empty != nil} {
		if set {
			operators++
		}
	}
	switch operators {
	case 0:
		return []ArgError{{Code: "CONDITION_NO_OPERATOR",
			Message: "condition needs one of equals, not_equals, in, matches or empty"}}
	case 1:
		if a.In != nil && len(a.In) == 0 {
			return []ArgError{{Field: "in", Code: "CONDITION_EMPTY_IN",
				Message: "in must list at least one value"}}
		}
		if a.Matches != "" {
			a.match, _ = regexp.Compile(a.Matches)
		}
		return nil
	}
	return []ArgError{{Code: "CONDITION_MULTIPLE_OPERATORS",
		Message: "condition accepts only one of equals, not_equals, in, matches or empty"}}
}

func (a *conditionArgs) test(value string) bool {
	switch {
	case a.Equals != nil:
		return value == string(*a.Equals)
	case a.NotEquals != nil:
		return value != string(*a.NotEquals)
	case a.In != nil:
		for _, candidate := range a.In {
			if string(candidate) == value {
				return true
			}
		}
		return false
	case a.Matches != "":
		return a.match != nil && a.match.MatchString(value)
	case a.Empty != nil:
		return (value == "") == *a.Empty
	}
	return false
}

// executeCondition reads the variable. One that was never set reads as empty,
// so `empty` can ask for it.
func executeCondition(_ context.Context, run *Run, args *conditionArgs) (Step, error) {
	value, known := run.Scope().Lookup(args.Variable)
	if known && args.test(value) {
		return Step{Result: ResultTrue}, nil
	}
	return Step{Result: ResultFalse}, nil
}
