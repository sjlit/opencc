package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/cdr/pipeline"
	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/gatewayreload"
	"github.com/sjlit/opencc/internal/httpapi"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/push"
	recordingmeta "github.com/sjlit/opencc/internal/recording/meta"
	"github.com/sjlit/opencc/internal/store"
	tpcontrol "github.com/sjlit/opencc/internal/telephony/control"
	tpmonitor "github.com/sjlit/opencc/internal/telephony/monitor"
	tprecording "github.com/sjlit/opencc/internal/telephony/recording"
	tpruntime "github.com/sjlit/opencc/internal/telephony/runtime"
)

func stepIndex(t *testing.T, names []string, name string) int {
	t.Helper()
	for i, candidate := range names {
		if candidate == name {
			return i
		}
	}
	t.Fatalf("missing shutdown step %q in %v", name, names)
	return -1
}

func TestShutdownStepOrderInvariants(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	a := &App{
		cfg:                  config.Default(),
		logger:               logger,
		store:                new(store.Store),
		nodes:                new(esl.NodeManager),
		calls:                new(tpruntime.Manager),
		flow:                 new(ivr.Manager),
		connect:              new(tpcontrol.ConnectManager),
		consult:              new(tpcontrol.ConsultManager),
		monitors:             new(tpmonitor.MonitorManager),
		recording:            new(tprecording.Manager),
		recordingMeta:        new(recordingmeta.Writer),
		gatewayReloader:      new(gatewayreload.GatewayReloader),
		api:                  new(httpapi.Server),
		pushHub:              new(push.Hub),
		cdrWriter:            new(pipeline.Writer),
		queueAttemptWriter:   new(pipeline.QueueAttemptWriter),
		flowWriter:           new(pipeline.FlowWriter),
		checkpointWriter:     new(pipeline.CheckpointWriter),
		registrationStore:    &countingCloser{},
		directoryStoreCloser: &countingCloser{},
		ownershipStoreCloser: &countingCloser{},
		cdrCloser:            &countingCloser{},
	}
	steps := a.shutdownSteps()
	names := make([]string, 0, len(steps))
	for _, step := range steps {
		names = append(names, step.Name)
	}
	less := func(before, after string) {
		t.Helper()
		if stepIndex(t, names, before) >= stepIndex(t, names, after) {
			t.Fatalf("expected %q before %q in %v", before, after, names)
		}
	}
	less("gateway reloader close", "periodic loops drain")
	less("periodic loops drain", "push hub close")
	less("consult close", "connect close")
	less("calls drain", "calls close")
	less("calls close", "esl nodes close")
	less("http api close", "flow writer flush")
	less("flow writer flush", "cdr backend close")
	less("queue attempt writer flush", "cdr backend close")
	less("cdr writer flush", "cdr backend close")
	less("cdr checkpoint writer close", "cdr backend close")
	less("registration state store close", "cdr backend close")
	less("directory state store close", "cdr backend close")
	less("ownership state store close", "cdr backend close")
	less("cdr backend close", "control store close")
}

func TestAppCloseContinuesAfterError(t *testing.T) {
	var order []string
	failing := closerFunc(func() error {
		order = append(order, "registration")
		return errors.New("close failed")
	})
	directory := closerFunc(func() error {
		order = append(order, "directory")
		return nil
	})
	a := &App{
		cfg:                  config.Default(),
		logger:               slog.New(slog.NewTextHandler(io.Discard, nil)),
		registrationStore:    failing,
		directoryStoreCloser: directory,
	}
	a.close()
	if len(order) != 2 || order[0] != "registration" || order[1] != "directory" {
		t.Fatalf("close order=%v", order)
	}
	a.close()
	if len(order) != 2 {
		t.Fatalf("second close executed again: %v", order)
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func TestRunListenFailureClosesResources(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg := config.Default()
	cfg.HTTP.Addr = ln.Addr().String()
	cfg.HTTP.ShutdownTimeout = config.Duration{Duration: time.Second}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registration := &countingCloser{}
	api := httpapi.New(httpapi.Deps{Config: cfg, Logger: logger})
	a := &App{
		cfg:               cfg,
		logger:            logger,
		api:               api,
		registrationStore: registration,
	}
	err = a.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "listen") {
		t.Fatalf("err=%v", err)
	}
	if got := registration.calls.Load(); got != 1 {
		t.Fatalf("registration closer calls=%d, want 1", got)
	}
	a.close()
	if got := registration.calls.Load(); got != 1 {
		t.Fatalf("registration closer after duplicate close=%d, want 1", got)
	}
}
