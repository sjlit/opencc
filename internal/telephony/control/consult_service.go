package control

import (
	"context"
	"fmt"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
)

// StartConsult starts a consult transfer from the device's current customer
// call. The device must be bridged to the customer leg.
func (s *Service) StartConsult(ctx context.Context, domain, number string, req ConsultRequest) (ConsultView, error) {
	if s.consult == nil {
		return ConsultView{}, ErrConsultUnavailable
	}
	target := strings.TrimSpace(req.Target)
	if target == "" || !deviceNumberPattern.MatchString(target) {
		return ConsultView{}, fmt.Errorf("%w: invalid consult target", ErrInvalidArgument)
	}
	var view ConsultView
	_, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, _ *esl.Client, _ *Call, info CallInfo, leg LegInfo) error {
		peer, ok := info.BridgePeer(leg.LegID)
		if !ok || peer.State == string(LegEnded) {
			return ErrCallNotBridged
		}
		userID := leg.UserID
		if userID == 0 {
			// A non-ACD device may not have a user binding on the leg.
			userID = bindingUserID(s.calls, binding)
		}
		started, err := s.consult.Start(ctx, ConsultStartRequest{
			CallKey:       binding.CallKey,
			Domain:        binding.Domain,
			UserID:        userID,
			DeviceNumber:  binding.DeviceNumber,
			AgentLegID:    leg.LegID,
			CustomerLegID: peer.LegID,
			Target:        target,
			TargetDomain:  req.TargetDomain,
			Timeout:       req.Timeout,
		})
		if err != nil {
			return err
		}
		view = started
		return nil
	})
	if err != nil {
		return ConsultView{}, err
	}
	return view, nil
}

func bindingUserID(calls *Manager, binding DeviceBinding) uint64 {
	if calls == nil || calls.Devices() == nil {
		return 0
	}
	if user, ok := calls.Devices().UserByDevice(binding.Domain, binding.DeviceNumber); ok {
		return user.UserID
	}
	return 0
}

// CompleteConsult completes an active consult transfer for the device's call.
func (s *Service) CompleteConsult(ctx context.Context, domain, number string) (ConsultView, error) {
	if s.consult == nil {
		return ConsultView{}, ErrConsultUnavailable
	}
	var view ConsultView
	_, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, _ *esl.Client, _ *Call, _ CallInfo, _ LegInfo) error {
		completed, err := s.consult.Complete(ctx, binding.CallKey)
		if err != nil {
			return err
		}
		view = completed
		return nil
	})
	if err != nil {
		return ConsultView{}, err
	}
	return view, nil
}

// CancelConsult cancels an active consult transfer and restores the original
// agent/customer bridge when the target had already answered.
func (s *Service) CancelConsult(ctx context.Context, domain, number string) (ConsultView, error) {
	if s.consult == nil {
		return ConsultView{}, ErrConsultUnavailable
	}
	var view ConsultView
	_, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, _ *esl.Client, _ *Call, _ CallInfo, _ LegInfo) error {
		canceled, err := s.consult.Cancel(ctx, binding.CallKey)
		if err != nil {
			return err
		}
		view = canceled
		return nil
	})
	if err != nil {
		return ConsultView{}, err
	}
	return view, nil
}

// GetConsult returns the device's active consult, or nil when it has none.
func (s *Service) GetConsult(_ context.Context, domain, number string) (*ConsultView, error) {
	if s.consult == nil {
		return nil, ErrConsultUnavailable
	}
	if s.calls == nil {
		return nil, ErrNodeUnavailable
	}
	domain, number, err := s.normalizeDevice(domain, number)
	if err != nil {
		return nil, err
	}
	binding, ok := s.calls.DeviceBinding(domain, number)
	if !ok || binding.Reserved {
		return nil, nil
	}
	view, ok := s.consult.Get(binding.CallKey)
	if !ok {
		return nil, nil
	}
	if view.Domain != "" && NormalizeDomain(view.Domain) != NormalizeDomain(binding.Domain) {
		return nil, nil
	}
	return &view, nil
}
