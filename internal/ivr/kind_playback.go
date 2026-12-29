package ivr

import (
	"context"
)

// playbackArgs configures playback.
type playbackArgs struct {
	ArgsBase
	Sound    string  `json:"sound" v:"required;pattern=sound;template"`
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;max=300;default=60"`
}

func registerPlayback(r *Registry) {
	RegisterKind(r, Def[*playbackArgs]{
		Name: "playback",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			failOutcome(ResultTimeout),
			failOutcome(ResultError),
		},
		Execute: executePlayback,
	})
}

func executePlayback(_ context.Context, run *Run, args *playbackArgs) (Step, error) {
	sound, err := expandSound(run, args.Sound)
	if err != nil {
		run.Warn("playback sound is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}
	return run.Session().Play(run, sound, args.TimeoutS.Duration())
}

// expandSound resolves a sound template and checks the resolved value, since
// a variable may have put anything into it.
func expandSound(run *Run, template string) (string, error) {
	sound, err := run.Expand(template)
	if err != nil {
		return "", err
	}
	return sound, validateSound(sound)
}
