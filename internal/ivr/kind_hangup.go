package ivr

import "context"

// hangupArgs ends the call.
type hangupArgs struct {
	ArgsBase
	Cause string `json:"cause" v:"pattern=cause;default=\"NORMAL_CLEARING\""`
}

func registerHangup(r *Registry) {
	RegisterKind(r, Def[*hangupArgs]{
		Name:    "hangup",
		EndsRun: true,
		Execute: func(_ context.Context, run *Run, args *hangupArgs) (Step, error) {
			run.Session().Hangup(run, args.Cause)
			return Step{Result: ResultHangup, Call: CallHungUp}, nil
		},
	})
}
