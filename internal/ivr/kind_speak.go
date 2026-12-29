package ivr

import (
	"context"
	"regexp"
)

// speakArgs configures TTS playback through FreeSWITCH's speak application.
type speakArgs struct {
	ArgsBase
	Engine   string  `json:"engine" v:"pattern=tts_engine;default=\"tts_commandline\""`
	Voice    string  `json:"voice" v:"pattern=tts_voice;default=\"zh\""`
	Text     string  `json:"text" v:"required;pattern=speech;template"`
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;max=300;default=60"`
}

func registerSpeak(r *Registry) {
	RegisterKind(r, Def[*speakArgs]{
		Name: "speak",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			failOutcome(ResultTimeout),
			failOutcome(ResultError),
		},
		Execute: executeSpeak,
	})
}

var (
	ttsEnginePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	ttsVoicePattern  = regexp.MustCompile(`^[A-Za-z0-9_.:+\-]{1,64}$`)
	speechPattern    = regexp.MustCompile(`^[^\x00-\x1f|]*$`)
)

func validateSpeech(value string) error {
	if value == "" || !speechPattern.MatchString(value) {
		return errInvalidSpeech
	}
	count := 0
	for _, r := range value {
		count++
		if r > 0xffff {
			return errInvalidSpeech
		}
	}
	if count > 1024 {
		return errInvalidSpeech
	}
	return nil
}

var errInvalidSpeech = &speechError{}

type speechError struct{}

func (*speechError) Error() string {
	return "text must be 1-1024 characters without control characters or '|'"
}

func executeSpeak(_ context.Context, run *Run, args *speakArgs) (Step, error) {
	text, err := run.Expand(args.Text)
	if err == nil {
		err = validateSpeech(text)
	}
	if err != nil {
		run.Warn("speak text is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}
	return run.Session().Speak(run, args.Engine, args.Voice, text, args.TimeoutS.Duration())
}
