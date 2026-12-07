package telephony

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
)

// Extension returns the current state of one extension. An unknown or idle
// extension is reported as idle; control commands will return ErrNoActiveCall.
func (s *Service) Extension(_ context.Context, extension string) (ExtensionInfo, error) {
	extension = strings.TrimSpace(extension)
	if !extensionPattern.MatchString(extension) {
		return ExtensionInfo{}, fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	info := ExtensionInfo{Extension: extension, State: string(ExtensionIdle)}
	if s.calls == nil {
		return info, nil
	}
	binding, ok := s.calls.ExtensionBinding(extension)
	if !ok {
		return info, nil
	}
	if binding.Reserved {
		return extensionInfoFromBinding(binding, CallInfo{}), nil
	}
	call, ok := s.calls.Get(binding.CallKey)
	if !ok {
		s.calls.ReleaseExtensionCall(binding.CallKey)
		return info, nil
	}
	return extensionInfoFromBinding(binding, call.Snapshot()), nil
}

func (s *Service) AnswerExtension(ctx context.Context, extension string) (ExtensionResult, error) {
	binding, info, node, err := s.resolveExtension(extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	leg := legByID(info, binding.LegID)
	if leg == nil || leg.State == string(LegEnded) {
		return ExtensionResult{}, ErrCallNotActive
	}
	if leg.State != string(LegNew) && leg.State != string(LegRinging) {
		return ExtensionResult{}, fmt.Errorf("%w: extension is not ringing", ErrCallNotActive)
	}
	if _, err := node.API(ctx, "uuid_answer "+leg.ID); err != nil {
		return ExtensionResult{}, fmt.Errorf("answer: %w", err)
	}
	s.logger.Info("answer requested", "extension", binding.Extension, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg", leg.ID)
	return resultFromBinding(binding), nil
}

func (s *Service) HangupExtension(ctx context.Context, extension, cause string) (ExtensionResult, error) {
	binding, info, node, err := s.resolveExtension(extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	cause = strings.TrimSpace(cause)
	if cause == "" {
		cause = "NORMAL_CLEARING"
	}
	if !hangupCauseRegex.MatchString(cause) {
		return ExtensionResult{}, fmt.Errorf("%w: invalid hangup cause", ErrInvalidArgument)
	}
	if err := hangupAll(ctx, node, info, cause); err != nil {
		return ExtensionResult{}, err
	}
	s.logger.Info("extension hangup requested",
		"extension", binding.Extension,
		"call_id", binding.CallKey.ID,
		"node", binding.CallKey.Node,
		"cause", cause,
	)
	return resultFromBinding(binding), nil
}

func (s *Service) TransferExtension(ctx context.Context, extension string, req TransferRequest) (ExtensionResult, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" || len(target) > 128 || !targetPattern.MatchString(target) {
		return ExtensionResult{}, fmt.Errorf("%w: invalid transfer target", ErrInvalidArgument)
	}
	contextName := strings.TrimSpace(req.Context)
	if contextName != "" && (len(contextName) > 64 || !contextPattern.MatchString(contextName)) {
		return ExtensionResult{}, fmt.Errorf("%w: invalid transfer context", ErrInvalidArgument)
	}

	binding, info, node, err := s.resolveExtension(extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	leg := otherLeg(info, binding.LegID)
	if leg == nil {
		leg = legByID(info, binding.LegID)
	}
	if leg == nil || leg.State == string(LegEnded) {
		return ExtensionResult{}, ErrCallNotActive
	}
	args := []string{"uuid_transfer", leg.ID, target}
	if contextName != "" {
		args = append(args, "XML", contextName)
	}
	if _, err := node.API(ctx, strings.Join(args, " ")); err != nil {
		return ExtensionResult{}, fmt.Errorf("transfer: %w", err)
	}
	s.logger.Info("extension transfer requested",
		"extension", binding.Extension,
		"call_id", binding.CallKey.ID,
		"node", binding.CallKey.Node,
		"leg", leg.ID,
		"target", target,
		"context", contextName,
	)
	return resultFromBinding(binding), nil
}

func (s *Service) HoldExtension(ctx context.Context, extension string) (ExtensionResult, error) {
	binding, info, node, err := s.resolveExtension(extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	leg := otherLeg(info, binding.LegID)
	if leg == nil {
		leg = legByID(info, binding.LegID)
	}
	if leg == nil || leg.State == string(LegEnded) {
		return ExtensionResult{}, ErrCallNotActive
	}
	if _, err := node.API(ctx, "uuid_hold "+leg.ID); err != nil {
		return ExtensionResult{}, fmt.Errorf("hold: %w", err)
	}
	s.setHeld(binding.CallKey, leg.ID, true)
	s.calls.SetExtensionHeld(binding.Extension, true)
	s.logger.Info("extension hold requested", "extension", binding.Extension, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg", leg.ID)
	return resultFromBinding(binding), nil
}

func (s *Service) UnholdExtension(ctx context.Context, extension string) (ExtensionResult, error) {
	binding, info, node, err := s.resolveExtension(extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	leg := otherLeg(info, binding.LegID)
	if leg == nil {
		leg = legByID(info, binding.LegID)
	}
	if leg == nil || leg.State == string(LegEnded) {
		return ExtensionResult{}, ErrCallNotActive
	}
	if _, err := node.API(ctx, "uuid_hold "+leg.ID+" off"); err != nil {
		return ExtensionResult{}, fmt.Errorf("unhold: %w", err)
	}
	s.setHeld(binding.CallKey, leg.ID, false)
	s.calls.SetExtensionHeld(binding.Extension, false)
	s.logger.Info("extension unhold requested", "extension", binding.Extension, "call_id", binding.CallKey.ID, "node", binding.CallKey.Node, "leg", leg.ID)
	return resultFromBinding(binding), nil
}

func (s *Service) MuteExtension(ctx context.Context, extension string) (ExtensionResult, error) {
	return s.extensionSimpleControl(ctx, extension, "mute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.ID + " start read mute"
	})
}

func (s *Service) UnmuteExtension(ctx context.Context, extension string) (ExtensionResult, error) {
	return s.extensionSimpleControl(ctx, extension, "unmute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.ID + " stop"
	})
}

func (s *Service) extensionSimpleControl(ctx context.Context, extension, action string, command func(*LegInfo) string) (ExtensionResult, error) {
	binding, info, node, err := s.resolveExtension(extension)
	if err != nil {
		return ExtensionResult{}, err
	}
	leg := legByID(info, binding.LegID)
	if leg == nil || leg.State == string(LegEnded) {
		return ExtensionResult{}, ErrCallNotActive
	}
	if _, err := node.API(ctx, command(leg)); err != nil {
		return ExtensionResult{}, fmt.Errorf("%s: %w", action, err)
	}
	s.logger.Info("extension "+action+" requested",
		"extension", binding.Extension,
		"call_id", binding.CallKey.ID,
		"node", binding.CallKey.Node,
		"leg", leg.ID,
	)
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

func (s *Service) resolveExtension(extension string) (ExtensionBinding, CallInfo, *esl.Client, error) {
	extension = strings.TrimSpace(extension)
	if !extensionPattern.MatchString(extension) {
		return ExtensionBinding{}, CallInfo{}, nil, fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	if s.calls == nil || s.nodes == nil {
		return ExtensionBinding{}, CallInfo{}, nil, ErrNodeUnavailable
	}
	binding, ok := s.calls.ExtensionBinding(extension)
	if !ok {
		return ExtensionBinding{}, CallInfo{}, nil, ErrNoActiveCall
	}
	call, ok := s.calls.Get(binding.CallKey)
	if !ok {
		s.calls.ReleaseExtensionCall(binding.CallKey)
		return ExtensionBinding{}, CallInfo{}, nil, ErrNoActiveCall
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		s.calls.ReleaseExtensionCall(binding.CallKey)
		return ExtensionBinding{}, CallInfo{}, nil, ErrNoActiveCall
	}
	node, err := s.node(binding.CallKey.Node)
	if err != nil {
		return ExtensionBinding{}, CallInfo{}, nil, err
	}
	return binding, info, node, nil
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
				State:     string(ExtensionReserved),
				StartedAt: binding.StartedAt,
			},
		}
	}
	state := string(ExtensionIdle)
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
	if binding.Held && state == string(ExtensionTalking) {
		state = string(ExtensionHeld)
	}
	return ExtensionInfo{
		Extension: binding.Extension,
		Domain:    binding.Domain,
		State:     state,
		Call: &ExtensionCall{
			CallID:    binding.CallKey.ID,
			Node:      binding.CallKey.Node,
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
	if len(matches) != 2 {
		return ""
	}
	if !extensionPattern.MatchString(matches[1]) {
		return ""
	}
	return matches[1]
}

func addExportVars(vars map[string]string, names ...string) {
	seen := make(map[string]bool, len(names)+2)
	values := make([]string, 0, len(names)+2)
	if raw := vars["export_vars"]; raw != "" {
		for _, item := range strings.Split(raw, ",") {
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
