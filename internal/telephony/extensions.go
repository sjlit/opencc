package telephony

import (
	"errors"
	"strings"
	"sync"
	"time"
)

var ErrExtensionBusy = errors.New("extension is busy")

type ExtensionState string

const (
	ExtensionIdle     ExtensionState = "idle"
	ExtensionReserved ExtensionState = "reserved"
	ExtensionRinging  ExtensionState = "ringing"
	ExtensionTalking  ExtensionState = "talking"
	ExtensionHeld     ExtensionState = "held"
)

const extensionReservationTTL = 60 * time.Second

// ExtensionCall is the active call currently associated with an extension.
type ExtensionCall struct {
	CallID    string    `json:"call_id"`
	Node      string    `json:"node"`
	State     string    `json:"state"`
	Direction string    `json:"direction,omitempty"`
	Peer      string    `json:"peer,omitempty"`
	LegID     string    `json:"leg_id"`
	Role      string    `json:"role,omitempty"`
	StartedAt time.Time `json:"started_at"`
}

// ExtensionInfo is the public extension state. An extension can have at most
// one active call; Call is nil while the extension is idle.
type ExtensionInfo struct {
	Extension string         `json:"extension"`
	Domain    string         `json:"domain,omitempty"`
	State     string         `json:"state"`
	Call      *ExtensionCall `json:"call,omitempty"`
}

// ExtensionBinding links one extension to one leg of a call. The leg belongs
// to the extension; the peer leg is the other party.
type ExtensionBinding struct {
	Extension string
	Domain    string
	CallKey   CallKey
	LegID     string
	LegIDs    map[string]struct{}
	Role      string
	Direction string
	Peer      string
	StartedAt time.Time
	Reserved  bool
}

// ExtensionRegistry is the single owner of the extension -> active call map.
// It is intentionally separate from the Call Actor: the registry answers
// "is this extension free?" atomically before a call is originated or queued.
type ExtensionRegistry struct {
	mutex       sync.RWMutex
	byExtension map[string]ExtensionBinding
	byLeg       map[string]string
}

func NewExtensionRegistry() *ExtensionRegistry {
	return &ExtensionRegistry{
		byExtension: make(map[string]ExtensionBinding),
		byLeg:       make(map[string]string),
	}
}

// Bind associates an extension with a leg. Re-binding the same call and leg is
// idempotent. A second active call for the same extension is rejected.
func (r *ExtensionRegistry) Bind(binding ExtensionBinding) error {
	binding.Extension = strings.TrimSpace(binding.Extension)
	binding.LegID = strings.TrimSpace(binding.LegID)
	if binding.Extension == "" || binding.LegID == "" || binding.CallKey.ID == "" {
		return ErrInvalidArgument
	}
	if binding.LegIDs == nil {
		binding.LegIDs = make(map[string]struct{}, 1)
	}
	binding.LegIDs[binding.LegID] = struct{}{}

	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.pruneReservationsLocked()

	if existing, ok := r.byExtension[binding.Extension]; ok {
		if existing.Reserved {
			if existing.CallKey.ID != binding.CallKey.ID {
				return ErrExtensionBusy
			}
			// Keep the reservation timestamp as the start of the allocation.
			binding.StartedAt = existing.StartedAt
		} else if existing.CallKey == binding.CallKey {
			// Some endpoints expose the same extension on more than one leg
			// of one call. Track every leg, but keep the first as the anchor.
			if existing.LegIDs == nil {
				existing.LegIDs = make(map[string]struct{}, 1)
				existing.LegIDs[existing.LegID] = struct{}{}
			}
			existing.LegIDs[binding.LegID] = struct{}{}
			if existing.LegID != binding.LegID {
				r.byExtension[binding.Extension] = existing
				r.byLeg[binding.LegID] = binding.Extension
				return nil
			}
			// The binding is refreshed by every call event; keep the original
			// start time and any metadata that a later event omitted.
			binding.StartedAt = existing.StartedAt
			for id := range existing.LegIDs {
				binding.LegIDs[id] = struct{}{}
			}
			if binding.Domain == "" {
				binding.Domain = existing.Domain
			}
			if binding.Peer == "" {
				binding.Peer = existing.Peer
			}
			if binding.Role == "" {
				binding.Role = existing.Role
			}
			if binding.Direction == "" {
				binding.Direction = existing.Direction
			}
		} else {
			return ErrExtensionBusy
		}
	}
	r.byExtension[binding.Extension] = binding
	for id := range binding.LegIDs {
		r.byLeg[id] = binding.Extension
	}
	return nil
}

func (r *ExtensionRegistry) Get(extension string) (ExtensionBinding, bool) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.pruneReservationsLocked()
	binding, ok := r.byExtension[strings.TrimSpace(extension)]
	if ok && binding.LegIDs != nil {
		legs := make(map[string]struct{}, len(binding.LegIDs))
		for legID := range binding.LegIDs {
			legs[legID] = struct{}{}
		}
		binding.LegIDs = legs
	}
	return binding, ok
}

func (r *ExtensionRegistry) Busy(extension string) bool {
	_, ok := r.Get(extension)
	return ok
}

// TryReserve marks an extension busy before the corresponding call exists.
// This closes the check-then-originate race for ACD and outbound originate.
func (r *ExtensionRegistry) TryReserve(extension, callID string) error {
	extension = strings.TrimSpace(extension)
	callID = strings.TrimSpace(callID)
	if extension == "" || callID == "" {
		return ErrInvalidArgument
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	r.pruneReservationsLocked()
	if _, ok := r.byExtension[extension]; ok {
		return ErrExtensionBusy
	}
	r.byExtension[extension] = ExtensionBinding{
		Extension: extension,
		CallKey:   CallKey{ID: callID},
		StartedAt: time.Now(),
		Reserved:  true,
	}
	return nil
}

func (r *ExtensionRegistry) ReleaseReservation(extension, callID string) {
	extension = strings.TrimSpace(extension)
	callID = strings.TrimSpace(callID)
	r.mutex.Lock()
	defer r.mutex.Unlock()
	binding, ok := r.byExtension[extension]
	if ok && binding.Reserved && binding.CallKey.ID == callID {
		delete(r.byExtension, extension)
	}
}

func (r *ExtensionRegistry) pruneReservationsLocked() {
	now := time.Now()
	for extension, binding := range r.byExtension {
		if binding.Reserved && now.Sub(binding.StartedAt) >= extensionReservationTTL {
			delete(r.byExtension, extension)
		}
	}
}

// ReleaseLeg removes the binding for a leg. It is safe to call for legs that
// are not associated with an extension.
func (r *ExtensionRegistry) ReleaseLeg(legID string) {
	legID = strings.TrimSpace(legID)
	if legID == "" {
		return
	}
	r.mutex.Lock()
	defer r.mutex.Unlock()
	extension, ok := r.byLeg[legID]
	if !ok {
		return
	}
	delete(r.byLeg, legID)
	binding, ok := r.byExtension[extension]
	if !ok {
		return
	}
	if binding.LegIDs == nil {
		if binding.LegID == legID {
			delete(r.byExtension, extension)
		}
		return
	}
	delete(binding.LegIDs, legID)
	if len(binding.LegIDs) == 0 {
		delete(r.byExtension, extension)
		return
	}
	if binding.LegID == legID {
		for id := range binding.LegIDs {
			binding.LegID = id
			break
		}
	}
	r.byExtension[extension] = binding
}

// ReleaseCall removes every extension binding for a closed call. It is a
// safety net for missed hangup/destroy events.
func (r *ExtensionRegistry) ReleaseCall(key CallKey) {
	r.mutex.Lock()
	defer r.mutex.Unlock()
	for extension, binding := range r.byExtension {
		if binding.CallKey != key {
			continue
		}
		if binding.LegIDs == nil {
			if r.byLeg[binding.LegID] == extension {
				delete(r.byLeg, binding.LegID)
			}
		} else {
			for legID := range binding.LegIDs {
				if r.byLeg[legID] == extension {
					delete(r.byLeg, legID)
				}
			}
		}
		delete(r.byExtension, extension)
	}
}
