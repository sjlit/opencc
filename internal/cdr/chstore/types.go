package chstore

import (
	"time"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

type (
	CDRCallFilter             = cdrquery.CDRCallFilter
	CDRCall                   = cdrquery.CDRCall
	CDRLeg                    = cdrquery.CDRLeg
	CDRQueueAttemptFilter     = cdrquery.CDRQueueAttemptFilter
	CDRQueueAttempt           = cdrquery.CDRQueueAttempt
	CDRFlow                   = cdrquery.CDRFlow
	CDRCallDetail             = cdrquery.CDRCallDetail
	CallDisposition           = cdrquery.CallDisposition
	CDRCallRollupAggregate    = cdrquery.CallRollupAggregate
	CDRQueueRollupAggregate   = cdrquery.QueueRollupAggregate
	CDRAgentActivityAggregate = cdrquery.AgentActivityAggregate
)

const (
	defaultCDRPageSize     = cdrquery.DefaultCDRPageSize
	maxCDRPageSize         = cdrquery.MaxCDRPageSize
	defaultMaxCallLookback = 24 * time.Hour
)

var (
	ErrCDRNotFound  = cdrquery.ErrCDRNotFound
	ErrCDRAmbiguous = cdrquery.ErrCDRAmbiguous
)

func normalizeFlowDomain(domain string) string {
	return tenantdomain.Normalize(domain)
}
