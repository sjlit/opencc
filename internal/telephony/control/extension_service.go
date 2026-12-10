package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
)

// Device returns the current state of one device. An unknown or idle device
// is reported as idle; control commands will return ErrNoActiveCall.
func (s *Service) Device(_ context.Context, domain, number string) (DeviceInfo, error) {
	domain, number, err := s.normalizeDevice(domain, number)
	if err != nil {
		return DeviceInfo{}, err
	}
	info := DeviceInfo{Number: number, Domain: domain, State: string(DeviceIdle)}
	if s.calls == nil {
		return info, nil
	}
	binding, ok := s.calls.DeviceBinding(domain, number)
	if ok {
		if binding.Reserved {
			info = deviceInfoFromBinding(binding, CallInfo{})
		} else if call, found := s.calls.Get(binding.CallKey); found {
			info = deviceInfoFromBinding(binding, call.Snapshot())
		} else {
			s.calls.ReleaseDeviceCall(binding.CallKey)
		}
	}
	if registration, found := s.calls.Devices().Registration(domain, number); found {
		info.Registration = registration
	}
	if user, found := s.calls.Devices().UserByDevice(domain, number); found {
		info.CurrentUser = &user
	}
	return info, nil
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

// deviceCommand maps a call that disappeared between resolve and the command
// lock to the device-facing idle error.
func (s *Service) deviceCommand(ctx context.Context, call *Call, fn func(context.Context, CallInfo) error) error {
	err := call.Command(ctx, fn)
	if errors.Is(err, ErrCallNotFound) {
		return ErrNoActiveCall
	}
	return err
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

func (s *Service) normalizeAgent(domain string, userID uint64) (string, uint64, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return "", 0, err
	}
	if userID == 0 {
		return "", 0, fmt.Errorf("%w: invalid user id", ErrInvalidArgument)
	}
	return domain, userID, nil
}

func (s *Service) AnswerDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, node, call, err := s.resolveDevice(domain, number)
	if err != nil {
		return DeviceResult{}, err
	}
	err = s.deviceCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := legByID(info, binding.LegID)
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if leg.State != string(LegNew) && leg.State != string(LegRinging) {
			return fmt.Errorf("%w: device is not ringing", ErrCallNotActive)
		}
		if _, err := node.API(ctx, "uuid_answer "+leg.LegID); err != nil {
			return fmt.Errorf("answer: %w", err)
		}
		s.logger.Info("answer requested", "device_number", binding.DeviceNumber, "domain", binding.Domain, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg_id", leg.LegID)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) HangupDevice(ctx context.Context, domain, number, cause string) (DeviceResult, error) {
	binding, node, call, err := s.resolveDevice(domain, number)
	if err != nil {
		return DeviceResult{}, err
	}
	err = s.deviceCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		cause = strings.TrimSpace(cause)
		if cause == "" {
			cause = "NORMAL_CLEARING"
		}
		if !hangupCauseRegex.MatchString(cause) {
			return fmt.Errorf("%w: invalid hangup cause", ErrInvalidArgument)
		}
		if err := hangupAll(ctx, node, info, cause); err != nil {
			return err
		}
		s.logger.Info("device hangup requested",
			"device_number", binding.DeviceNumber,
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

func (s *Service) TransferDevice(ctx context.Context, domain, number string, req TransferRequest) (DeviceResult, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" || len(target) > 128 || !targetPattern.MatchString(target) {
		return DeviceResult{}, fmt.Errorf("%w: invalid transfer target", ErrInvalidArgument)
	}
	contextName := strings.TrimSpace(req.Context)
	if contextName != "" && (len(contextName) > 64 || !contextPattern.MatchString(contextName)) {
		return DeviceResult{}, fmt.Errorf("%w: invalid transfer context", ErrInvalidArgument)
	}
	mode := strings.ToLower(strings.TrimSpace(req.TransferMode))
	switch mode {
	case "":
		if deviceNumberPattern.MatchString(target) {
			mode = "device"
		} else {
			mode = "dialplan"
		}
	case "device", "dialplan":
	default:
		return DeviceResult{}, fmt.Errorf("%w: mode must be device or dialplan", ErrInvalidArgument)
	}

	binding, node, call, err := s.resolveDevice(domain, number)
	if err != nil {
		return DeviceResult{}, err
	}
	var response DeviceResult
	err = s.deviceCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		targetDomain := NormalizeDomain(req.TargetDomain)
		if targetDomain == "" {
			targetDomain = NormalizeDomain(binding.Domain)
		}
		if targetDomain == "" {
			targetDomain = s.defaultDomain()
		}
		if !domainPattern.MatchString(targetDomain) {
			return fmt.Errorf("%w: invalid target domain", ErrInvalidArgument)
		}
		if err := s.checkTransferDomain(targetDomain, node.Name()); err != nil {
			return err
		}

		if mode == "device" {
			if s.connect == nil {
				return ErrConnectUnavailable
			}
			if !deviceNumberPattern.MatchString(target) {
				return fmt.Errorf("%w: invalid target device number", ErrInvalidArgument)
			}
			bindingLeg := legByID(info, binding.LegID)
			peer := otherLeg(info, binding.LegID)
			sourceLeg := ""
			releaseLeg := ""
			switch {
			case bindingLeg != nil && bindingLeg.State != string(LegEnded) && peer != nil:
				sourceLeg = peer.LegID
				releaseLeg = bindingLeg.LegID
			case bindingLeg != nil && bindingLeg.State != string(LegEnded):
				sourceLeg = bindingLeg.LegID
			case peer != nil:
				sourceLeg = peer.LegID
			default:
				return ErrCallNotActive
			}
			callerID := strings.TrimSpace(info.Caller)
			if !callerIDPattern.MatchString(callerID) {
				callerID = ""
			}
			result, err := s.connect.Connect(ctx, ConnectRequest{
				CallKey:            binding.CallKey,
				SourceLegID:        sourceLeg,
				ReleaseLegID:       releaseLeg,
				TargetDomain:       targetDomain,
				TargetDeviceNumber: target,
				CallerIDNumber:     callerID,
				LegRole:            "callee",
			})
			if err != nil {
				return err
			}
			s.logger.Info("device connect requested",
				"device_number", binding.DeviceNumber,
				"domain", binding.Domain,
				"call_id", binding.CallKey.ID,
				"node", binding.CallKey.Node,
				"source_leg_id", sourceLeg,
				"release_leg_id", releaseLeg,
				"target_device_number", target,
				"target_domain", targetDomain,
				"connect_id", result.ConnectID,
			)
			response = resultFromBinding(binding)
			response.ConnectID = result.ConnectID
			return nil
		}

		leg := otherLeg(info, binding.LegID)
		if leg == nil {
			leg = legByID(info, binding.LegID)
		}
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		currentDomain := NormalizeDomain(leg.Domain)
		if currentDomain == "" {
			currentDomain = NormalizeDomain(info.Domain)
		}
		if targetDomain != currentDomain {
			if _, err := node.API(ctx, "uuid_setvar "+leg.LegID+" cc_transfer_domain "+targetDomain); err != nil {
				return fmt.Errorf("set transfer domain: %w", err)
			}
		}
		args := []string{"uuid_transfer", leg.LegID, target}
		if contextName != "" {
			args = append(args, "XML", contextName)
		}
		if _, err := node.API(ctx, strings.Join(args, " ")); err != nil {
			return fmt.Errorf("transfer: %w", err)
		}
		s.logger.Info("device transfer requested",
			"device_number", binding.DeviceNumber,
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"leg_id", leg.LegID,
			"target", target,
			"target_domain", targetDomain,
			"context", contextName,
		)
		response = resultFromBinding(binding)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return response, nil
}

func (s *Service) HoldDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, node, call, err := s.resolveDevice(domain, number)
	if err != nil {
		return DeviceResult{}, err
	}
	err = s.deviceCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := otherLeg(info, binding.LegID)
		if leg == nil {
			leg = legByID(info, binding.LegID)
		}
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if _, err := node.API(ctx, "uuid_hold "+leg.LegID); err != nil {
			return fmt.Errorf("hold: %w", err)
		}
		s.setHeld(binding.CallKey, leg.LegID, true)
		s.logger.Info("device hold requested", "device_number", binding.DeviceNumber, "domain", binding.Domain, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg_id", leg.LegID)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) UnholdDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	binding, node, call, err := s.resolveDevice(domain, number)
	if err != nil {
		return DeviceResult{}, err
	}
	err = s.deviceCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := otherLeg(info, binding.LegID)
		if leg == nil {
			leg = legByID(info, binding.LegID)
		}
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if _, err := node.API(ctx, "uuid_hold "+leg.LegID+" off"); err != nil {
			return fmt.Errorf("unhold: %w", err)
		}
		s.setHeld(binding.CallKey, leg.LegID, false)
		s.logger.Info("device unhold requested", "device_number", binding.DeviceNumber, "domain", binding.Domain, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg_id", leg.LegID)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) MuteDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	return s.deviceSimpleControl(ctx, domain, number, "mute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.LegID + " start read mute"
	})
}

func (s *Service) UnmuteDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	return s.deviceSimpleControl(ctx, domain, number, "unmute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.LegID + " stop"
	})
}

func (s *Service) deviceSimpleControl(ctx context.Context, domain, number, action string, command func(*LegInfo) string) (DeviceResult, error) {
	binding, node, call, err := s.resolveDevice(domain, number)
	if err != nil {
		return DeviceResult{}, err
	}
	err = s.deviceCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := legByID(info, binding.LegID)
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if _, err := node.API(ctx, command(leg)); err != nil {
			return fmt.Errorf("%s: %w", action, err)
		}
		s.logger.Info("device "+action+" requested",
			"device_number", binding.DeviceNumber,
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

func (s *Service) setHeld(key CallKey, legID string, held bool) {
	if s.calls == nil {
		return
	}
	if call, ok := s.calls.Get(key); ok {
		if err := call.SetHeld(legID, held); err != nil {
			s.logger.Debug("set held event failed", "call_id", key.ID, "leg_id", legID, "error", err)
		}
	}
}

func (s *Service) resolveDevice(domain, number string) (DeviceBinding, *esl.Client, *Call, error) {
	domain, number, err := s.normalizeDevice(domain, number)
	if err != nil {
		return DeviceBinding{}, nil, nil, err
	}
	if s.calls == nil || s.nodes == nil {
		return DeviceBinding{}, nil, nil, ErrNodeUnavailable
	}
	binding, ok := s.calls.DeviceBinding(domain, number)
	if !ok {
		return DeviceBinding{}, nil, nil, ErrNoActiveCall
	}
	if binding.Reserved {
		return DeviceBinding{}, nil, nil, ErrDeviceBusy
	}
	call, ok := s.calls.Get(binding.CallKey)
	if !ok {
		s.calls.ReleaseDeviceCall(binding.CallKey)
		return DeviceBinding{}, nil, nil, ErrNoActiveCall
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		s.calls.ReleaseDeviceCall(binding.CallKey)
		return DeviceBinding{}, nil, nil, ErrNoActiveCall
	}
	node, err := s.node(binding.Domain, binding.CallKey.Node)
	if err != nil {
		return DeviceBinding{}, nil, nil, err
	}
	return binding, node, call, nil
}

func deviceInfoFromBinding(binding DeviceBinding, info CallInfo) DeviceInfo {
	if binding.Reserved {
		return DeviceInfo{
			Number: binding.DeviceNumber,
			Domain: binding.Domain,
			State:  string(DeviceReserved),
			Call: &DeviceCall{
				CallID:    binding.CallKey.ID,
				Node:      binding.CallKey.Node,
				Domain:    binding.Domain,
				State:     string(DeviceReserved),
				StartedAt: binding.StartedAt,
			},
		}
	}
	var state string
	switch info.State {
	case StateInitiated.String(), StateRinging.String():
		state = string(DeviceRinging)
	case StateAnswered.String(), StateBridged.String(), StateEnding.String():
		state = string(DeviceTalking)
	case StateEnded.String():
		return DeviceInfo{Number: binding.DeviceNumber, Domain: binding.Domain, State: string(DeviceIdle)}
	default:
		state = string(DeviceTalking)
	}
	if state == string(DeviceTalking) {
		for _, leg := range info.Legs {
			if leg.Held {
				state = string(DeviceHeld)
				break
			}
		}
	}
	return DeviceInfo{
		Number: binding.DeviceNumber,
		Domain: binding.Domain,
		State:  state,
		Call: &DeviceCall{
			CallID:    binding.CallKey.ID,
			Node:      binding.CallKey.Node,
			Domain:    info.Domain,
			State:     info.State,
			Direction: binding.Direction,
			Peer:      binding.Peer,
			LegID:     binding.LegID,
			LegRole:   binding.LegRole,
			StartedAt: binding.StartedAt,
		},
	}
}

func resultFromBinding(binding DeviceBinding) DeviceResult {
	return DeviceResult{
		DeviceNumber: binding.DeviceNumber,
		Domain:       binding.Domain,
		CallID:       binding.CallKey.ID,
		Node:         binding.CallKey.Node,
	}
}

func legByID(info CallInfo, legID string) *LegInfo {
	for i := range info.Legs {
		if info.Legs[i].LegID == legID {
			return &info.Legs[i]
		}
	}
	return nil
}

func otherLeg(info CallInfo, legID string) *LegInfo {
	for i := range info.Legs {
		leg := &info.Legs[i]
		if leg.LegID == legID || leg.State == string(LegEnded) {
			continue
		}
		return leg
	}
	return nil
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
