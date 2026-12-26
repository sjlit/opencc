package ivr

import (
	"fmt"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

// CallEvent is the transport-neutral view of a call event exposed to nodes.
type CallEvent struct {
	Name     string
	UniqueID string
	Fields   map[string]string
}

func (e CallEvent) Get(name string) string {
	if e.Fields == nil {
		return ""
	}
	return e.Fields[name]
}

func callEventFromESL(event *esl.Event) CallEvent {
	if event == nil {
		return CallEvent{}
	}
	fields := make(map[string]string)
	for _, name := range []string{
		"Bridge-A-Unique-ID", "Bridge-B-Unique-ID", "Application", "Application-Response",
		"Playback-Status", "Hangup-Cause", "variable_read_result",
	} {
		if value := event.Get(name); value != "" {
			fields[name] = value
		}
	}
	return CallEvent{Name: event.Name(), UniqueID: event.UniqueID(), Fields: fields}
}

// DigitOptions configures one digit collection operation.
type DigitOptions struct {
	Min            int
	Max            int
	Tries          int
	TimeoutMS      int
	DigitTimeoutMS int
	Terminator     string
	Sound          string
	InvalidSound   string
	StoreVariable  string
	Timeout        time.Duration
	Accept         func(string) bool
}

// DigitOutcome is the result of CollectDigits. Digits is set only when the
// collected value was accepted.
type DigitOutcome struct {
	Step   Step
	Digits string
}

// Session is the telephony capability port used by flow node kinds. The ESL
// implementation owns FreeSWITCH application names, event fields and the
// token/watchdog mechanics; node kinds only orchestrate.
type Session interface {
	Play(run *Run, sound string, timeout time.Duration) (Step, error)
	Speak(run *Run, engine, voice, text string, timeout time.Duration) (Step, error)
	CollectDigits(run *Run, opts DigitOptions) (DigitOutcome, error)
	Hangup(run *Run, cause string)
	WaitCallEvent(run *Run, match func(CallEvent) bool, timeout time.Duration) error
	Break(run *Run) error
	RecvDTMF(run *Run, digits string) error
	ClearVar(run *Run, name string) error
	SetVar(run *Run, name, value string) error
	// GetVar reads a channel variable of the flow leg; empty when it is unset.
	GetVar(run *Run, name string) (string, error)
	DialplanTransfer(run *Run, target, contextName string) error
	HasBridge(run *Run) (bool, error)
}

type eslSession struct{}

func (eslSession) Play(run *Run, sound string, timeout time.Duration) (Step, error) {
	status := ""
	return run.ExecuteApp(App{
		Name:    "playback",
		Args:    sound,
		Timeout: timeout,
		Abort:   breakApp,
		Settle: func(_ *Run, event *esl.Event) (Step, bool) {
			switch event.Name() {
			case "PLAYBACK_STOP":
				status = event.Get("Playback-Status")
			case "CHANNEL_EXECUTE_COMPLETE":
				if event.Get("Application") != "playback" {
					break
				}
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

func (eslSession) Speak(run *Run, engine, voice, text string, timeout time.Duration) (Step, error) {
	return run.ExecuteApp(App{
		Name:    "speak",
		Args:    engine + "|" + voice + "|" + text,
		Timeout: timeout,
		Abort:   breakApp,
		Settle: func(run *Run, event *esl.Event) (Step, bool) {
			if event.Name() != "CHANNEL_EXECUTE_COMPLETE" ||
				event.Get("Application") != "speak" {
				return Step{}, false
			}
			response := event.Get("Application-Response")
			if strings.Contains(strings.ToUpper(response), "ERROR") ||
				strings.Contains(response, "-ERR") {
				run.Warn("speak failed", "response", response)
				return Step{Result: ResultError}, true
			}
			return Step{Result: ResultSuccess}, true
		},
	})
}

func (eslSession) CollectDigits(run *Run, opts DigitOptions) (DigitOutcome, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 60 * time.Second
	}
	attempts := opts.Tries
	if attempts < 1 {
		attempts = 1
	}
	deadline := time.Now().Add(opts.Timeout)
	lastResult := ResultTimeout
	for attempt := 0; attempt < attempts; attempt++ {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return DigitOutcome{Step: Step{Result: ResultTimeout}}, nil
		}
		readStatus := "failure"
		collected := ""
		step, err := run.ExecuteApp(App{
			Name:    "play_and_get_digits",
			Args:    digitAppArgs(opts),
			Timeout: remaining,
			Abort:   abortDigits(opts),
			Settle: func(_ *Run, event *esl.Event) (Step, bool) {
				if event.Name() != "CHANNEL_EXECUTE_COMPLETE" ||
					event.Get("Application") != "play_and_get_digits" {
					return Step{}, false
				}
				readStatus = event.Get("variable_read_result")
				if readStatus == "success" {
					collected = event.Get("variable_" + opts.StoreVariable)
				}
				return Step{Result: ResultSuccess}, true
			},
		})
		if err != nil {
			return DigitOutcome{}, err
		}
		switch step.Result {
		case ResultError:
			return DigitOutcome{Step: step}, nil
		case ResultTimeout:
			// The node's whole watchdog expired; there is no budget left for
			// another try.
			return DigitOutcome{Step: step}, nil
		}
		if readStatus == "success" && collected != "" &&
			(opts.Accept == nil || opts.Accept(collected)) {
			return DigitOutcome{Step: Step{Result: collected}, Digits: collected}, nil
		}
		if readStatus == "success" {
			lastResult = ResultInvalid
		} else {
			lastResult = ResultTimeout
		}
		if attempt+1 >= attempts {
			break
		}
		if remaining = time.Until(deadline); remaining <= 0 {
			return DigitOutcome{Step: Step{Result: ResultTimeout}}, nil
		}
		if lastResult == ResultInvalid && opts.InvalidSound != "" {
			playStep, err := run.Session().Play(run, opts.InvalidSound, remaining)
			if err != nil {
				return DigitOutcome{}, err
			}
			if playStep.Result == ResultTimeout {
				return DigitOutcome{Step: Step{Result: ResultTimeout}}, nil
			}
			// A failed invalid prompt is not worth aborting a collection the
			// caller can still complete; continue with the next try.
		}
	}
	return DigitOutcome{Step: Step{Result: lastResult}}, nil
}

// digitAppArgs builds the FreeSWITCH call for one collection attempt. The
// engine owns retries and input validation, so FreeSWITCH gets a permissive
// pattern that also accepts the filler digits used to abort a timed-out
// collection. A strict pattern here would make a timed-out collection ignore
// the filler and keep running in the background.
func digitAppArgs(opts DigitOptions) string {
	const permissiveRegexp = `^[0-9*#]+$`
	return fmt.Sprintf("%d %d 1 %d %s %s %s %s %s %d",
		opts.Min, opts.Max, opts.TimeoutMS, opts.Terminator, opts.Sound,
		opts.InvalidSound, opts.StoreVariable, permissiveRegexp, opts.DigitTimeoutMS)
}

func (eslSession) Hangup(run *Run, cause string) {
	run.actor.hangupReliably(cause)
}

func (eslSession) WaitCallEvent(run *Run, match func(CallEvent) bool, timeout time.Duration) error {
	a := run.actor
	var deadline <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	for {
		select {
		case <-a.stop:
			return ErrCanceled
		case <-a.ctx.Done():
			return ErrCanceled
		default:
		}
		if a.popMatchingCallEvent(match) {
			return nil
		}
		select {
		case <-a.stop:
			return ErrCanceled
		case <-a.ctx.Done():
			return ErrCanceled
		case <-deadline:
			for {
				select {
				case msg := <-a.inbox:
					if msg.event == nil {
						continue
					}
					if a.hungUp(msg.event) {
						return ErrHungUp
					}
					callEvent := callEventFromESL(msg.event)
					if match != nil && match(callEvent) {
						return nil
					}
					a.stashCallEvent(msg.event)
				default:
					return ErrWatchdog
				}
			}
		case msg := <-a.inbox:
			if msg.event == nil {
				continue
			}
			if a.hungUp(msg.event) {
				return ErrHungUp
			}
			callEvent := callEventFromESL(msg.event)
			if match != nil && match(callEvent) {
				return nil
			}
			a.stashCallEvent(msg.event)
		}
	}
}

func (eslSession) Break(run *Run) error {
	return breakApp(run)
}

func (eslSession) RecvDTMF(run *Run, digits string) error {
	_, err := run.API("uuid_recv_dtmf " + run.LegID() + " " + digits)
	return err
}

func (eslSession) ClearVar(run *Run, name string) error {
	_, err := run.API("uuid_setvar " + run.LegID() + " " + name)
	return err
}

func (eslSession) SetVar(run *Run, name, value string) error {
	_, err := run.API("uuid_setvar " + run.LegID() + " " + name + " " + value)
	return err
}

func (eslSession) GetVar(run *Run, name string) (string, error) {
	value, err := run.API("uuid_getvar " + run.LegID() + " " + name)
	if err != nil {
		return "", err
	}
	value = strings.TrimSpace(value)
	if value == "_undef_" {
		return "", nil
	}
	return value, nil
}

func (eslSession) HasBridge(run *Run) (bool, error) {
	value, err := run.API("uuid_getvar " + run.LegID() + " bridge_uuid")
	if err != nil {
		return false, err
	}
	peer := strings.TrimSpace(value)
	if peer == "" || peer == "_undef_" {
		return false, nil
	}
	// FreeSWITCH can leave bridge_uuid behind after the peer leg hangs up;
	// only a live bridge peer means the caller is still bridged.
	exists, err := run.API("uuid_exists " + peer)
	if err != nil {
		return false, err
	}
	return strings.EqualFold(strings.TrimSpace(exists), "true"), nil
}

func (eslSession) DialplanTransfer(run *Run, target, contextName string) error {
	_, err := run.API("uuid_transfer " + run.LegID() + " " + target + " XML " + contextName)
	return err
}

// breakApp stops whatever application is running on the flow leg.
func breakApp(run *Run) error {
	_, err := run.API("uuid_break " + run.LegID() + " all")
	return err
}

func abortDigits(opts DigitOptions) func(*Run) error {
	filler := strings.Repeat("0", opts.Min)
	if opts.Terminator != "" {
		filler += opts.Terminator[:1]
	}
	session := eslSession{}
	return func(run *Run) error {
		if err := session.Break(run); err != nil {
			return err
		}
		return session.RecvDTMF(run, filler)
	}
}

var _ Session = eslSession{}
