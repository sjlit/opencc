package ivr

import (
	"context"
	"regexp"
	"time"
)

// inputArgs configures play_and_get_digits.
type inputArgs struct {
	ArgsBase
	Sound          string `json:"sound" v:"required;pattern=sound;template"`
	InvalidSound   string `json:"invalid_sound" v:"pattern=sound;template;default=\"silence_stream://250\""`
	StoreVariable  string `json:"store_variable" v:"pattern=variable;default=\"result\""`
	Min            int    `json:"min" v:"min=1;max=32;default=1"`
	Max            int    `json:"max" v:"min=1;max=32;default=1"`
	Tries          int    `json:"tries" v:"min=1;max=10;default=1"`
	TimeoutMS      int    `json:"timeout_ms" v:"min=1000;max=60000;default=5000"`
	DigitTimeoutMS int    `json:"digit_timeout_ms" v:"min=1000;max=60000;default=5000"`
	Terminator     string `json:"terminator" v:"pattern=terminator;default=\"#\""`
	Regexp         string `json:"regexp" v:"pattern=regexp;default=\"\\\\d+\""`
	// TimeoutS bounds the whole node. Zero derives it from the other timeouts.
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;max=600"`

	match *regexp.Regexp
}

// promptAllowance is what one try may spend playing its prompt and the
// invalid sound. Their lengths are not known here, so a prompt longer than
// this needs an explicit timeout_seconds.
const promptAllowance = 60 * time.Second

func init() {
	Register(Def[*inputArgs]{
		Name: "input",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			failOutcome(ResultTimeout),
			failOutcome(ResultInvalid),
			failOutcome(ResultError),
		},
		Accepts: (*inputArgs).accepts,
		Execute: executeInput,
	})
}

func (a *inputArgs) Validate() []ArgError {
	if a.Min > a.Max {
		return []ArgError{{Field: "min", Code: "INVALID_DIGIT_RANGE", Message: "min must not exceed max"}}
	}
	a.match, _ = regexp.Compile(a.anchoredRegexp())
	return nil
}

// anchoredRegexp makes the value match as a whole. FreeSWITCH only searches
// for the expression inside the value, so a bare \d+ would accept "1*".
func (a *inputArgs) anchoredRegexp() string {
	return "^(?:" + a.Regexp + ")$"
}

func (a *inputArgs) Writes() []string { return []string{a.StoreVariable} }

// accepts reports whether value is a result this node can produce.
func (a *inputArgs) accepts(value string) bool {
	if a.match == nil || len(value) < a.Min || len(value) > a.Max {
		return false
	}
	return a.match.MatchString(value)
}

// watchdog returns how long the node may take. It must never cut short an
// attempt FreeSWITCH is still making: every try gets its prompt, its full
// timeout and its digit timeout, and the whole node a margin.
func (a *inputArgs) watchdog() time.Duration {
	if a.TimeoutS > 0 {
		return a.TimeoutS.Duration()
	}
	attempt := promptAllowance + time.Duration(a.TimeoutMS+a.DigitTimeoutMS)*time.Millisecond
	return time.Duration(a.Tries)*attempt + 10*time.Second
}

func executeInput(_ context.Context, run *Run, args *inputArgs) (Step, error) {
	sound, err := expandSound(run, args.Sound)
	invalidSound := args.InvalidSound
	if err == nil {
		invalidSound, err = expandSound(run, args.InvalidSound)
	}
	if err != nil {
		run.Warn("input sound is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}
	outcome, err := run.Session().CollectDigits(run, DigitOptions{
		Min:            args.Min,
		Max:            args.Max,
		Tries:          args.Tries,
		TimeoutMS:      args.TimeoutMS,
		DigitTimeoutMS: args.DigitTimeoutMS,
		Terminator:     args.Terminator,
		Sound:          sound,
		InvalidSound:   invalidSound,
		StoreVariable:  args.StoreVariable,
		Regexp:         args.anchoredRegexp(),
		Timeout:        args.watchdog(),
		Accept:         args.accepts,
	})
	if err != nil {
		return Step{}, err
	}
	if outcome.Digits != "" {
		if err := run.Scope().SetTyped(args.StoreVariable, outcome.Digits); err != nil {
			run.Warn("input variable type check failed", "variable", args.StoreVariable, "error", err)
			return Step{Result: ResultError}, nil
		}
	}
	return outcome.Step, nil
}
