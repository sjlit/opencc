package ivr

import "context"

// hangupArgs ends the call.
type hangupArgs struct {
	ArgsBase
	Cause string `json:"cause" v:"pattern=cause;default=\"NORMAL_CLEARING\""`
}

func init() {
	Register(Def[*hangupArgs]{
		Name:     "hangup",
		Terminal: true,
		Execute: func(_ context.Context, run *Run, args *hangupArgs) (Step, error) {
			run.Hangup(args.Cause)
			return Step{Result: ResultHangup, End: true}, nil
		},
	})
}
