package store

import cdrquery "github.com/sjlit/opencc/internal/cdr/query"

var (
	ErrCDRNotFound  = cdrquery.ErrCDRNotFound
	ErrCDRAmbiguous = cdrquery.ErrCDRAmbiguous
)

const (
	defaultCDRPageSize = cdrquery.DefaultCDRPageSize
	maxCDRPageSize     = cdrquery.MaxCDRPageSize
)

// Query and annotation models live in the pure cdr/query package; aliases keep
// existing store-facing callers compiling while adapters are being moved.
type (
	CDRCallFilter         = cdrquery.CDRCallFilter
	CDRCall               = cdrquery.CDRCall
	CDRLeg                = cdrquery.CDRLeg
	CDRQueueAttemptFilter = cdrquery.CDRQueueAttemptFilter
	CDRQueueAttempt       = cdrquery.CDRQueueAttempt
	CDRFlow               = cdrquery.CDRFlow
	CDRCallDetail         = cdrquery.CDRCallDetail
	CallDisposition       = cdrquery.CallDisposition
	AnnotationOutboxItem  = cdrquery.AnnotationOutboxItem
)
