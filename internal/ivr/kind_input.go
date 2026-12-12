package ivr

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/esl"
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
	positional := fmt.Sprintf("%d %d %d %d %s %s %s %s %s %d",
		args.Min, args.Max, args.Tries, args.TimeoutMS, args.Terminator, sound,
		invalidSound, args.StoreVariable, args.anchoredRegexp(), args.DigitTimeoutMS)
	return run.ExecuteApp(App{
		Name:    "play_and_get_digits",
		Args:    positional,
		Timeout: args.watchdog(),
		Abort:   abortInput(args),
		Settle: func(run *Run, event *esl.Event) (Step, bool) {
			if event.Name() != "CHANNEL_EXECUTE_COMPLETE" ||
				event.Get("Application") != "play_and_get_digits" {
				return Step{}, false
			}
			// read_result only says whether digits were collected: a value
			// that fails the regexp still reports success and leaves the
			// variable unset.
			if event.Get("variable_read_result") != "success" {
				return Step{Result: ResultTimeout}, true
			}
			digits := event.Get("variable_" + args.StoreVariable)
			// FreeSWITCH has its own regexp engine; a value it accepted but
			// this node rejects must not become a result the flow cannot
			// route, nor be written to the scope.
			if digits == "" || !args.accepts(digits) {
				return Step{Result: ResultInvalid}, true
			}
			run.Scope().Set(args.StoreVariable, digits)
			return Step{Result: digits}, true
		},
	})
}

// abortInput ends digit collection. uuid_break stops the prompt but does not
// end the wait for digits, and with a terminator configured neither does
// reaching min: FreeSWITCH then waits for the terminator, for max digits, or
// for the timeout. min filler digits followed by the terminator end it at once.
func abortInput(args *inputArgs) func(*Run) error {
	filler := strings.Repeat("0", args.Min)
	if args.Terminator != "" {
		filler += args.Terminator[:1]
	}
	return func(run *Run) error {
		if err := breakApp(run); err != nil {
			return err
		}
		_, err := run.API("uuid_recv_dtmf " + run.LegID() + " " + filler)
		return err
	}
}
