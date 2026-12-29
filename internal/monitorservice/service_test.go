package monitorservice

import (
	"context"
	"errors"
	"testing"

	"github.com/sjlit/opencc/internal/routing"
	tpmonitor "github.com/sjlit/opencc/internal/telephony/monitor"
)

type fakeDevices struct {
	device *routing.Device
	err    error
}

func (f fakeDevices) GetDevice(context.Context, string, string) (*routing.Device, error) {
	if f.err != nil {
		return nil, f.err
	}
	if f.device == nil {
		return nil, routing.ErrDeviceNotFound
	}
	return f.device, nil
}

type fakeControl struct {
	started  int
	lastReq  tpmonitor.MonitorRequest
	stopID   string
	stopErr  error
	mode     tpmonitor.MonitorMode
	whisper  tpmonitor.WhisperTarget
	getID    string
	all      bool
	state    tpmonitor.MonitorState
	startErr error
}

func (f *fakeControl) Start(_ context.Context, req tpmonitor.MonitorRequest) (tpmonitor.MonitorState, error) {
	f.started++
	f.lastReq = req
	if f.startErr != nil {
		return tpmonitor.MonitorState{}, f.startErr
	}
	return f.state, nil
}

func (f *fakeControl) Stop(_ context.Context, _, id string) error {
	f.stopID = id
	return f.stopErr
}

func (f *fakeControl) SetMode(_ context.Context, _, _ string, mode tpmonitor.MonitorMode, whisperTo tpmonitor.WhisperTarget) (tpmonitor.MonitorState, error) {
	f.mode = mode
	f.whisper = whisperTo
	return f.state, nil
}

func (f *fakeControl) Get(_ context.Context, _, id string) (tpmonitor.MonitorState, error) {
	f.getID = id
	return f.state, nil
}

func (f *fakeControl) List(_ context.Context, _ string, all bool) []tpmonitor.MonitorState {
	f.all = all
	return []tpmonitor.MonitorState{f.state}
}

func TestStartChecksSupervisorDevice(t *testing.T) {
	control := &fakeControl{state: tpmonitor.MonitorState{ID: "monitor-1"}}
	service := New(Options{
		Devices: fakeDevices{device: &routing.Device{Domain: "example.com", Number: "1003", Enabled: true}},
		Control: control,
	})
	req := tpmonitor.MonitorRequest{Domain: "example.com", SupervisorDeviceNumber: "1003", Mode: tpmonitor.MonitorListen}
	state, err := service.Start(context.Background(), req)
	if err != nil || state.ID != "monitor-1" || control.started != 1 || control.lastReq.SupervisorDeviceNumber != "1003" {
		t.Fatalf("state=%+v err=%v control=%+v", state, err, control)
	}
}

func TestStartSupervisorErrors(t *testing.T) {
	svc := New(Options{Devices: fakeDevices{}, Control: &fakeControl{}})
	if _, err := svc.Start(context.Background(), tpmonitor.MonitorRequest{}); !errors.Is(err, routing.ErrDeviceNotFound) {
		t.Fatalf("not found error = %v", err)
	}
	svc = New(Options{Devices: fakeDevices{device: &routing.Device{Enabled: false}}, Control: &fakeControl{}})
	if _, err := svc.Start(context.Background(), tpmonitor.MonitorRequest{}); !errors.Is(err, ErrSupervisorDisabled) {
		t.Fatalf("disabled error = %v", err)
	}
	svc = New(Options{Control: &fakeControl{}})
	if _, err := svc.Start(context.Background(), tpmonitor.MonitorRequest{}); !errors.Is(err, ErrDevicesUnavailable) {
		t.Fatalf("devices unavailable error = %v", err)
	}
}

func TestStartSurfacesControlError(t *testing.T) {
	control := &fakeControl{startErr: tpmonitor.ErrMonitorSupervisorBusy}
	svc := New(Options{Devices: fakeDevices{device: &routing.Device{Enabled: true}}, Control: control})
	if _, err := svc.Start(context.Background(), tpmonitor.MonitorRequest{}); !errors.Is(err, tpmonitor.ErrMonitorSupervisorBusy) {
		t.Fatalf("control error = %v", err)
	}
}

func TestDelegatesMonitorOperations(t *testing.T) {
	control := &fakeControl{state: tpmonitor.MonitorState{ID: "monitor-1"}}
	svc := New(Options{Devices: fakeDevices{}, Control: control})
	if err := svc.Stop(context.Background(), "example.com", "monitor-1"); err != nil || control.stopID != "monitor-1" {
		t.Fatalf("stop err=%v id=%q", err, control.stopID)
	}
	if _, err := svc.SetMode(context.Background(), "example.com", "monitor-1", tpmonitor.MonitorWhisper, tpmonitor.WhisperTargetPeer); err != nil ||
		control.mode != tpmonitor.MonitorWhisper || control.whisper != tpmonitor.WhisperTargetPeer {
		t.Fatalf("set mode err=%v mode=%q whisper=%q", err, control.mode, control.whisper)
	}
	if _, err := svc.Get(context.Background(), "example.com", "monitor-1"); err != nil || control.getID != "monitor-1" {
		t.Fatalf("get err=%v id=%q", err, control.getID)
	}
	if states := svc.List(context.Background(), "example.com", true); len(states) != 1 || !control.all {
		t.Fatalf("list states=%+v all=%v", states, control.all)
	}
}

func TestStartWrapsDeviceLookupErrors(t *testing.T) {
	cause := errors.New("database unavailable")
	service := New(Options{Devices: fakeDevices{err: cause}, Control: &fakeControl{}})
	_, err := service.Start(context.Background(), tpmonitor.MonitorRequest{})
	var lookupErr *DeviceLookupError
	if !errors.As(err, &lookupErr) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want DeviceLookupError wrapping cause", err)
	}
}
