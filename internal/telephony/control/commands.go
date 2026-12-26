package control

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/sjlit/opencc/internal/esl"
)

// validateTransferRequest normalizes and validates the mode-independent
// fields of a transfer request. transfer_mode is required so call and device
// routes never disagree on defaults.
func validateTransferRequest(req TransferRequest) (target, contextName, mode string, err error) {
	target = strings.TrimSpace(req.Target)
	if target == "" || len(target) > 128 || !targetPattern.MatchString(target) {
		return "", "", "", fmt.Errorf("%w: invalid transfer target", ErrInvalidArgument)
	}
	contextName = strings.TrimSpace(req.Context)
	if contextName != "" && (len(contextName) > 64 || !contextPattern.MatchString(contextName)) {
		return "", "", "", fmt.Errorf("%w: invalid transfer context", ErrInvalidArgument)
	}
	mode = strings.ToLower(strings.TrimSpace(req.TransferMode))
	switch mode {
	case "device", "dialplan":
	default:
		return "", "", "", fmt.Errorf("%w: transfer_mode must be device or dialplan", ErrInvalidArgument)
	}
	if mode == "device" {
		if contextName != "" {
			return "", "", "", fmt.Errorf("%w: context is only valid for dialplan transfer", ErrInvalidArgument)
		}
		if !deviceNumberPattern.MatchString(target) {
			return "", "", "", fmt.Errorf("%w: invalid target device number", ErrInvalidArgument)
		}
	}
	return target, contextName, mode, nil
}

func requireActiveLeg(info CallInfo, legID string) (LegInfo, error) {
	legID = strings.TrimSpace(legID)
	if legID == "" || !legIDPattern.MatchString(legID) {
		return LegInfo{}, fmt.Errorf("%w: invalid leg id", ErrInvalidArgument)
	}
	leg, ok := info.Leg(legID)
	if !ok {
		return LegInfo{}, ErrLegNotFound
	}
	if leg.State == string(LegEnded) {
		return LegInfo{}, ErrLegNotActive
	}
	return *leg, nil
}

func (s *Service) resolveTransferDomain(info CallInfo, node *esl.Client, requested string) (string, error) {
	targetDomain := NormalizeDomain(requested)
	if targetDomain == "" {
		targetDomain = NormalizeDomain(info.Domain)
	}
	if targetDomain == "" {
		targetDomain = s.defaultDomain()
	}
	if !domainPattern.MatchString(targetDomain) {
		return "", fmt.Errorf("%w: invalid target domain", ErrInvalidArgument)
	}
	if err := s.checkTransferDomain(info.Domain, targetDomain, node.Name()); err != nil {
		return "", err
	}
	return targetDomain, nil
}

// planBridgeLegs resolves the bridge transfer plan from the leg being
// transferred away from. When the source leg is bridged, its peer remains in
// the call as the anchor and the source is released after the new target
// answers; otherwise the source itself remains as the anchor.
func planBridgeLegs(info CallInfo, sourceLegID string) (anchorLegID, replaceLegID string) {
	anchorLegID = sourceLegID
	if peer, ok := info.BridgePeer(sourceLegID); ok && peer.State != string(LegEnded) {
		anchorLegID = peer.LegID
		replaceLegID = sourceLegID
	}
	return anchorLegID, replaceLegID
}

func deviceBridgeLeg(info CallInfo, deviceLeg LegInfo) (sourceLegID, dialplanLegID string) {
	dialplanLegID = deviceLeg.LegID
	if peer, ok := info.BridgePeer(deviceLeg.LegID); ok && peer.State != string(LegEnded) {
		dialplanLegID = peer.LegID
	}
	return deviceLeg.LegID, dialplanLegID
}

func (s *Service) bridgeTransferLocked(
	ctx context.Context,
	key CallKey,
	info CallInfo,
	target, targetDomain, anchorLegID, replaceLegID string,
) (ConnectResult, error) {
	if s.connect == nil {
		return ConnectResult{}, ErrConnectUnavailable
	}
	if anchorLegID == "" {
		return ConnectResult{}, fmt.Errorf("%w: missing anchor leg", ErrInvalidArgument)
	}
	if replaceLegID != "" && replaceLegID == anchorLegID {
		return ConnectResult{}, fmt.Errorf("%w: replace leg must differ from anchor leg", ErrInvalidArgument)
	}
	callerID := strings.TrimSpace(info.Caller)
	if !callerIDPattern.MatchString(callerID) {
		callerID = ""
	}
	result, err := s.connect.Connect(ctx, ConnectRequest{
		CallKey:            key,
		SourceLegID:        anchorLegID,
		ReleaseLegID:       replaceLegID,
		TargetDomain:       targetDomain,
		TargetDeviceNumber: target,
		CallerIDNumber:     callerID,
		LegRole:            "callee",
	})
	if err != nil {
		return ConnectResult{}, err
	}
	s.logger.Info("transfer connect requested",
		"call_id", key.ID,
		"node", key.Node,
		"anchor_leg_id", anchorLegID,
		"replace_leg_id", replaceLegID,
		"target", target,
		"target_domain", targetDomain,
		"connect_id", result.ConnectID,
	)
	return result, nil
}

func (s *Service) dialplanTransferLocked(
	ctx context.Context,
	node *esl.Client,
	info CallInfo,
	leg LegInfo,
	target, contextName, targetDomain string,
) error {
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
	s.logger.Info("transfer requested",
		"call_id", info.CallID,
		"node", info.Node,
		"leg_id", leg.LegID,
		"target", target,
		"target_domain", targetDomain,
		"context", contextName,
	)
	return nil
}

func (s *Service) withCallLeg(
	ctx context.Context,
	key CallKey,
	legID string,
	fn func(node *esl.Client, call *Call, info CallInfo, leg LegInfo) error,
) error {
	if s.calls == nil || s.nodes == nil {
		return ErrNodeUnavailable
	}
	call, ok := s.calls.Get(key)
	if !ok {
		return ErrCallNotFound
	}
	return call.Command(ctx, func(ctx context.Context, info CallInfo) error {
		leg, err := requireActiveLeg(info, legID)
		if err != nil {
			return err
		}
		node, err := s.node(info.Domain, key.Node)
		if err != nil {
			return err
		}
		return fn(node, call, info, leg)
	})
}

func (s *Service) runDeviceCommand(
	ctx context.Context,
	domain, number string,
	fn func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error,
) (DeviceBinding, error) {
	if s.calls == nil || s.nodes == nil {
		return DeviceBinding{}, ErrNodeUnavailable
	}
	domain, number, err := s.normalizeDevice(domain, number)
	if err != nil {
		return DeviceBinding{}, err
	}
	binding, ok := s.calls.DeviceBinding(domain, number)
	if !ok {
		return DeviceBinding{}, ErrNoActiveCall
	}
	if binding.Reserved {
		return DeviceBinding{}, ErrDeviceBusy
	}
	call, ok := s.calls.Get(binding.CallKey)
	if !ok {
		s.calls.ReleaseDeviceCall(binding.CallKey)
		return DeviceBinding{}, ErrNoActiveCall
	}
	var resolved DeviceBinding
	err = call.Command(ctx, func(ctx context.Context, info CallInfo) error {
		current, ok := s.calls.DeviceBinding(domain, number)
		if !ok {
			return ErrNoActiveCall
		}
		if current.Reserved {
			return ErrDeviceBusy
		}
		if current.CallKey != binding.CallKey {
			return ErrDeviceStateChanged
		}
		leg, ok := current.ActiveLeg(info)
		if !ok {
			return ErrNoActiveCall
		}
		node, err := s.node(current.Domain, current.CallKey.Node)
		if err != nil {
			return err
		}
		if err := fn(current, node, call, info, leg); err != nil {
			return err
		}
		resolved = current
		return nil
	})
	if errors.Is(err, ErrCallNotFound) {
		return DeviceBinding{}, ErrNoActiveCall
	}
	if err != nil {
		return DeviceBinding{}, err
	}
	return resolved, nil
}

// DTMFRequest sends DTMF digits across a call.
type DTMFRequest struct {
	Digits string
	// Tone length in milliseconds; FreeSWITCH chooses it when 0.
	DurationMS int
	// Target names who hears the digits: the peer of the leg (the default) or
	// the leg itself.
	Target string
}

const (
	DTMFTargetPeer = "peer"
	DTMFTargetSelf = "self"

	maxDTMFDurationMS = 5000
)

func validateDTMFRequest(req DTMFRequest) (digits string, durationMS int, target string, err error) {
	digits = strings.ToUpper(strings.TrimSpace(req.Digits))
	if !DTMFDigitsPattern.MatchString(digits) {
		return "", 0, "", fmt.Errorf("%w: digits must be 1-32 of 0-9 A-D * #", ErrInvalidArgument)
	}
	target = strings.ToLower(strings.TrimSpace(req.Target))
	if target == "" {
		target = DTMFTargetPeer
	}
	if target != DTMFTargetPeer && target != DTMFTargetSelf {
		return "", 0, "", fmt.Errorf("%w: target must be peer or self", ErrInvalidArgument)
	}
	if req.DurationMS < 0 || req.DurationMS > maxDTMFDurationMS {
		return "", 0, "", fmt.Errorf("%w: duration_ms must be 0-%d", ErrInvalidArgument, maxDTMFDurationMS)
	}
	return digits, req.DurationMS, target, nil
}

// sendDTMFLocked sends digits from one side of the call so that the other side
// hears them: uuid_send_dtmf makes a leg transmit. "The leg's peer hears
// them" transmits from the leg, "the leg itself hears them" from its bridge
// peer, which needs the call to be bridged.
func (s *Service) sendDTMFLocked(
	ctx context.Context, node *esl.Client, info CallInfo, leg LegInfo,
	digits string, durationMS int, target string,
) error {
	var sender LegInfo
	if target == DTMFTargetSelf {
		peer, ok := info.BridgePeer(leg.LegID)
		if !ok || peer.State == string(LegEnded) {
			return ErrCallNotBridged
		}
		sender = *peer
	} else {
		if leg.State == string(LegEnded) {
			return ErrLegNotActive
		}
		sender = leg
	}
	argument := digits
	if durationMS > 0 {
		argument = fmt.Sprintf("%s@%d", digits, durationMS)
	}
	if _, err := node.API(ctx, "uuid_send_dtmf "+sender.LegID+" "+argument); err != nil {
		return fmt.Errorf("send dtmf: %w", err)
	}
	// Digits may carry a PIN, so only their count is logged.
	s.logger.Info("dtmf sent",
		"call_id", info.CallID, "node", node.Name(), "leg_id", sender.LegID,
		"target", target, "digits", len(digits), "duration_ms", durationMS,
	)
	return nil
}

func (s *Service) setHeldOnLegLocked(ctx context.Context, node *esl.Client, call *Call, leg LegInfo, held bool) error {
	if leg.State == string(LegEnded) {
		return ErrLegNotActive
	}
	if leg.Held == held {
		return nil
	}
	command := "uuid_hold " + leg.LegID
	if !held {
		command = "uuid_hold off " + leg.LegID
	}
	if _, err := node.API(ctx, command); err != nil {
		return fmt.Errorf("hold: %w", err)
	}
	if err := call.SetHeldLocked(leg.LegID, held); err != nil {
		s.logger.Debug("set held state failed", "leg_id", leg.LegID, "error", err)
	}
	action := "hold"
	if !held {
		action = "unhold"
	}
	s.logger.Info(action+" requested", "call_id", call.ID(), "node", node.Name(), "leg_id", leg.LegID)
	return nil
}

func (s *Service) setMutedOnLegLocked(ctx context.Context, node *esl.Client, call *Call, leg LegInfo, muted bool) error {
	if leg.State == string(LegEnded) {
		return ErrLegNotActive
	}
	if leg.Muted == muted {
		return nil
	}
	command := "uuid_audio " + leg.LegID + " stop"
	if muted {
		command = "uuid_audio " + leg.LegID + " start read mute"
	}
	if _, err := node.API(ctx, command); err != nil {
		return fmt.Errorf("mute: %w", err)
	}
	if err := call.SetMutedLocked(leg.LegID, muted); err != nil {
		s.logger.Debug("set muted state failed", "leg_id", leg.LegID, "error", err)
	}
	action := "mute"
	if !muted {
		action = "unmute"
	}
	s.logger.Info(action+" requested", "call_id", call.ID(), "node", node.Name(), "leg_id", leg.LegID)
	return nil
}

func (s *Service) transferCall(ctx context.Context, key CallKey, req TransferRequest) (TransferResult, error) {
	target, contextName, mode, err := validateTransferRequest(req)
	if err != nil {
		return TransferResult{}, err
	}
	sourceLegID := strings.TrimSpace(req.SourceLegID)
	if sourceLegID == "" {
		return TransferResult{}, fmt.Errorf("%w: source_leg_id is required", ErrInvalidArgument)
	}
	if s.calls == nil || s.nodes == nil {
		return TransferResult{}, ErrNodeUnavailable
	}
	call, ok := s.calls.Get(key)
	if !ok {
		return TransferResult{}, ErrCallNotFound
	}
	result := TransferResult{CallID: key.ID, Node: key.Node, SourceLegID: sourceLegID}
	err = call.Command(ctx, func(ctx context.Context, info CallInfo) error {
		node, err := s.node(info.Domain, key.Node)
		if err != nil {
			return err
		}
		targetDomain, err := s.resolveTransferDomain(info, node, req.TargetDomain)
		if err != nil {
			return err
		}
		switch mode {
		case "device":
			sourceLeg, err := requireActiveLeg(info, sourceLegID)
			if err != nil {
				return err
			}
			anchorLegID, replaceLegID := planBridgeLegs(info, sourceLeg.LegID)
			connect, err := s.bridgeTransferLocked(ctx, key, info, target, targetDomain, anchorLegID, replaceLegID)
			if err != nil {
				return err
			}
			result.AnchorLegID = anchorLegID
			result.ReplaceLegID = replaceLegID
			result.ConnectID = connect.ConnectID
			return nil
		case "dialplan":
			leg, err := requireActiveLeg(info, sourceLegID)
			if err != nil {
				return err
			}
			if err := s.dialplanTransferLocked(ctx, node, info, leg, target, contextName, targetDomain); err != nil {
				return err
			}
			result.TargetLegID = leg.LegID
			return nil
		}
		return fmt.Errorf("%w: transfer_mode must be device or dialplan", ErrInvalidArgument)
	})
	if err != nil {
		return TransferResult{}, err
	}
	return result, nil
}

func legByID(info CallInfo, legID string) *LegInfo {
	leg, ok := info.Leg(legID)
	if !ok {
		return nil
	}
	return leg
}
