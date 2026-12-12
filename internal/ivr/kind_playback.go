package ivr

import (
	"context"

	"github.com/sjlit/opencc/internal/esl"
)

// playbackArgs configures playback.
type playbackArgs struct {
	ArgsBase
	Sound    string  `json:"sound" v:"required;pattern=sound;template"`
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;max=300;default=60"`
}

func init() {
	Register(Def[*playbackArgs]{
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
	status := ""
	return run.ExecuteApp(App{
		Name:    "playback",
		Args:    sound,
		Timeout: args.TimeoutS.Duration(),
		Abort:   breakApp,
		Settle: func(_ *Run, event *esl.Event) (Step, bool) {
			switch event.Name() {
			case "PLAYBACK_STOP":
				status = event.Get("Playback-Status")
			case "CHANNEL_EXECUTE_COMPLETE":
				if event.Get("Application") != "playback" {
					break
				}
				// Application-Response is not reliable either way, so the
				// status decides when PLAYBACK_STOP was seen.
				played := status == "done" || status == "break" ||
					(status == "" && event.Get("Application-Response") == "FILE PLAYED")
				if played {
					return Step{Result: ResultSuccess}, true
				}
				run.Warn("playback failed", "status", status,
					"response", event.Get("Application-Response"))
				return Step{Result: ResultError}, true
			}
			return Step{}, false
		},
	})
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

// breakApp stops whatever application is running on the flow leg.
func breakApp(run *Run) error {
	_, err := run.API("uuid_break " + run.LegID() + " all")
	return err
}
