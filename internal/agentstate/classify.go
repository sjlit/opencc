package agentstate

import (
	"time"

	telregistry "github.com/sjlit/opencc/internal/telephony/registry"

	"github.com/sjlit/opencc/internal/reports"
)

// Classification is the reporting state derived from one runtime AgentView.
type Classification struct {
	State        string
	PauseReason  string
	CallID       string
	DeviceNumber string
}

// Classify maps the runtime ACD view to a reporting state. The precedence is:
// logged_out > talking/ringing assignment > paused > wrap_up/cooldown >
// unavailable (logged in but not registered) > idle.
func Classify(view telregistry.AgentView, now time.Time) Classification {
	result := Classification{State: reports.StateIdle, DeviceNumber: view.CurrentDeviceNumber}
	if view.Domain != "" && view.ACDState == telregistry.AcdStateLoggedOut {
		result.State = reports.StateLoggedOut
		return result
	}
	if view.ACDState == telregistry.AcdStatePaused {
		result.State = reports.StatePaused
		result.PauseReason = view.PauseReason
		return result
	}
	if view.ACDState == telregistry.AcdStateWrapUp {
		result.State = reports.StateWrapUp
		return result
	}
	if view.Assignment != nil {
		result.CallID = view.Assignment.CallID
		if view.Assignment.ConnectedAt != nil {
			result.State = reports.StateTalking
		} else {
			result.State = reports.StateRinging
			result.CallID = view.Assignment.CallID
		}
		return result
	}
	if view.WrapUpUntil != nil && now.Before(*view.WrapUpUntil) {
		result.State = reports.StateWrapUp
		return result
	}
	if view.NextEligibleAt != nil && now.Before(*view.NextEligibleAt) {
		result.State = reports.StateWrapUp
		return result
	}
	if !view.Registered {
		result.State = reports.StateUnavailable
		return result
	}
	result.State = reports.StateIdle
	return result
}
