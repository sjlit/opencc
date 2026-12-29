package monitorservice

import (
	"context"
	"errors"
	"testing"

	"github.com/sjlit/opencc/internal/routing"
	"github.com/sjlit/opencc/internal/telephony"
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
	lastReq  telephony.MonitorRequest
	stopID   string
	stopErr  error
	mode     telephony.MonitorMode
	whisper  telephony.WhisperTarget
	getID    string
	all      bool
	state    telephony.MonitorState
	startErr error
}

func (f *fakeControl) Start(_ context.Context, req telephony.MonitorRequest) (telephony.MonitorState, error) {
	f.started++
	f.lastReq = req
	if f.startErr != nil {
		return telephony.MonitorState{}, f.startErr
	}
	return f.state, nil
}

func (f *fakeControl) Stop(_ context.Context, _, id string) error {
	f.stopID = id
	return f.stopErr
}

func (f *fakeControl) SetMode(_ context.Context, _, _ string, mode telephony.MonitorMode, whisperTo telephony.WhisperTarget) (telephony.MonitorState, error) {
	f.mode = mode
	f.whisper = whisperTo
	return f.state, nil
}

func (f *fakeControl) Get(_ context.Context, _, id string) (telephony.MonitorState, error) {
	f.getID = id
	return f.state, nil
}

func (f *fakeControl) List(_ context.Context, _ string, all bool) []telephony.MonitorState {
	f.all = all
	return []telephony.MonitorState{f.state}
}

func TestStartChecksSupervisorDevice(t *testing.T) {
	control := &fakeControl{state: telephony.MonitorState{ID: "monitor-1"}}
	service := New(Options{
		Devices: fakeDevices{device: &routing.Device{Domain: "example.com", Number: "1003", Enabled: true}},
		Control: control,
	})
	req := telephony.MonitorRequest{Domain: "example.com", SupervisorDeviceNumber: "1003", Mode: telephony.MonitorListen}
	state, err := service.Start(context.Background(), req)
	if err != nil || state.ID != "monitor-1" || control.started != 1 || control.lastReq.SupervisorDeviceNumber != "1003" {
		t.Fatalf("state=%+v err=%v control=%+v", state, err, control)
	}
}

func TestStartSupervisorErrors(t *testing.T) {
	svc := New(Options{Devices: fakeDevices{}, Control: &fakeControl{}})
	if _, err := svc.Start(context.Background(), telephony.MonitorRequest{}); !errors.Is(err, routing.ErrDeviceNotFound) {
		t.Fatalf("not found error = %v", err)
	}
	svc = New(Options{Devices: fakeDevices{device: &routing.Device{Enabled: false}}, Control: &fakeControl{}})
	if _, err := svc.Start(context.Background(), telephony.MonitorRequest{}); !errors.Is(err, ErrSupervisorDisabled) {
		t.Fatalf("disabled error = %v", err)
	}
	svc = New(Options{Control: &fakeControl{}})
	if _, err := svc.Start(context.Background(), telephony.MonitorRequest{}); !errors.Is(err, ErrDevicesUnavailable) {
		t.Fatalf("devices unavailable error = %v", err)
	}
}

func TestStartSurfacesControlError(t *testing.T) {
	control := &fakeControl{startErr: telephony.ErrMonitorSupervisorBusy}
	svc := New(Options{Devices: fakeDevices{device: &routing.Device{Enabled: true}}, Control: control})
	if _, err := svc.Start(context.Background(), telephony.MonitorRequest{}); !errors.Is(err, telephony.ErrMonitorSupervisorBusy) {
		t.Fatalf("control error = %v", err)
	}
}

func TestDelegatesMonitorOperations(t *testing.T) {
	control := &fakeControl{state: telephony.MonitorState{ID: "monitor-1"}}
	svc := New(Options{Devices: fakeDevices{}, Control: control})
	if err := svc.Stop(context.Background(), "example.com", "monitor-1"); err != nil || control.stopID != "monitor-1" {
		t.Fatalf("stop err=%v id=%q", err, control.stopID)
	}
	if _, err := svc.SetMode(context.Background(), "example.com", "monitor-1", telephony.MonitorWhisper, telephony.WhisperTargetPeer); err != nil ||
		control.mode != telephony.MonitorWhisper || control.whisper != telephony.WhisperTargetPeer {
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
	_, err := service.Start(context.Background(), telephony.MonitorRequest{})
	var lookupErr *DeviceLookupError
	if !errors.As(err, &lookupErr) || !errors.Is(err, cause) {
		t.Fatalf("error = %v, want DeviceLookupError wrapping cause", err)
	}
}
