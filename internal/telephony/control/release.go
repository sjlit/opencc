package control

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/esl"
)

const (
	releaseSupportedVariable = "cc_release_supported"
	releaseRequestedVariable = "cc_release_requested"
	releaseCountVariable     = "cc_release_count"
	maxReleaseCount          = 3
)

var (
	ErrReleaseUnsupported = errors.New("flow does not support releasing the agent")
	ErrReleaseLimit       = errors.New("release limit reached")
)

// ReleaseDevice hands the caller back to its flow and releases only the
// agent's leg. The flow's wait_bridge_end sees cc_release_requested and takes
// its @released branch.
func (s *Service) ReleaseDevice(ctx context.Context, domain, number string) (DeviceResult, error) {
	var result DeviceResult
	_, err := s.runDeviceCommand(ctx, domain, number, func(binding DeviceBinding, node *esl.Client, call *Call, info CallInfo, leg LegInfo) error {
		peer, ok := info.BridgePeer(leg.LegID)
		if !ok || peer.State == string(LegEnded) {
			return ErrCallNotBridged
		}
		supported, err := getLegVariable(ctx, node, peer.LegID, releaseSupportedVariable)
		if err != nil {
			return err
		}
		if !strings.EqualFold(strings.TrimSpace(supported), "true") {
			return ErrReleaseUnsupported
		}
		rawCount, err := getLegVariable(ctx, node, peer.LegID, releaseCountVariable)
		if err != nil {
			return err
		}
		rawRequested, err := getLegVariable(ctx, node, peer.LegID, releaseRequestedVariable)
		if err != nil {
			return err
		}
		count := 0
		if raw := strings.TrimSpace(rawCount); raw != "" {
			parsed, convErr := strconv.Atoi(raw)
			if convErr != nil || parsed < 0 {
				return fmt.Errorf("%w: invalid release count %q", ErrInvalidArgument, raw)
			}
			count = parsed
		}
		if count >= maxReleaseCount {
			return ErrReleaseLimit
		}
		commandCtx, cancel := context.WithTimeout(ctx, connectCommandTimeout)
		defer cancel()
		if _, err := node.API(commandCtx, fmt.Sprintf("uuid_setvar %s %s %d", peer.LegID, releaseCountVariable, count+1)); err != nil {
			return fmt.Errorf("set release count: %w", err)
		}
		if _, err := node.API(commandCtx, fmt.Sprintf("uuid_setvar %s %s true", peer.LegID, releaseRequestedVariable)); err != nil {
			return fmt.Errorf("set release requested: %w", err)
		}
		if hangupErr := node.Hangup(commandCtx, leg.LegID, "NORMAL_CLEARING"); hangupErr != nil && !esl.IsGoneChannel(hangupErr) {
			// If the agent leg is still active the release did not happen:
			// restore the markers so a retry does not double-count or leave a
			// stale release request behind.
			if call == nil || legStillActive(call, leg.LegID) {
				if rollbackErr := rollbackReleaseMarkers(node, peer.LegID, rawCount, rawRequested); rollbackErr != nil {
					s.logger.Warn("release marker rollback failed",
						"call_id", info.CallID, "leg_id", peer.LegID, "error", rollbackErr)
				}
				return fmt.Errorf("release agent leg: %w", hangupErr)
			}
		}
		s.logger.Info("agent released to flow",
			"call_id", info.CallID, "domain", binding.Domain, "node", binding.CallKey.Node,
			"agent_leg", leg.LegID, "customer_leg", peer.LegID, "release_count", count+1)
		result = resultFromBinding(binding)
		return nil
	})
	if err != nil {
		return DeviceResult{}, err
	}
	return result, nil
}

func legStillActive(call *Call, legID string) bool {
	if call == nil {
		return false
	}
	leg, ok := call.Snapshot().Leg(legID)
	return ok && leg.State != string(LegEnded)
}

func rollbackReleaseMarkers(node *esl.Client, legID, rawCount, rawRequested string) error {
	ctx, cancel := context.WithTimeout(context.Background(), connectCommandTimeout)
	defer cancel()
	for _, item := range []struct {
		name string
		raw  string
	}{
		{releaseRequestedVariable, rawRequested},
		{releaseCountVariable, rawCount},
	} {
		command := "uuid_setvar " + legID + " " + item.name
		if raw := strings.TrimSpace(item.raw); raw != "" {
			command += " " + raw
		}
		if _, err := node.API(ctx, command); err != nil && !esl.IsGoneChannel(err) {
			return fmt.Errorf("restore %s: %w", item.name, err)
		}
	}
	return nil
}

func getLegVariable(ctx context.Context, node *esl.Client, legID, name string) (string, error) {
	var (
		value string
		err   error
	)
	for attempt := 0; attempt < 2; attempt++ {
		commandCtx, cancel := context.WithTimeout(ctx, connectCommandTimeout)
		value, err = node.API(commandCtx, "uuid_getvar "+legID+" "+name)
		cancel()
		if err == nil {
			break
		}
		if esl.IsGoneChannel(err) {
			return "", ErrLegNotActive
		}
		if attempt == 1 {
			return "", err
		}
		time.Sleep(20 * time.Millisecond)
	}
	value = strings.TrimSpace(value)
	if value == "_undef_" || strings.HasPrefix(value, "-ERR") {
		return "", nil
	}
	return value, nil
}
