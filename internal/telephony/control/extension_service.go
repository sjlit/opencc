package control

import (
	"context"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/logger"
)

// Device returns the current state of one device. An unknown or idle device
// is reported as idle; control commands will return ErrNoActiveCall.
func (s *Service) Device(_ context.Context, domain, number string) (DeviceInfo, error) {
	domain, number, err := s.normalizeDevice(domain, number)
	if err != nil {
		return DeviceInfo{}, err
	}
	if s.calls == nil {
		return DeviceInfo{Number: number, Domain: domain, State: string(DeviceIdle)}, nil
	}
	return s.calls.DeviceSnapshot(domain, number), nil
}

func (s *Service) Agents(_ context.Context, domain string) ([]AgentView, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return nil, err
	}
	if s.calls == nil {
		return nil, ErrNodeUnavailable
	}
	return s.calls.Devices().Agents(domain), nil
}

func (s *Service) AgentLogin(_ context.Context, domain string, userID uint64, deviceNumber string) (AgentView, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return AgentView{}, err
	}
	if s.calls == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	return s.calls.Devices().AgentLogin(domain, userID, deviceNumber)
}

func (s *Service) AgentLogout(_ context.Context, domain string, userID uint64) (AgentView, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return AgentView{}, err
	}
	if s.calls == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	return s.calls.Devices().AgentLogout(domain, userID)
}

func (s *Service) AgentPause(_ context.Context, domain string, userID uint64, reason string) (AgentView, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return AgentView{}, err
	}
	if s.calls == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	return s.calls.Devices().AgentPause(domain, userID, reason)
}

func (s *Service) AgentResume(_ context.Context, domain string, userID uint64) (AgentView, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return AgentView{}, err
	}
	if s.calls == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	return s.calls.Devices().AgentResume(domain, userID)
}

// AgentFinishWrapUp ends the agent's current wrap-up early.
func (s *Service) AgentFinishWrapUp(_ context.Context, domain string, userID uint64) (AgentView, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return AgentView{}, err
	}
	if s.calls == nil {
		return AgentView{}, ErrNodeUnavailable
	}
	return s.calls.Devices().FinishWrapUp(domain, userID)
}

func (s *Service) normalizeDevice(domain, number string) (string, string, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return "", "", err
	}
	number = strings.TrimSpace(number)
	if !deviceNumberPattern.MatchString(number) {
		return "", "", fmt.Errorf("%w: invalid device number", ErrInvalidArgument)
	}
	return domain, number, nil
}

func (s *Service) AnswerDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		if leg.State != string(LegNew) && leg.State != string(LegRinging) {
			return fmt.Errorf("%w: device is not ringing", ErrCallNotActive)
		}
		if _, err := node.API(ctx, "uuid_answer "+leg.LegID); err != nil {
			return fmt.Errorf("answer: %w", err)
		}
		s.logger.Info("answer requested",
			"device_number", logger.MaskNumber(binding.DeviceNumber),
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"leg_id", leg.LegID,
		)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) HangupDevice(ctx context.Context, domain, number, cause string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		cause, err := normalizeHangupCause(cause)
		if err != nil {
			return err
		}
		if err := hangupAll(ctx, node, info, cause); err != nil {
			return err
		}
		s.logger.Info("device hangup requested",
			"device_number", logger.MaskNumber(binding.DeviceNumber),
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"cause", cause,
		)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

// HangupDeviceLeg hangs up only the device's own leg and leaves the rest of
// the call up. An agent rejecting an ACD offer uses it so the caller returns
// to the queue instead of being dropped with the agent.
func (s *Service) HangupDeviceLeg(ctx context.Context, domain, number, cause string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		cause, err := normalizeHangupCause(cause)
		if err != nil {
			return err
		}
		if err := node.Hangup(ctx, leg.LegID, cause); err != nil {
			return err
		}
		s.logger.Info("device leg hangup requested",
			"device_number", logger.MaskNumber(binding.DeviceNumber),
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"leg_id", leg.LegID,
			"cause", cause,
		)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

// normalizeHangupCause defaults an omitted cause and checks its shape.
func normalizeHangupCause(cause string) (string, error) {
	cause = strings.TrimSpace(cause)
	if cause == "" {
		cause = "NORMAL_CLEARING"
	}
	if !hangupCauseRegex.MatchString(cause) {
		return "", fmt.Errorf("%w: invalid hangup cause", ErrInvalidArgument)
	}
	return cause, nil
}

func (s *Service) TransferDevice(ctx context.Context, domain, number string, req TransferRequest) (DeviceResult, error) {
	if strings.TrimSpace(req.SourceLegID) != "" {
		return DeviceResult{}, fmt.Errorf("%w: source_leg_id is not allowed for device transfer", ErrInvalidArgument)
	}
	target, contextName, mode, err := validateTransferRequest(req)
	if err != nil {
		return DeviceResult{}, err
	}
	var connectID string
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		targetDomain, err := s.resolveTransferDomain(info, node, req.TargetDomain)
		if err != nil {
			return err
		}
		switch mode {
		case "device":
			anchorLegID, replaceLegID := planBridgeLegs(info, leg.LegID)
			connect, err := s.bridgeTransferLocked(ctx, binding.CallKey, info, target, targetDomain, anchorLegID, replaceLegID)
			if err != nil {
				return err
			}
			connectID = connect.ConnectID
			return nil
		case "dialplan":
			_, targetLegID := deviceBridgeLeg(info, leg)
			targetLeg, err := requireActiveLeg(info, targetLegID)
			if err != nil {
				return err
			}
			return s.dialplanTransferLocked(ctx, node, info, targetLeg, target, contextName, targetDomain)
		}
		return fmt.Errorf("%w: transfer_mode must be device or dialplan", ErrInvalidArgument)
	})
	if err != nil {
		return DeviceResult{}, err
	}
	response := resultFromBinding(binding)
	response.ConnectID = connectID
	return response, nil
}

func (s *Service) HoldDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		peer, ok := info.BridgePeer(leg.LegID)
		if !ok || peer.State == string(LegEnded) {
			return ErrCallNotBridged
		}
		return s.setHeldOnLegLocked(ctx, node, call, *peer, true)
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) UnholdDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		peer, ok := info.BridgePeer(leg.LegID)
		if !ok || peer.State == string(LegEnded) {
			return ErrCallNotBridged
		}
		return s.setHeldOnLegLocked(ctx, node, call, *peer, false)
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) MuteDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		return s.setMutedOnLegLocked(ctx, node, call, leg, true)
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) UnmuteDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		return s.setMutedOnLegLocked(ctx, node, call, leg, false)
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

// SendDTMFDevice sends DTMF from the device's own leg, so by default the far
// end of the call hears the digits, as if the agent pressed a keypad.
func (s *Service) SendDTMFDevice(ctx context.Context, domain, number string, req DTMFRequest) (DeviceResult, error) {
	digits, durationMS, target, err := validateDTMFRequest(req)
	if err != nil {
		return DeviceResult{}, err
	}
	binding, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		return s.sendDTMFLocked(ctx, node, info, leg, digits, durationMS, target)
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func resultFromBinding(binding DeviceBinding) DeviceResult {
	return DeviceResult{
		DeviceNumber: binding.DeviceNumber,
		Domain:       binding.Domain,
		CallID:       binding.CallKey.ID,
		Node:         binding.CallKey.Node,
	}
}

func hangupAll(ctx context.Context, node *esl.Client, info CallInfo, cause string) error {
	killed := 0
	var firstErr error
	for i := range info.Legs {
		leg := &info.Legs[i]
		if leg.State == string(LegEnded) {
			continue
		}
		if err := node.Hangup(ctx, leg.LegID, cause); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		killed++
	}
	if killed == 0 {
		if firstErr != nil {
			return firstErr
		}
		return ErrCallNotActive
	}
	return nil
}

func deviceNumberFromEndpoint(endpoint string) string {
	matches := userEndpointRegexp.FindStringSubmatch(strings.TrimSpace(endpoint))
	if len(matches) != 3 {
		return ""
	}
	if !deviceNumberPattern.MatchString(matches[1]) {
		return ""
	}
	return matches[1]
}

// endpointDomain returns the domain part of a user/<number>@<domain> endpoint.
func endpointDomain(endpoint string) string {
	matches := userEndpointRegexp.FindStringSubmatch(strings.TrimSpace(endpoint))
	if len(matches) != 3 || matches[2] == "" {
		return ""
	}
	domain := NormalizeDomain(matches[2])
	if host, _, err := net.SplitHostPort(domain); err == nil {
		domain = host
	}
	return domain
}

func addExportVars(vars map[string]string, names ...string) {
	seen := make(map[string]bool, len(names)+2)
	values := make([]string, 0, len(names)+2)
	if raw := vars["export_vars"]; raw != "" {
		for item := range strings.SplitSeq(raw, ",") {
			item = strings.TrimSpace(item)
			if item == "" || seen[item] {
				continue
			}
			seen[item] = true
			values = append(values, item)
		}
	}
	for _, name := range names {
		if seen[name] {
			continue
		}
		seen[name] = true
		values = append(values, name)
	}
	sort.Strings(values)
	vars["export_vars"] = strings.Join(values, ",")
}
