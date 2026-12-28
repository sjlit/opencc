package ivr

import "github.com/sjlit/opencc/internal/flow"

// Flow definition and run observability types live in the pure flow package.
// The IVR runtime keeps aliases so its internal code remains concise.
type (
	Scalar            = flow.Scalar
	Transition        = flow.Transition
	NodeDef           = flow.NodeDef
	VariableDef       = flow.VariableDef
	ExportDef         = flow.ExportDef
	NodePosition      = flow.NodePosition
	FlowLayout        = flow.FlowLayout
	FlowDef           = flow.FlowDef
	Issue             = flow.Issue
	LintResult        = flow.LintResult
	ValidationError   = flow.ValidationError
	RunStatus         = flow.RunStatus
	FlowRun           = flow.FlowRun
	FlowRunStep       = flow.FlowRunStep
	FlowRunStat       = flow.FlowRunStat
	FlowRunStatFilter = flow.FlowRunStatFilter
	FlowRunFilter     = flow.FlowRunFilter
	CatalogLimits     = flow.CatalogLimits
	OutcomeInfo       = flow.OutcomeInfo
	FieldInfo         = flow.FieldInfo
	KindInfo          = flow.KindInfo
	KindCatalog       = flow.KindCatalog
)

const (
	ResultSuccess  = flow.ResultSuccess
	ResultError    = flow.ResultError
	ResultTimeout  = flow.ResultTimeout
	ResultInvalid  = flow.ResultInvalid
	ResultOverflow = flow.ResultOverflow
	ResultNoAnswer = flow.ResultNoAnswer
	ResultBusy     = flow.ResultBusy
	ResultTrue     = flow.ResultTrue
	ResultFalse    = flow.ResultFalse
	ResultHangup   = flow.ResultHangup
	ResultEnded    = flow.ResultEnded
	ResultDigit    = flow.ResultDigit
	ResultReleased = flow.ResultReleased
	ResultOpen     = flow.ResultOpen
	ResultClosed   = flow.ResultClosed

	RunRunning        = flow.RunRunning
	RunHandedOff      = flow.RunHandedOff
	RunCompleted      = flow.RunCompleted
	RunFallbackFailed = flow.RunFallbackFailed
	RunNoRoute        = flow.RunNoRoute
	RunMaxSteps       = flow.RunMaxSteps
	RunCanceled       = flow.RunCanceled
	RunInterrupted    = flow.RunInterrupted
)

var (
	ErrFlowNotFound = flow.ErrFlowNotFound
	ErrRunNotFound  = flow.ErrRunNotFound
)
