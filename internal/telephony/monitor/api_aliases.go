package monitor

import "github.com/sjlit/opencc/internal/telephony/api"

type (
	MonitorMode    = api.MonitorMode
	WhisperTarget  = api.WhisperTarget
	MonitorRequest = api.MonitorRequest
	MonitorState   = api.MonitorState
)

const (
	MonitorListen       = api.MonitorListen
	MonitorWhisper      = api.MonitorWhisper
	MonitorBarge        = api.MonitorBarge
	WhisperTargetTarget = api.WhisperTargetTarget
	WhisperTargetPeer   = api.WhisperTargetPeer
)

var (
	ErrMonitorUnavailable      = api.ErrMonitorUnavailable
	ErrMonitorNotFound         = api.ErrMonitorNotFound
	ErrMonitorNotActive        = api.ErrMonitorNotActive
	ErrMonitorAlreadyActive    = api.ErrMonitorAlreadyActive
	ErrMonitorTargetNotFound   = api.ErrMonitorTargetNotFound
	ErrMonitorTargetAmbiguous  = api.ErrMonitorTargetAmbiguous
	ErrMonitorTargetNotActive  = api.ErrMonitorTargetNotActive
	ErrMonitorTargetNotBridged = api.ErrMonitorTargetNotBridged
	ErrMonitorTargetHeld       = api.ErrMonitorTargetHeld
	ErrMonitorSupervisorBusy   = api.ErrMonitorSupervisorBusy
	ErrMonitorSupervisorTarget = api.ErrMonitorSupervisorTarget
	ErrMonitorCrossNode        = api.ErrMonitorCrossNode
	ErrMonitorDTMFDisabled     = api.ErrMonitorDTMFDisabled
)
