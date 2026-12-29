package app

import (
	"context"
	"time"

	"github.com/sjlit/opencc/internal/lifecycle"
)

func (a *App) closePushHub() {
	if a == nil || a.pushHub == nil {
		return
	}
	a.pushHubCloseOnce.Do(func() {
		a.pushHub.Close()
	})
}

// shutdownSteps returns the ordered teardown sequence. HTTP server shutdown is
// handled by Run before these steps run; calls close before ESL nodes so
// forceHangup can still reach FreeSWITCH, and writers flush before the CDR
// backend and control store close.
func (a *App) shutdownSteps() []lifecycle.Step {
	steps := make([]lifecycle.Step, 0, 24)
	add := func(step lifecycle.Step) {
		steps = append(steps, step)
	}
	if a.gatewayReloader != nil {
		add(lifecycle.Step{
			Name: "gateway reloader close",
			Run: func(context.Context) error {
				a.gatewayReloader.Close()
				return nil
			},
		})
	}
	add(lifecycle.Step{
		Name: "periodic loops drain",
		Run: func(context.Context) error {
			if !a.loops.Wait(5*time.Second) && a.logger != nil {
				a.logger.Warn("periodic loops did not stop within timeout", "timeout", 5*time.Second)
			}
			return nil
		},
	})
	if a.pushHub != nil {
		add(lifecycle.Step{
			Name: "push hub close",
			Run: func(context.Context) error {
				a.closePushHub()
				return nil
			},
		})
	}
	if a.monitors != nil {
		add(lifecycle.Step{
			Name: "monitors close",
			Run: func(context.Context) error {
				a.monitors.Close()
				return nil
			},
		})
	}
	if a.recording != nil {
		add(lifecycle.Step{
			Name: "recording close",
			Run: func(context.Context) error {
				a.recording.Close()
				return nil
			},
		})
	}
	if a.recordingMeta != nil {
		add(lifecycle.Step{
			Name:    "recording metadata close",
			Timeout: 15 * time.Second,
			Run: func(ctx context.Context) error {
				a.recordingMeta.Close(ctx)
				return nil
			},
		})
	}
	if a.flow != nil {
		add(lifecycle.Step{
			Name: "flow close",
			Run: func(context.Context) error {
				a.flow.Close()
				return nil
			},
		})
	}
	if a.acdMgr != nil {
		add(lifecycle.Step{
			Name: "acd close",
			Run: func(context.Context) error {
				a.acdMgr.Close()
				return nil
			},
		})
	}
	if a.consult != nil {
		add(lifecycle.Step{
			Name: "consult close",
			Run: func(context.Context) error {
				a.consult.Close()
				return nil
			},
		})
	}
	if a.connect != nil {
		add(lifecycle.Step{
			Name: "connect close",
			Run: func(context.Context) error {
				a.connect.Close()
				return nil
			},
		})
	}
	add(lifecycle.Step{
		Name: "calls drain",
		Run: func(context.Context) error {
			if !a.callsWG.Wait(10*time.Second) && a.logger != nil {
				a.logger.Warn("calls did not stop within timeout", "timeout", 10*time.Second)
			}
			return nil
		},
	})
	if a.calls != nil {
		add(lifecycle.Step{
			Name: "calls close",
			Run: func(context.Context) error {
				a.calls.Close()
				return nil
			},
		})
	}
	if a.nodes != nil {
		add(lifecycle.Step{
			Name: "esl nodes close",
			Run: func(context.Context) error {
				a.nodes.Close()
				return nil
			},
		})
	}
	if a.api != nil {
		add(lifecycle.Step{
			Name:    "http api close",
			Timeout: 5 * time.Second,
			Run: func(ctx context.Context) error {
				a.api.Close(ctx)
				return nil
			},
		})
	}
	if a.flowWriter != nil {
		add(lifecycle.Step{
			Name:    "flow writer flush",
			Timeout: 15 * time.Second,
			Warn:    "flow cdr flush failed",
			Run:     a.flowWriter.Close,
		})
	}
	if a.queueAttemptWriter != nil {
		add(lifecycle.Step{
			Name:    "queue attempt writer flush",
			Timeout: 15 * time.Second,
			Warn:    "queue attempt cdr flush failed",
			Run:     a.queueAttemptWriter.Close,
		})
	}
	if a.cdrWriter != nil {
		add(lifecycle.Step{
			Name:    "cdr writer flush",
			Timeout: 15 * time.Second,
			Warn:    "cdr flush failed",
			Run:     a.cdrWriter.Close,
		})
	}
	if a.checkpointWriter != nil {
		add(lifecycle.Step{
			Name:    "cdr checkpoint writer close",
			Timeout: 5 * time.Second,
			Warn:    "cdr checkpoint writer close failed",
			Run:     a.checkpointWriter.Close,
		})
	}
	if a.registrationStore != nil {
		add(lifecycle.Step{
			Name:    "registration state store close",
			Timeout: 10 * time.Second,
			Warn:    "registration state store close failed",
			Run: func(context.Context) error {
				return a.registrationStore.Close()
			},
		})
	}
	if a.directoryStoreCloser != nil {
		add(lifecycle.Step{
			Name:    "directory state store close",
			Timeout: 10 * time.Second,
			Warn:    "directory state store close failed",
			Run: func(context.Context) error {
				return a.directoryStoreCloser.Close()
			},
		})
	}
	if a.ownershipStoreCloser != nil {
		add(lifecycle.Step{
			Name:    "ownership state store close",
			Timeout: 10 * time.Second,
			Warn:    "ownership state store close failed",
			Run: func(context.Context) error {
				return a.ownershipStoreCloser.Close()
			},
		})
	}
	if a.cdrCloser != nil {
		add(lifecycle.Step{
			Name:    "cdr backend close",
			Timeout: 15 * time.Second,
			Warn:    "cdr backend close failed",
			Run: func(context.Context) error {
				return a.cdrCloser.Close()
			},
		})
	}
	if a.store != nil {
		add(lifecycle.Step{
			Name:    "control store close",
			Timeout: 10 * time.Second,
			Warn:    "control store close failed",
			Run: func(context.Context) error {
				return a.store.Close()
			},
		})
	}
	return steps
}

func (a *App) close() {
	if a == nil {
		return
	}
	a.closeOnce.Do(func() {
		runner := lifecycle.NewRunner(a.shutdownSteps()...)
		_ = runner.Run(context.Background(), a.logger)
	})
}
