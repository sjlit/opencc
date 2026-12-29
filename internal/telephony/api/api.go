// Package api contains the pure request/response DTOs, constants and errors
// shared by telephony control and monitor implementations and transport
// adapters. It must not import runtime or control implementations.
package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/telephony/registry"
	"github.com/sjlit/opencc/internal/telephony/types"
)

type OriginateRequest struct {
	Domain         string
	Node           string
	Endpoint       string
	DeviceNumber   string
	UserID         uint64
	LegRole        string
	CallerIDNumber string
	Timeout        int
	Vars           map[string]string
}

type OriginateResult struct {
	Domain string
	Node   string
	CallID string
	JobID  string
}

type DeviceResult struct {
	DeviceNumber string `json:"device_number"`
	UserID       uint64 `json:"user_id,omitempty"`
	Domain       string `json:"domain,omitempty"`
	CallID       string `json:"call_id,omitempty"`
	Node         string `json:"node,omitempty"`
	ConnectID    string `json:"connect_id,omitempty"`
}

type TransferRequest struct {
	Target       string
	TargetDomain string
	Context      string
	TransferMode string
	SourceLegID  string
}

type TransferResult struct {
	CallID       string
	Node         string
	SourceLegID  string
	AnchorLegID  string
	ReplaceLegID string
	TargetLegID  string
	ConnectID    string
}

type DTMFRequest struct {
	Digits     string
	DurationMS int
	Target     string
}

const (
	DTMFTargetPeer = "peer"
	DTMFTargetSelf = "self"
)

// CallService is the write-side call control API.
type CallService interface {
	Originate(ctx context.Context, req OriginateRequest) (OriginateResult, error)
	Hangup(ctx context.Context, key types.CallKey, cause string) error
	Transfer(ctx context.Context, key types.CallKey, req TransferRequest) (TransferResult, error)
	HoldLeg(ctx context.Context, key types.CallKey, legID string) error
	UnholdLeg(ctx context.Context, key types.CallKey, legID string) error
	MuteLeg(ctx context.Context, key types.CallKey, legID string) error
	UnmuteLeg(ctx context.Context, key types.CallKey, legID string) error
	SendDTMFLeg(ctx context.Context, key types.CallKey, legID string, req DTMFRequest) error
}

// DeviceService is the device-centric control surface.
type DeviceService interface {
	Device(ctx context.Context, domain, number string) (registry.DeviceInfo, error)
	Agents(ctx context.Context, domain string) ([]registry.AgentView, error)
	AgentLogin(ctx context.Context, domain string, userID uint64, deviceNumber string) (registry.AgentView, error)
	AgentLogout(ctx context.Context, domain string, userID uint64) (registry.AgentView, error)
	AgentPause(ctx context.Context, domain string, userID uint64, reason string) (registry.AgentView, error)
	AgentResume(ctx context.Context, domain string, userID uint64) (registry.AgentView, error)
	AgentFinishWrapUp(ctx context.Context, domain string, userID uint64) (registry.AgentView, error)
	AnswerDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	HangupDevice(ctx context.Context, domain, number, cause string) (DeviceResult, error)
	HangupDeviceLeg(ctx context.Context, domain, number, cause string) (DeviceResult, error)
	TransferDevice(ctx context.Context, domain, number string, req TransferRequest) (DeviceResult, error)
	HoldDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	UnholdDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	MuteDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	UnmuteDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	SendDTMFDevice(ctx context.Context, domain, number string, req DTMFRequest) (DeviceResult, error)
	StartConsult(ctx context.Context, domain, number string, req ConsultRequest) (ConsultView, error)
	CompleteConsult(ctx context.Context, domain, number string) (ConsultView, error)
	CancelConsult(ctx context.Context, domain, number string) (ConsultView, error)
	GetConsult(ctx context.Context, domain, number string) (*ConsultView, error)
	ReleaseDevice(ctx context.Context, domain, number string) (DeviceResult, error)
}

// ConsultState is the lifecycle state of an agent consult.
type ConsultState string

const (
	ConsultRinging    ConsultState = "ringing"
	ConsultTalking    ConsultState = "talking"
	ConsultCompleting ConsultState = "completing"
	ConsultCanceling  ConsultState = "canceling"
)

type ConsultRequest struct {
	Target       string
	TargetDomain string
	Timeout      time.Duration
}

type ConsultStartRequest struct {
	CallKey       types.CallKey
	Domain        string
	UserID        uint64
	DeviceNumber  string
	AgentLegID    string
	CustomerLegID string
	Target        string
	TargetDomain  string
	Timeout       time.Duration
}

type ConsultView struct {
	Domain             string       `json:"domain"`
	UserID             uint64       `json:"user_id,omitempty"`
	DeviceNumber       string       `json:"device_number,omitempty"`
	CallID             string       `json:"call_id"`
	Node               string       `json:"node"`
	AgentLegID         string       `json:"agent_leg_id,omitempty"`
	CustomerLegID      string       `json:"customer_leg_id,omitempty"`
	TargetDeviceNumber string       `json:"target_device_number"`
	TargetLegID        string       `json:"target_leg_id,omitempty"`
	ConnectID          string       `json:"connect_id,omitempty"`
	State              ConsultState `json:"state"`
	StartedAt          time.Time    `json:"started_at"`
	LastError          string       `json:"last_error,omitempty"`
}

type MonitorMode string

const (
	MonitorListen  MonitorMode = "listen"
	MonitorWhisper MonitorMode = "whisper"
	MonitorBarge   MonitorMode = "barge"
)

type WhisperTarget string

const (
	WhisperTargetTarget WhisperTarget = "target"
	WhisperTargetPeer   WhisperTarget = "peer"
)

type MonitorRequest struct {
	Domain                 string
	SupervisorDeviceNumber string
	TargetCallID           string
	TargetDeviceNumber     string
	Node                   string
	Mode                   MonitorMode
	WhisperTo              WhisperTarget
	DTMFControl            bool
	Timeout                time.Duration
}

type MonitorState struct {
	ID                     string        `json:"id"`
	Domain                 string        `json:"domain"`
	Node                   string        `json:"node"`
	SupervisorDeviceNumber string        `json:"supervisor_device_number"`
	SupervisorLegID        string        `json:"supervisor_leg_id,omitempty"`
	TargetCallID           string        `json:"target_call_id"`
	TargetDeviceNumber     string        `json:"target_device_number,omitempty"`
	TargetLegID            string        `json:"target_leg_id"`
	Mode                   MonitorMode   `json:"mode"`
	WhisperTo              WhisperTarget `json:"whisper_side,omitempty"`
	DTMFControl            bool          `json:"dtmf_control"`
	State                  string        `json:"state"`
	JobID                  string        `json:"job_id,omitempty"`
	RequestedAt            time.Time     `json:"requested_at"`
	AnsweredAt             *time.Time    `json:"answered_at,omitempty"`
	EndedAt                *time.Time    `json:"ended_at,omitempty"`
	EndReason              string        `json:"end_reason,omitempty"`
	Error                  string        `json:"error,omitempty"`
}

var (
	ErrConnectUnavailable    = errors.New("connect manager is not available")
	ErrConnectBusy           = errors.New("connect already in progress")
	ErrConnectTimeout        = errors.New("connect timeout")
	ErrConnectFailed         = errors.New("connect failed")
	ErrConnectCanceled       = errors.New("connect canceled")
	ErrConnectTargetNoAnswer = errors.New("connect target did not answer")
	ErrConnectTargetBusy     = errors.New("connect target is busy")

	ErrConsultUnavailable   = errors.New("consult manager is not available")
	ErrConsultAlreadyActive = errors.New("consult already in progress")
	ErrConsultNotActive     = errors.New("no consult in progress")
	ErrConsultNotAnswered   = errors.New("consult target has not answered")
	ErrConsultBusy          = errors.New("consult is completing or canceling")
	ErrConsultFailed        = errors.New("consult failed")

	ErrReleaseUnsupported = errors.New("flow does not support releasing the agent")
	ErrReleaseLimit       = errors.New("release limit reached")

	ErrMonitorUnavailable      = errors.New("monitor manager is unavailable")
	ErrMonitorNotFound         = errors.New("monitor not found")
	ErrMonitorNotActive        = errors.New("monitor is not active")
	ErrMonitorAlreadyActive    = errors.New("target call already has a monitor")
	ErrMonitorTargetNotFound   = errors.New("monitor target not found")
	ErrMonitorTargetAmbiguous  = errors.New("monitor target exists on multiple nodes; specify node")
	ErrMonitorTargetNotActive  = errors.New("monitor target has no active call")
	ErrMonitorTargetNotBridged = errors.New("monitor target call is not bridged")
	ErrMonitorTargetHeld       = errors.New("monitor target call is held")
	ErrMonitorSupervisorBusy   = errors.New("supervisor is busy")
	ErrMonitorSupervisorTarget = errors.New("supervisor is the monitored target")
	ErrMonitorCrossNode        = errors.New("target node is not allowed for this domain")
	ErrMonitorDTMFDisabled     = errors.New("dtmf monitor control is disabled")
)

// IsReservedVar reports whether key belongs to the service-owned metadata
// namespace. cc_var_* is the user flow export namespace and remains allowed.
func IsReservedVar(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(lower, "cc_") && !strings.HasPrefix(lower, "cc_var_")
}
