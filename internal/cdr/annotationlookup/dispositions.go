// Package annotationlookup attaches primary-database call dispositions to
// CDR query results for backends that do not join the disposition table inside
// the fact store.
package annotationlookup

import (
	"context"
	"fmt"

	"gorm.io/gorm"

	cdrquery "github.com/sjlit/opencc/internal/cdr/query"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/store/model"
)

type callRef struct {
	node   string
	callID string
}

// PopulateDispositions loads wrap-up dispositions for calls from the primary
// database and attaches them in place.
func PopulateDispositions(ctx context.Context, db *gorm.DB, domain string, calls []cdrquery.CDRCall) error {
	if len(calls) == 0 || db == nil {
		return nil
	}
	ids := make([]string, 0, len(calls))
	seen := make(map[callRef]struct{}, len(calls))
	wanted := make(map[callRef]struct{}, len(calls))
	for _, call := range calls {
		ref := callRef{node: call.Node, callID: call.CallID}
		wanted[ref] = struct{}{}
		if _, ok := seen[ref]; ok {
			continue
		}
		seen[ref] = struct{}{}
		ids = append(ids, call.CallID)
	}
	var rows []model.CallDisposition
	if err := db.WithContext(ctx).
		Where("domain = ? AND call_id IN ?", tenantdomain.Normalize(domain), ids).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("list call dispositions: %w", err)
	}
	byRef := make(map[callRef]cdrquery.CallDisposition, len(rows))
	for _, row := range rows {
		ref := callRef{node: row.Node, callID: row.CallID}
		if _, ok := wanted[ref]; !ok {
			continue
		}
		byRef[ref] = cdrquery.CallDisposition{
			ID: row.ID, Domain: row.Domain, Node: row.Node, CallID: row.CallID,
			UserID: row.UserID, QueueName: row.QueueName, Code: row.Code,
			Label: row.Label, Note: row.Note, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
		}
	}
	for i := range calls {
		if disposition, ok := byRef[callRef{node: calls[i].Node, callID: calls[i].CallID}]; ok {
			value := disposition
			calls[i].Disposition = &value
		}
	}
	return nil
}
