package ivr

import (
	"context"
	"time"
)

// sleepArgs pauses the flow.
type sleepArgs struct {
	ArgsBase
	Seconds Seconds `json:"seconds" v:"required;min=1;max=86400"`
}

func registerSleep(r *Registry) {
	RegisterKind(r, Def[*sleepArgs]{
		Name:     "sleep",
		Outcomes: []Outcome{okOutcome(ResultSuccess)},
		Warnings: func(args *sleepArgs) []Issue {
			if args.Seconds.Duration() > 300*time.Second {
				return []Issue{{Code: "SLEEP_TOO_LONG",
					Message: "sleeping longer than 300s keeps the caller waiting without interaction"}}
			}
			return nil
		},
		Execute: executeSleep,
	})
}

// executeSleep keeps reading call events so a long sleep cannot overflow the
// actor inbox; only the flow leg hanging up ends it early.
func executeSleep(_ context.Context, run *Run, args *sleepArgs) (Step, error) {
	timer := time.NewTimer(args.Seconds.Duration())
	defer timer.Stop()
	if _, err := await(run, timer.C, 0); err != nil {
		return Step{}, err
	}
	return Step{Result: ResultSuccess}, nil
}
