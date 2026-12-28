package sqlstore

import (
	"strings"
	"time"

	"gorm.io/gorm"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/timebase"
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

func nullableString(value string) *string {
	if value == "" {
		return nil
	}
	copy := value
	return &copy
}

func timePtr(value time.Time) *time.Time {
	if value.IsZero() {
		return nil
	}
	copy := timebase.In(value)
	return &copy
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func derefTime(value *time.Time) time.Time {
	if value == nil || value.IsZero() {
		return time.Time{}
	}
	return timebase.In(*value)
}

type nodeCallPair struct {
	Node   string
	CallID string
}

func nodeCallPairQuery(tx *gorm.DB, pairs []nodeCallPair) *gorm.DB {
	if len(pairs) == 0 {
		return tx.Where("1 = 0")
	}
	parts := make([]string, 0, len(pairs))
	args := make([]any, 0, len(pairs)*2)
	for _, pair := range pairs {
		parts = append(parts, "(node = ? AND call_id = ?)")
		args = append(args, pair.Node, pair.CallID)
	}
	return tx.Where(strings.Join(parts, " OR "), args...)
}
