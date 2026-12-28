package store

import (
	"github.com/sjlit/opencc/internal/audit"
	"github.com/sjlit/opencc/internal/calendar"
	"github.com/sjlit/opencc/internal/callerlist"
	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/disposition"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/routing"
)

type (
	CallerList              = callerlist.CallerList
	CallerEntry             = callerlist.CallerEntry
	CallerEntryRecord       = callerlist.CallerEntryRecord
	Calendar                = calendar.Calendar
	DispositionCode         = disposition.DispositionCode
	DispositionCodeFilter   = disposition.DispositionCodeFilter
	AuditLog                = audit.Log
	AuditLogFilter          = audit.Filter
	FlowSummary             = flow.FlowSummary
	FlowVersionInfo         = flow.FlowVersionInfo
	FlowVersion             = flow.FlowVersion
	FlowRelease             = flow.FlowRelease
	FlowListFilter          = flow.FlowListFilter
	UserListFilter          = identity.UserListFilter
	RoleListFilter          = identity.RoleListFilter
	DeviceListFilter        = routing.DeviceListFilter
	TrunkListFilter         = routing.TrunkListFilter
	OutboundRouteListFilter = routing.OutboundRouteListFilter
	InboundRouteListFilter  = routing.InboundRouteListFilter
	QueueListFilter         = queue.QueueListFilter
	GatewayStatus           = configstate.GatewayStatus
	ConfigStatus            = configstate.ConfigStatus
)

const MaxCallerEntries = callerlist.MaxCallerEntries

var (
	ErrCallerListNotFound        = callerlist.ErrCallerListNotFound
	ErrCallerListExists          = callerlist.ErrCallerListExists
	ErrCallerListInvalid         = callerlist.ErrCallerListInvalid
	ErrCallerEntryNotFound       = callerlist.ErrCallerEntryNotFound
	ErrCalendarNotFound          = calendar.ErrCalendarNotFound
	ErrCalendarExists            = calendar.ErrCalendarExists
	ErrCalendarInvalid           = calendar.ErrCalendarInvalid
	ErrDispositionCodeNotFound   = disposition.ErrCodeNotFound
	ErrDispositionCodeExists     = disposition.ErrCodeExists
	ErrDispositionCodeInvalid    = disposition.ErrCodeInvalid
	ErrDispositionNotFound       = disposition.ErrNotFound
	ErrDispositionInvalid        = disposition.ErrInvalid
	ErrFlowExists                = flow.ErrFlowExists
	ErrFlowVersionNotFound       = flow.ErrFlowVersionNotFound
	ErrFlowVersionActionMismatch = flow.ErrFlowVersionActionMismatch
	ErrFlowInvalid               = flow.ErrFlowInvalid
)
