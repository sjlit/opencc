package ivr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/logger"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
)

// transferArgs hands the caller to an extension or to the dialplan.
type transferArgs struct {
	ArgsBase
	Target string `json:"target" v:"required;pattern=target;template"`
	// Mode is device for an extension opencc originates itself, or dialplan
	// for a destination FreeSWITCH's dialplan takes over.
	Mode         string `json:"transfer_mode" v:"required;enum=device,dialplan"`
	TargetDomain string `json:"target_domain" v:"pattern=domain;template"`
	// Context is the dialplan context of a dialplan transfer.
	Context  string  `json:"context" v:"pattern=context;template;default=\"default\""`
	TimeoutS Seconds `json:"timeout_seconds" v:"min=1;default=30"`
}

func registerTransfer(r *Registry) {
	RegisterKind(r, Def[*transferArgs]{
		Name: "transfer",
		Outcomes: []Outcome{
			okOutcome(ResultSuccess),
			failOutcome(ResultNoAnswer),
			failOutcome(ResultBusy),
			failOutcome(ResultError),
		},
		EndsRun: true,
		Execute: executeTransfer,
	})
}

func (a *transferArgs) Validate() []ArgError {
	if a.Mode == "device" && !strings.Contains(a.Target, "${") && !devicePattern.MatchString(a.Target) {
		return []ArgError{{Field: "target", Code: "INVALID_TARGET",
			Message: "target must be a valid device number when transfer_mode is device"}}
	}
	// The connect manager enforces the same bound; asking for more would fail
	// at runtime instead of at publish time.
	if a.TimeoutS.Duration() > tpcontrol.MaxConnectTimeout {
		return []ArgError{{Field: "timeout_seconds", Code: "INVALID_TIMEOUT_SECONDS",
			Message: fmt.Sprintf("timeout_seconds must not exceed %s", tpcontrol.MaxConnectTimeout)}}
	}
	return nil
}

// connectWaitMargin follows the connect manager's own timeout, which the
// watchdog only backs up.
var connectWaitMargin = 5 * time.Second

func executeTransfer(_ context.Context, run *Run, args *transferArgs) (Step, error) {
	target, err := run.Expand(args.Target)
	if err == nil {
		err = patterns["target"](target)
	}
	if err != nil {
		run.Warn("transfer target is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}
	switch args.Mode {
	case "device":
		return transferDevice(run, args, target)
	case "dialplan":
		return transferDialplan(run, args, target)
	}
	run.Warn("transfer mode is invalid", "mode", args.Mode)
	return Step{Result: ResultError}, nil
}

// transferDevice originates the target and waits for the answer, so a target
// that does not answer comes back as a result the flow can route instead of
// leaving the caller parked.
func transferDevice(run *Run, args *transferArgs, target string) (Step, error) {
	connect := run.Connect()
	if connect == nil {
		run.Warn("transfer node has no connect service")
		return Step{Result: ResultError}, nil
	}
	if err := patterns["device"](target); err != nil {
		run.Warn("transfer target is not a device number", "target", logger.MaskNumber(target), "error", err)
		return Step{Result: ResultError}, nil
	}
	domain, err := run.Expand(args.TargetDomain)
	if err == nil && domain == "" {
		domain = run.Call().Domain
	}
	if err == nil {
		err = patterns["domain"](domain)
	}
	if err != nil {
		run.Warn("transfer target domain is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}

	exported, err := run.ExportedVars()
	if err != nil {
		run.Warn("transfer export failed", "target", logger.MaskNumber(target), "error", err)
		return Step{Result: ResultError}, nil
	}
	postBridge := run.ContinuesAfterBridge()
	if postBridge {
		if err := armParkAfterBridge(run); err != nil {
			run.Warn("transfer park after bridge setup failed", "target", logger.MaskNumber(target), "error", err)
			return Step{Result: ResultError}, nil
		}
	}
	clearPark := postBridge
	defer func() {
		if clearPark {
			disarmParkAfterBridge(run)
		}
	}()
	done := make(chan error, 1)
	_, err = connect.Connect(run.Context(), tpcontrol.ConnectRequest{
		CallKey:            run.Key(),
		SourceLegID:        run.LegID(),
		TargetDomain:       domain,
		TargetDeviceNumber: target,
		Timeout:            args.TimeoutS.Duration(),
		LegRole:            "callee",
		Vars:               exported,
		OnComplete: func(_ tpcontrol.ConnectResult, err error) {
			select {
			case done <- err:
			default:
			}
		},
	})
	if err != nil {
		run.Warn("transfer connect failed", "target", logger.MaskNumber(target), "target_domain", domain, "error", err)
		return Step{Result: ResultError}, nil
	}
	completion, err := await(run, done, args.TimeoutS.Duration()+connectWaitMargin)
	if err != nil {
		connect.CancelCall(run.Key())
		if errors.Is(err, ErrHungUp) {
			clearPark = false
		}
		if errors.Is(err, ErrWatchdog) {
			run.Warn("transfer node timed out", "target", logger.MaskNumber(target))
			return Step{Result: ResultNoAnswer}, nil
		}
		return Step{}, err
	}
	switch {
	case completion == nil:
		// Keep the marker armed: wait_bridge_end will clear it after the
		// bridge ends.
		clearPark = false
		run.Info("flow connect", "target", logger.MaskNumber(target), "target_domain", domain)
		return Step{Result: ResultSuccess}, nil
	case errors.Is(completion, tpcontrol.ErrConnectTargetBusy):
		run.Info("transfer target busy", "target", logger.MaskNumber(target))
		return Step{Result: ResultBusy}, nil
	case errors.Is(completion, tpcontrol.ErrConnectTimeout),
		errors.Is(completion, tpcontrol.ErrConnectTargetNoAnswer):
		run.Info("transfer target did not answer", "target", logger.MaskNumber(target))
		return Step{Result: ResultNoAnswer}, nil
	}
	run.Warn("transfer connect failed", "target", logger.MaskNumber(target), "error", completion)
	return Step{Result: ResultError}, nil
}

// transferDialplan hands the call to FreeSWITCH's dialplan and gives up the
// flow for good.
func transferDialplan(run *Run, args *transferArgs, target string) (Step, error) {
	contextName, err := run.Expand(args.Context)
	if err == nil {
		err = patterns["context"](contextName)
	}
	if err != nil {
		run.Warn("transfer context is invalid", "error", err)
		return Step{Result: ResultError}, nil
	}
	exported, err := run.ExportedVars()
	if err != nil {
		run.Warn("transfer export failed", "target", logger.MaskNumber(target), "error", err)
		return Step{Result: ResultError}, nil
	}
	for name, value := range exported {
		if err := run.Session().SetVar(run, name, value); err != nil {
			run.Warn("transfer export setvar failed", "target", logger.MaskNumber(target), "variable", name, "error", err)
			return Step{Result: ResultError}, nil
		}
	}
	// The dialplan owns the call from here. Drop the flow marker so a park in
	// the dialplan is not taken for a flow entry; the manager records the
	// handoff as well. A value is unset by leaving it out: "_undef_" would be
	// stored literally.
	if err := run.Session().ClearVar(run, "cc_flow_id"); err != nil {
		run.Warn("clear flow marker failed", "error", err)
	}
	if err := run.Session().DialplanTransfer(run, target, contextName); err != nil {
		run.Warn("transfer node failed", "target", logger.MaskNumber(target), "context", contextName, "error", err)
		return Step{Result: ResultError}, nil
	}
	run.Info("flow transfer", "target", logger.MaskNumber(target), "context", contextName)
	return Step{Result: ResultSuccess}, nil
}
