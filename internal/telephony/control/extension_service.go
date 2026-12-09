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

// Extension returns the current state of one extension. An unknown or idle
// extension is reported as idle; control commands will return ErrNoActiveCall.
func (s *Service) Extension(_ context.Context, domain, extension string) (ExtensionInfo, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return ExtensionInfo{}, err
	}
	extension = strings.TrimSpace(extension)
	if !extensionPattern.MatchString(extension) {
		return ExtensionInfo{}, fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	info := ExtensionInfo{Extension: extension, Domain: domain, State: string(ExtensionIdle)}
	if s.calls == nil {
		return info, nil
	}
	binding, ok := s.calls.ExtensionBinding(domain, extension)
	if ok {
		if binding.Reserved {
			info = extensionInfoFromBinding(binding, CallInfo{})
		} else if call, found := s.calls.Get(binding.CallKey); found {
			info = extensionInfoFromBinding(binding, call.Snapshot())
		} else {
			s.calls.ReleaseExtensionCall(binding.CallKey)
		}
	}
	if registration, found := s.calls.Devices().Registration(domain, extension); found {
		info.Registration = registration
	}
	if agent, found := s.calls.Devices().AgentInfo(domain, extension); found {
		info.Agent = &agent
	}
	return info, nil
}

func (s *Service) Agents(_ context.Context, domain string) ([]AgentInfo, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return nil, err
	}
	if s.calls == nil {
		return nil, ErrNodeUnavailable
	}
	return s.calls.Devices().Agents(domain), nil
}

func (s *Service) AgentLogin(_ context.Context, domain, extension string) (AgentInfo, error) {
	domain, extension, err := s.normalizeAgent(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	if s.calls == nil {
		return AgentInfo{}, ErrNodeUnavailable
	}
	return s.calls.Devices().Login(domain, extension)
}

func (s *Service) AgentLogout(_ context.Context, domain, extension string) (AgentInfo, error) {
	domain, extension, err := s.normalizeAgent(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	if s.calls == nil {
		return AgentInfo{}, ErrNodeUnavailable
	}
	return s.calls.Devices().Logout(domain, extension)
}

func (s *Service) AgentPause(_ context.Context, domain, extension, reason string) (AgentInfo, error) {
	domain, extension, err := s.normalizeAgent(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	if s.calls == nil {
		return AgentInfo{}, ErrNodeUnavailable
	}
	return s.calls.Devices().Pause(domain, extension, reason)
}

func (s *Service) AgentResume(_ context.Context, domain, extension string) (AgentInfo, error) {
	domain, extension, err := s.normalizeAgent(domain, extension)
	if err != nil {
		return AgentInfo{}, err
	}
	if s.calls == nil {
		return AgentInfo{}, ErrNodeUnavailable
	}
	return s.calls.Devices().Resume(domain, extension)
}

// extensionCommand maps a call that disappeared between resolve and the
// command lock to the extension-facing idle error.
func (s *Service) extensionCommand(ctx context.Context, call *Call, fn func(context.Context, CallInfo) error) error {
	err := call.Command(ctx, fn)
	if errors.Is(err, ErrCallNotFound) {
		return ErrNoActiveCall
	}
	return err
}

func (s *Service) normalizeAgent(domain, extension string) (string, string, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return "", "", err
	}
	extension = strings.TrimSpace(extension)
	if !extensionPattern.MatchString(extension) {
		return "", "", fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	return domain, extension, nil
}

func (s *Service) AnswerExtension(ctx context.Context, domain, extension string) (ExtensionResult, error) {
	binding, node, call, err := s.resolveExtension(domain, extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	err = s.extensionCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := legByID(info, binding.LegID)
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if leg.State != string(LegNew) && leg.State != string(LegRinging) {
			return fmt.Errorf("%w: extension is not ringing", ErrCallNotActive)
		}
		if _, err := node.API(ctx, "uuid_answer "+leg.ID); err != nil {
			return fmt.Errorf("answer: %w", err)
		}
		s.logger.Info("answer requested", "extension", binding.Extension, "domain", binding.Domain, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg", leg.ID)
		return nil
	})
	if err != nil {
		return ExtensionResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) HangupExtension(ctx context.Context, domain, extension, cause string) (ExtensionResult, error) {
	binding, node, call, err := s.resolveExtension(domain, extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	err = s.extensionCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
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
		s.logger.Info("extension hangup requested",
			"extension", binding.Extension,
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"cause", cause,
		)
		return nil
	})
	if err != nil {
		return ExtensionResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) TransferExtension(ctx context.Context, domain, extension string, req TransferRequest) (ExtensionResult, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" || len(target) > 128 || !targetPattern.MatchString(target) {
		return ExtensionResult{}, fmt.Errorf("%w: invalid transfer target", ErrInvalidArgument)
	}
	contextName := strings.TrimSpace(req.Context)
	if contextName != "" && (len(contextName) > 64 || !contextPattern.MatchString(contextName)) {
		return ExtensionResult{}, fmt.Errorf("%w: invalid transfer context", ErrInvalidArgument)
	}
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	switch mode {
	case "":
		if extensionPattern.MatchString(target) {
			mode = "extension"
		} else {
			mode = "dialplan"
		}
	case "extension", "dialplan":
	default:
		return ExtensionResult{}, fmt.Errorf("%w: mode must be extension or dialplan", ErrInvalidArgument)
	}

	binding, node, call, err := s.resolveExtension(domain, extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	var response ExtensionResult
	err = s.extensionCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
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

		if mode == "extension" {
			if s.connect == nil {
				return ErrConnectUnavailable
			}
			if !extensionPattern.MatchString(target) {
				return fmt.Errorf("%w: invalid target extension", ErrInvalidArgument)
			}
			bindingLeg := legByID(info, binding.LegID)
			peer := otherLeg(info, binding.LegID)
			sourceLeg := ""
			releaseLeg := ""
			switch {
			case bindingLeg != nil && bindingLeg.State != string(LegEnded) && peer != nil:
				sourceLeg = peer.ID
				releaseLeg = bindingLeg.ID
			case bindingLeg != nil && bindingLeg.State != string(LegEnded):
				sourceLeg = bindingLeg.ID
			case peer != nil:
				sourceLeg = peer.ID
			default:
				return ErrCallNotActive
			}
			callerID := strings.TrimSpace(info.Caller)
			if !callerIDPattern.MatchString(callerID) {
				callerID = ""
			}
			result, err := s.connect.Connect(ctx, ConnectRequest{
				CallKey:         binding.CallKey,
				SourceLeg:       sourceLeg,
				ReleaseLeg:      releaseLeg,
				TargetDomain:    targetDomain,
				TargetExtension: target,
				CallerID:        callerID,
				Role:            "callee",
			})
			if err != nil {
				return err
			}
			s.logger.Info("extension connect requested",
				"extension", binding.Extension,
				"domain", binding.Domain,
				"call_id", binding.CallKey.ID,
				"node", binding.CallKey.Node,
				"source_leg", sourceLeg,
				"release_leg", releaseLeg,
				"target", target,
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
			if _, err := node.API(ctx, "uuid_setvar "+leg.ID+" cc_transfer_domain "+targetDomain); err != nil {
				return fmt.Errorf("set transfer domain: %w", err)
			}
		}
		args := []string{"uuid_transfer", leg.ID, target}
		if contextName != "" {
			args = append(args, "XML", contextName)
		}
		if _, err := node.API(ctx, strings.Join(args, " ")); err != nil {
			return fmt.Errorf("transfer: %w", err)
		}
		s.logger.Info("extension transfer requested",
			"extension", binding.Extension,
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"leg", leg.ID,
			"target", target,
			"target_domain", targetDomain,
			"context", contextName,
		)
		response = resultFromBinding(binding)
		return nil
	})
	if err != nil {
		return ExtensionResult{}, err
	}
	return response, nil
}

func (s *Service) HoldExtension(ctx context.Context, domain, extension string) (ExtensionResult, error) {
	binding, node, call, err := s.resolveExtension(domain, extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	err = s.extensionCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := otherLeg(info, binding.LegID)
		if leg == nil {
			leg = legByID(info, binding.LegID)
		}
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if _, err := node.API(ctx, "uuid_hold "+leg.ID); err != nil {
			return fmt.Errorf("hold: %w", err)
		}
		s.setHeld(binding.CallKey, leg.ID, true)
		s.logger.Info("extension hold requested", "extension", binding.Extension, "domain", binding.Domain, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg", leg.ID)
		return nil
	})
	if err != nil {
		return ExtensionResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) UnholdExtension(ctx context.Context, domain, extension string) (ExtensionResult, error) {
	binding, node, call, err := s.resolveExtension(domain, extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	err = s.extensionCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := otherLeg(info, binding.LegID)
		if leg == nil {
			leg = legByID(info, binding.LegID)
		}
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if _, err := node.API(ctx, "uuid_hold "+leg.ID+" off"); err != nil {
			return fmt.Errorf("unhold: %w", err)
		}
		s.setHeld(binding.CallKey, leg.ID, false)
		s.logger.Info("extension unhold requested", "extension", binding.Extension, "domain", binding.Domain, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg", leg.ID)
		return nil
	})
	if err != nil {
		return ExtensionResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) MuteExtension(ctx context.Context, domain, extension string) (ExtensionResult, error) {
	return s.extensionSimpleControl(ctx, domain, extension, "mute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.ID + " start read mute"
	})
}

func (s *Service) UnmuteExtension(ctx context.Context, domain, extension string) (ExtensionResult, error) {
	return s.extensionSimpleControl(ctx, domain, extension, "unmute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.ID + " stop"
	})
}

func (s *Service) extensionSimpleControl(ctx context.Context, domain, extension, action string, command func(*LegInfo) string) (ExtensionResult, error) {
	binding, node, call, err := s.resolveExtension(domain, extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	err = s.extensionCommand(ctx, call, func(ctx context.Context, info CallInfo) error {
		leg := legByID(info, binding.LegID)
		if leg == nil || leg.State == string(LegEnded) {
			return ErrCallNotActive
		}
		if _, err := node.API(ctx, command(leg)); err != nil {
			return fmt.Errorf("%s: %w", action, err)
		}
		s.logger.Info("extension "+action+" requested",
			"extension", binding.Extension,
			"domain", binding.Domain,
			"call_id", binding.CallKey.ID,
			"node", binding.CallKey.Node,
			"leg", leg.ID,
		)
		return nil
	})
	if err != nil {
		return ExtensionResult{}, err
	}
	return resultFromBinding(binding), nil
}

func (s *Service) setHeld(key CallKey, legID string, held bool) {
	if s.calls == nil {
		return
	}
	if call, ok := s.calls.Get(key); ok {
		if err := call.SetHeld(legID, held); err != nil {
			s.logger.Debug("set held event failed", "call_id", key.ID, "leg", legID, "error", err)
		}
	}
}

func (s *Service) resolveExtension(domain, extension string) (ExtensionBinding, *esl.Client, *Call, error) {
	domain, err := s.normalizeDomain(domain)
	if err != nil {
		return ExtensionBinding{}, nil, nil, err
	}
	extension = strings.TrimSpace(extension)
	if !extensionPattern.MatchString(extension) {
		return ExtensionBinding{}, nil, nil, fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	if s.calls == nil || s.nodes == nil {
		return ExtensionBinding{}, nil, nil, ErrNodeUnavailable
	}
	binding, ok := s.calls.ExtensionBinding(domain, extension)
	if !ok {
		return ExtensionBinding{}, nil, nil, ErrNoActiveCall
	}
	if binding.Reserved {
		// A reservation belongs to an originate that has not created a call
		// yet. Do not release it from a control request; that would allow a
		// second allocation for the same extension.
		return ExtensionBinding{}, nil, nil, ErrExtensionBusy
	}
	call, ok := s.calls.Get(binding.CallKey)
	if !ok {
		s.calls.ReleaseExtensionCall(binding.CallKey)
		return ExtensionBinding{}, nil, nil, ErrNoActiveCall
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		s.calls.ReleaseExtensionCall(binding.CallKey)
		return ExtensionBinding{}, nil, nil, ErrNoActiveCall
	}
	node, err := s.node(binding.Domain, binding.CallKey.Node)
	if err != nil {
		return ExtensionBinding{}, nil, nil, err
	}
	return binding, node, call, nil
}

func extensionInfoFromBinding(binding ExtensionBinding, info CallInfo) ExtensionInfo {
	if binding.Reserved {
		return ExtensionInfo{
			Extension: binding.Extension,
			Domain:    binding.Domain,
			State:     string(ExtensionReserved),
			Call: &ExtensionCall{
				CallID:    binding.CallKey.ID,
				Node:      binding.CallKey.Node,
				Domain:    binding.Domain,
				State:     string(ExtensionReserved),
				StartedAt: binding.StartedAt,
			},
		}
	}
	var state string
	switch info.State {
	case StateInitiated.String(), StateRinging.String():
		state = string(ExtensionRinging)
	case StateAnswered.String(), StateBridged.String(), StateEnding.String():
		state = string(ExtensionTalking)
	case StateEnded.String():
		return ExtensionInfo{Extension: binding.Extension, Domain: binding.Domain, State: string(ExtensionIdle)}
	default:
		state = string(ExtensionTalking)
	}
	if state == string(ExtensionTalking) {
		for _, leg := range info.LegDetails {
			if leg.Held {
				state = string(ExtensionHeld)
				break
			}
		}
	}
	return ExtensionInfo{
		Extension: binding.Extension,
		Domain:    binding.Domain,
		State:     state,
		Call: &ExtensionCall{
			CallID:    binding.CallKey.ID,
			Node:      binding.CallKey.Node,
			Domain:    info.Domain,
			State:     info.State,
			Direction: binding.Direction,
			Peer:      binding.Peer,
			LegID:     binding.LegID,
			Role:      binding.Role,
			StartedAt: binding.StartedAt,
		},
	}
}

func resultFromBinding(binding ExtensionBinding) ExtensionResult {
	return ExtensionResult{
		Extension: binding.Extension,
		Domain:    binding.Domain,
		CallID:    binding.CallKey.ID,
		Node:      binding.CallKey.Node,
	}
}

func legByID(info CallInfo, legID string) *LegInfo {
	for i := range info.LegDetails {
		if info.LegDetails[i].ID == legID {
			return &info.LegDetails[i]
		}
	}
	return nil
}

func otherLeg(info CallInfo, legID string) *LegInfo {
	for i := range info.LegDetails {
		leg := &info.LegDetails[i]
		if leg.ID == legID || leg.State == string(LegEnded) {
			continue
		}
		return leg
	}
	return nil
}

func hangupAll(ctx context.Context, node *esl.Client, info CallInfo, cause string) error {
	killed := 0
	var firstErr error
	for i := range info.LegDetails {
		leg := &info.LegDetails[i]
		if leg.State == string(LegEnded) {
			continue
		}
		if err := node.Hangup(ctx, leg.ID, cause); err != nil {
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

func extensionFromEndpoint(endpoint string) string {
	matches := userEndpointRegexp.FindStringSubmatch(strings.TrimSpace(endpoint))
	if len(matches) != 3 {
		return ""
	}
	if !extensionPattern.MatchString(matches[1]) {
		return ""
	}
	return matches[1]
}

// endpointDomain returns the domain part of a user/<ext>@<domain> endpoint.
// A port is stripped so user/1000@example.com:5060 matches example.com.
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
