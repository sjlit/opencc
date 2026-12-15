package ivr

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
)

const (
	// execTokenVariable is set on the flow leg before every application so
	// the application's events can be told apart from a late one.
	execTokenVariable = "cc_flow_exec"
	execTokenHeader   = "variable_" + execTokenVariable
)

// completionGrace bounds the wait for the completion event of an application
// that was aborted.
var completionGrace = 2 * time.Second

var (
	errCompletionPending = errors.New("completion event not seen")
	errNotCompletion     = errors.New("event is not the completion")
)

// App is one FreeSWITCH application executed on the flow leg.
type App struct {
	Name string
	Args string
	// Timeout is the watchdog. When it fires the application is aborted in
	// FreeSWITCH before the node returns @timeout.
	Timeout time.Duration
	// Abort ends the application in FreeSWITCH. It must make FreeSWITCH emit
	// the completion event, otherwise that event surfaces during a later node.
	Abort func(run *Run) error
	// Settle reports whether event completes this execution.
	Settle func(run *Run, event *esl.Event) (Step, bool)
}

// staleApp is an application whose completion event was not seen before its
// node gave up on it.
type staleApp struct {
	token string
	name  string
	// acknowledged says whether FreeSWITCH accepted the command. Only then
	// can a completion still be on its way.
	acknowledged bool
	// abort is repeated before the next application starts, since whatever
	// ended the application once may have to be sent again.
	abort func(*Run) error
}

// ExecuteApp runs app on the flow leg and returns its outcome. The actor owns
// the wait: only events of this execution reach Settle, a hangup or a stop
// ends it, and the watchdog aborts the application first.
func (r *Run) ExecuteApp(app App) (Step, error) {
	a := r.actor
	if app.Timeout <= 0 {
		return Step{}, fmt.Errorf("ivr: app %s needs a watchdog", app.Name)
	}
	if err := a.settleStale(r); err != nil {
		return Step{}, err
	}
	if a.client == nil {
		r.Warn("esl client is not configured", "app", app.Name)
		return Step{Result: ResultError}, nil
	}
	token, err := a.setToken()
	if err != nil {
		r.Warn("set flow token failed", "app", app.Name, "error", err)
		return Step{Result: ResultError}, nil
	}
	if err := a.client.Execute(a.ctx, a.legID, app.Name, app.Args); err != nil {
		r.Warn("flow app command failed", "app", app.Name, "error", err)
		// The application may have started before the reply was lost. Nothing
		// can tell, so only the generic break is safe to send.
		_ = a.abort(r, token, app, false)
		return Step{Result: ResultError}, nil
	}
	timer := time.NewTimer(app.Timeout)
	defer timer.Stop()
	for {
		select {
		case <-a.stop:
			return Step{}, ErrCanceled
		case <-a.ctx.Done():
			return Step{}, ErrCanceled
		case <-timer.C:
			// The application may have completed just as the watchdog fired;
			// a completion already queued is the real outcome.
			if step, settled, err := a.drainQueued(r, app, token); settled || err != nil {
				return step, err
			}
			if err := a.abort(r, token, app, true); err != nil {
				return Step{}, err
			}
			r.Warn("flow app timed out", "app", app.Name, "timeout", app.Timeout)
			return Step{Result: ResultTimeout}, nil
		case msg := <-a.inbox:
			if step, settled, err := a.handleAppEvent(r, app, token, msg.event); settled || err != nil {
				return step, err
			}
		}
	}
}

// handleAppEvent applies one inbox event to the running application.
func (a *Actor) handleAppEvent(r *Run, app App, token string, event *esl.Event) (Step, bool, error) {
	if event == nil {
		return Step{}, false, nil
	}
	if a.hungUp(event) {
		return Step{}, false, ErrHungUp
	}
	a.stashCallEvent(event)
	if event.Get(execTokenHeader) != token {
		return Step{}, false, nil
	}
	step, settled := app.Settle(r, event)
	return step, settled, nil
}

// drainQueued handles the events already waiting exactly as the main wait
// does, without blocking.
func (a *Actor) drainQueued(r *Run, app App, token string) (Step, bool, error) {
	for {
		select {
		case msg := <-a.inbox:
			if step, settled, err := a.handleAppEvent(r, app, token, msg.event); settled || err != nil {
				return step, settled, err
			}
		default:
			return Step{}, false, nil
		}
	}
}

// abort ends the application and consumes its completion event while it still
// carries token. Otherwise the event surfaces later with whatever token is
// current and is taken for the next node's own. running says whether
// FreeSWITCH acknowledged the application; app.Abort may only be sent then.
func (a *Actor) abort(r *Run, token string, app App, running bool) error {
	if err := a.awaitCompletion(token, app.Name, 0); err != errCompletionPending {
		return err
	}
	var err error
	if running && app.Abort != nil {
		err = app.Abort(r)
	} else {
		err = breakApp(r)
	}
	if err != nil {
		r.Warn("flow app abort failed", "app", app.Name, "error", err)
	}
	if !running {
		// FreeSWITCH never acknowledged the application, so a completion is
		// not expected. Nothing is waited for; the generic break above has
		// been sent, and the next token keeps any late event from counting.
		a.stale = staleApp{token: token, name: app.Name}
		return nil
	}
	err = a.awaitCompletion(token, app.Name, completionGrace)
	if errors.Is(err, errCompletionPending) {
		// The next application waits for it again, before its own token
		// replaces this one.
		a.stale = staleApp{token: token, name: app.Name, acknowledged: true, abort: app.Abort}
		return nil
	}
	return err
}

// settleStale waits for an application an earlier node gave up on. It runs
// before a new token is set, so the completion can still be recognised.
func (a *Actor) settleStale(r *Run) error {
	if !a.stale.acknowledged {
		a.stale = staleApp{}
		return nil
	}
	stale := a.stale
	a.stale = staleApp{}
	// What ended the application once may have to be sent again: the
	// completion may have been lost, and the application may still run.
	if err := breakApp(r); err != nil {
		r.Warn("flow app abort failed", "app", stale.name, "error", err)
	}
	if stale.abort != nil {
		if err := stale.abort(r); err != nil {
			r.Warn("flow app abort failed", "app", stale.name, "error", err)
		}
	}
	err := a.awaitCompletion(stale.token, stale.name, completionGrace)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, errCompletionPending):
		r.Warn("flow app completion never arrived", "app", stale.name)
		return nil
	}
	return err
}

// awaitCompletion consumes the completion event of token's application. It
// returns errCompletionPending when none arrives within wait.
func (a *Actor) awaitCompletion(token, app string, wait time.Duration) error {
	settlement := func(event *esl.Event) error {
		switch {
		case event == nil:
			return errNotCompletion
		case a.hungUp(event):
			return ErrHungUp
		case event.Name() == "CHANNEL_EXECUTE_COMPLETE" &&
			event.Get("Application") == app && event.Get(execTokenHeader) == token:
			return nil
		}
		return errNotCompletion
	}
	if wait <= 0 {
		for {
			select {
			case msg := <-a.inbox:
				if err := settlement(msg.event); err != errNotCompletion {
					return err
				}
				a.stashCallEvent(msg.event)
			default:
				return errCompletionPending
			}
		}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-a.stop:
			return ErrCanceled
		case <-a.ctx.Done():
			return ErrCanceled
		case <-timer.C:
			return errCompletionPending
		case msg := <-a.inbox:
			if err := settlement(msg.event); err != errNotCompletion {
				return err
			}
			a.stashCallEvent(msg.event)
		}
	}
}

// setToken marks the flow leg for the application that is about to run.
func (a *Actor) setToken() (string, error) {
	if a.client == nil {
		return "", errors.New("esl client is not configured")
	}
	token := uuid.NewString()
	if _, err := a.client.API(a.ctx, "uuid_setvar "+a.legID+" "+execTokenVariable+" "+token); err != nil {
		return "", err
	}
	return token, nil
}

// hungUp reports the end of the flow leg itself.
func (a *Actor) hungUp(event *esl.Event) bool {
	switch event.Name() {
	case "CHANNEL_HANGUP_COMPLETE", "CHANNEL_DESTROY":
		return event.UniqueID() == a.legID
	}
	return false
}
