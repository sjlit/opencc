package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
)

func enqueueAnnotationOutboxTx(tx *gorm.DB, disposition CallDisposition) error {
	payload, err := json.Marshal(disposition)
	if err != nil {
		return fmt.Errorf("encode cdr annotation outbox: %w", err)
	}
	revision := uint64(disposition.UpdatedAt.UnixNano())
	if revision == 0 {
		revision = 1
	}
	row := model.CDRAnnotationOutbox{
		Domain:    normalizeFlowDomain(disposition.Domain),
		Node:      disposition.Node,
		CallID:    disposition.CallID,
		Revision:  revision,
		Payload:   string(payload),
		UpdatedAt: disposition.UpdatedAt,
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "domain"}, {Name: "node"}, {Name: "call_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"revision", "payload", "updated_at"}),
	}).Create(&row).Error; err != nil {
		return fmt.Errorf("enqueue cdr annotation outbox: %w", err)
	}
	return nil
}

// AnnotationOutboxItem is one pending disposition projection.
type AnnotationOutboxItem struct {
	Disposition CallDisposition
	Revision    uint64
}

func (s *Store) ListAnnotationOutbox(ctx context.Context, limit int) ([]AnnotationOutboxItem, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("store is not open")
	}
	if limit <= 0 {
		limit = 200
	}
	var rows []model.CDRAnnotationOutbox
	if err := s.db.WithContext(ctx).Order("updated_at").Limit(limit).Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list cdr annotation outbox: %w", err)
	}
	result := make([]AnnotationOutboxItem, 0, len(rows))
	for _, row := range rows {
		var disposition CallDisposition
		if err := json.Unmarshal([]byte(row.Payload), &disposition); err != nil {
			return nil, fmt.Errorf("decode cdr annotation outbox %s/%s/%s: %w", row.Domain, row.Node, row.CallID, err)
		}
		result = append(result, AnnotationOutboxItem{Disposition: disposition, Revision: row.Revision})
	}
	return result, nil
}

// DeleteAnnotationOutbox removes a delivered item only when its revision still
// matches the revision that was dispatched.
func (s *Store) DeleteAnnotationOutbox(ctx context.Context, item AnnotationOutboxItem) error {
	if s == nil || s.db == nil {
		return nil
	}
	disposition := item.Disposition
	if err := s.db.WithContext(ctx).
		Where("domain = ? AND node = ? AND call_id = ? AND revision = ?",
			normalizeFlowDomain(disposition.Domain), disposition.Node, disposition.CallID, item.Revision).
		Delete(&model.CDRAnnotationOutbox{}).Error; err != nil {
		return fmt.Errorf("delete cdr annotation outbox: %w", err)
	}
	return nil
}

// AnnotationSyncStore is the subset needed by the background dispatcher.
type AnnotationSyncStore interface {
	ListAnnotationOutbox(ctx context.Context, limit int) ([]AnnotationOutboxItem, error)
	DeleteAnnotationOutbox(ctx context.Context, item AnnotationOutboxItem) error
}

type annotationArchive interface {
	UpsertCallAnnotation(ctx context.Context, disposition CallDisposition) error
}

var _ = time.Time{}
