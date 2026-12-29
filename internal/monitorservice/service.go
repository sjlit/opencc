// Package monitorservice owns supervisor monitor request validation and
// delegates runtime control to the telephony monitor manager.
package monitorservice

import (
	"context"
	"errors"

	telapi "github.com/sjlit/opencc/internal/telephony/api"

	"github.com/sjlit/opencc/internal/routing"
)

var (
	ErrDevicesUnavailable = errors.New("device store is not configured")
	ErrSupervisorDisabled = errors.New("supervisor device is disabled")
)

// DeviceLookupError marks a device-store failure while resolving the
// supervisor device. The HTTP layer maps it through the device error handler
// so timeouts are not misreported as monitor control failures and internal
// errors are not leaked.
type DeviceLookupError struct {
	Err error
}

func (e *DeviceLookupError) Error() string { return e.Err.Error() }
func (e *DeviceLookupError) Unwrap() error { return e.Err }

type Control interface {
	Start(ctx context.Context, req telapi.MonitorRequest) (telapi.MonitorState, error)
	Stop(ctx context.Context, domain, id string) error
	SetMode(ctx context.Context, domain, id string, mode telapi.MonitorMode, whisperTo telapi.WhisperTarget) (telapi.MonitorState, error)
	Get(ctx context.Context, domain, id string) (telapi.MonitorState, error)
	List(ctx context.Context, domain string, all bool) []telapi.MonitorState
}

type Devices interface {
	GetDevice(ctx context.Context, domain, number string) (*routing.Device, error)
}

type Options struct {
	Devices Devices
	Control Control
}

type Service struct {
	devices Devices
	control Control
}

func New(options Options) *Service {
	return &Service{devices: options.Devices, control: options.Control}
}

func (s *Service) Start(ctx context.Context, req telapi.MonitorRequest) (telapi.MonitorState, error) {
	if s.devices == nil {
		return telapi.MonitorState{}, ErrDevicesUnavailable
	}
	device, err := s.devices.GetDevice(ctx, req.Domain, req.SupervisorDeviceNumber)
	if err != nil {
		if errors.Is(err, routing.ErrDeviceNotFound) {
			return telapi.MonitorState{}, err
		}
		return telapi.MonitorState{}, &DeviceLookupError{Err: err}
	}
	if !device.Enabled {
		return telapi.MonitorState{}, ErrSupervisorDisabled
	}
	return s.control.Start(ctx, req)
}

func (s *Service) Stop(ctx context.Context, domain, id string) error {
	return s.control.Stop(ctx, domain, id)
}

func (s *Service) SetMode(ctx context.Context, domain, id string, mode telapi.MonitorMode, whisperTo telapi.WhisperTarget) (telapi.MonitorState, error) {
	return s.control.SetMode(ctx, domain, id, mode, whisperTo)
}

func (s *Service) Get(ctx context.Context, domain, id string) (telapi.MonitorState, error) {
	return s.control.Get(ctx, domain, id)
}

func (s *Service) List(ctx context.Context, domain string, all bool) []telapi.MonitorState {
	return s.control.List(ctx, domain, all)
}
