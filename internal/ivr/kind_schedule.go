package ivr

import (
	"context"
	"strings"
	"time"
)

// scheduleArgs branches on a named calendar's current open/closed state.
type scheduleArgs struct {
	ArgsBase
	Calendar string `json:"calendar" v:"required;pattern=calendar;template"`
}

func registerSchedule(r *Registry) {
	RegisterKind(r, Def[*scheduleArgs]{
		Name: "schedule",
		Outcomes: []Outcome{
			okOutcome(ResultOpen),
			okOutcome(ResultClosed),
			failOutcome(ResultError),
		},
		Execute: executeSchedule,
	})
}

func executeSchedule(_ context.Context, run *Run, args *scheduleArgs) (Step, error) {
	name, err := run.Expand(args.Calendar)
	if err == nil {
		err = patterns["calendar"](strings.TrimSpace(name))
	}
	if err != nil {
		run.Warn("schedule calendar name is invalid", "calendar", args.Calendar, "error", err)
		return Step{Result: ResultError}, nil
	}
	open, found, err := run.CalendarOpen(strings.TrimSpace(name), time.Now())
	if err != nil {
		run.Warn("schedule calendar evaluation failed", "calendar", name, "error", err)
		return Step{Result: ResultError}, nil
	}
	if !found {
		run.Warn("schedule calendar not found", "calendar", name)
		return Step{Result: ResultError}, nil
	}
	if open {
		return Step{Result: ResultOpen}, nil
	}
	return Step{Result: ResultClosed}, nil
}
