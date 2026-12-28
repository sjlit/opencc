package store

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrDispositionCodeNotFound = errors.New("disposition code not found")
	ErrDispositionCodeExists   = errors.New("disposition code already exists")
	ErrDispositionCodeInvalid  = errors.New("disposition code is invalid")
	ErrDispositionNotFound     = errors.New("call disposition not found")
	ErrDispositionInvalid      = errors.New("call disposition is invalid")
)

// dispositionCodePattern keeps codes safe as API and report keys.
var dispositionCodePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// DispositionCode is the API view of one selectable call outcome.
type DispositionCode struct {
	ID          uint64
	Domain      string
	QueueName   string
	Code        string
	Label       string
	RequireNote bool
	Enabled     bool
	Sort        int
	Revision    uint64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CallDisposition is the wrap-up outcome an agent filed for one call.
type CallDisposition struct {
	ID        uint64
	Domain    string
	Node      string
	CallID    string
	UserID    uint64
	QueueName string
	Code      string
	Label     string
	Note      string
	CreatedAt time.Time
	UpdatedAt time.Time
}

type DispositionRepository struct {
	db               *gorm.DB
	annotationOutbox bool
}

func (s *Store) Dispositions() *DispositionRepository {
	return &DispositionRepository{
		db:               s.db,
		annotationOutbox: s.CDRBackendKind() == "clickhouse",
	}
}

// DispositionCodeFilter selects codes for the list and lookup endpoints.
type DispositionCodeFilter struct {
	Domain    string
	QueueName string
	// EnabledOnly drops disabled codes, as the agent workbench needs.
	EnabledOnly bool
}

func (r *DispositionRepository) ListDispositionCodes(ctx context.Context, filter DispositionCodeFilter) ([]DispositionCode, error) {
	query := r.db.WithContext(ctx).Model(&model.DispositionCode{}).Where("domain = ?", normalizeFlowDomain(filter.Domain))
	if filter.QueueName != "" {
		// Codes of the queue itself plus the domain-wide ones.
		query = query.Where("queue_name IN ?", []string{"", filter.QueueName})
	}
	if filter.EnabledOnly {
		query = query.Where("enabled = ?", true)
	}
	var rows []model.DispositionCode
	if err := query.Order("queue_name ASC, sort ASC, id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list disposition codes: %w", err)
	}
	result := make([]DispositionCode, 0, len(rows))
	for _, row := range rows {
		result = append(result, dispositionCodeFromModel(row))
	}
	return result, nil
}

func (r *DispositionRepository) GetDispositionCode(ctx context.Context, domain string, id uint64) (*DispositionCode, error) {
	var row model.DispositionCode
	if err := r.db.WithContext(ctx).Where("domain = ? AND id = ?", normalizeFlowDomain(domain), id).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDispositionCodeNotFound
		}
		return nil, fmt.Errorf("get disposition code %d: %w", id, err)
	}
	code := dispositionCodeFromModel(row)
	return &code, nil
}

func (r *DispositionRepository) CreateDispositionCode(ctx context.Context, code DispositionCode) (*DispositionCode, error) {
	normalized, err := normalizeDispositionCode(code)
	if err != nil {
		return nil, err
	}
	var created DispositionCode
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ensureDispositionQueueExists(tx, normalized.Domain, normalized.QueueName); err != nil {
			return err
		}
		row := model.DispositionCode{
			Domain: normalized.Domain, QueueName: normalized.QueueName, Code: normalized.Code,
			Label: normalized.Label, RequireNote: normalized.RequireNote, Enabled: normalized.Enabled,
			Sort: normalized.Sort, Revision: 1, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateKey(err) {
				return ErrDispositionCodeExists
			}
			if mapped := classifyDomainError(ctx, tx, normalized.Domain, err); mapped != nil {
				return mapped
			}
			return fmt.Errorf("create disposition code: %w", err)
		}
		created = dispositionCodeFromModel(row)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (r *DispositionRepository) UpdateDispositionCode(ctx context.Context, code DispositionCode) error {
	normalized, err := normalizeDispositionCode(code)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.DispositionCode
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("domain = ? AND id = ?", normalized.Domain, normalized.ID).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrDispositionCodeNotFound
			}
			return fmt.Errorf("load disposition code %d: %w", normalized.ID, err)
		}
		if normalized.Revision == 0 || row.Revision != normalized.Revision {
			return ErrRevisionConflict
		}
		if err := ensureDispositionQueueExists(tx, normalized.Domain, normalized.QueueName); err != nil {
			return err
		}
		result := tx.Model(&model.DispositionCode{}).Where("id = ?", row.ID).Updates(map[string]any{
			"queue_name":   normalized.QueueName,
			"code":         normalized.Code,
			"label":        normalized.Label,
			"require_note": normalized.RequireNote,
			"enabled":      normalized.Enabled,
			"sort":         normalized.Sort,
			"revision":     gorm.Expr("revision + 1"),
			"updated_at":   time.Now(),
		})
		if result.Error != nil {
			if isDuplicateKey(result.Error) {
				return ErrDispositionCodeExists
			}
			return fmt.Errorf("update disposition code %d: %w", normalized.ID, result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrRevisionConflict
		}
		return nil
	})
}

func (r *DispositionRepository) DeleteDispositionCode(ctx context.Context, domain string, id uint64) error {
	result := r.db.WithContext(ctx).
		Where("domain = ? AND id = ?", normalizeFlowDomain(domain), id).
		Delete(&model.DispositionCode{})
	if result.Error != nil {
		return fmt.Errorf("delete disposition code %d: %w", id, result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrDispositionCodeNotFound
	}
	return nil
}

// UpsertCallDisposition files the wrap-up outcome of one call. Filing again
// for the same call replaces the previous code and note.
func (r *DispositionRepository) UpsertCallDisposition(ctx context.Context, disposition CallDisposition) (*CallDisposition, error) {
	if disposition.CallID == "" || disposition.Node == "" || disposition.UserID == 0 {
		return nil, fmt.Errorf("%w: call and user are required", ErrDispositionInvalid)
	}
	disposition.Domain = normalizeFlowDomain(disposition.Domain)
	disposition.Code = strings.TrimSpace(disposition.Code)
	disposition.Label = strings.TrimSpace(disposition.Label)
	disposition.Note = strings.TrimSpace(disposition.Note)
	now := time.Now()
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.CallDisposition
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("domain = ? AND node = ? AND call_id = ?", disposition.Domain, disposition.Node, disposition.CallID).
			First(&row).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			row = model.CallDisposition{
				Domain: disposition.Domain, Node: disposition.Node, CallID: disposition.CallID,
				UserID: disposition.UserID, QueueName: disposition.QueueName, Code: disposition.Code,
				Label: disposition.Label, Note: disposition.Note, CreatedAt: now, UpdatedAt: now,
			}
			if err := tx.Create(&row).Error; err != nil {
				return fmt.Errorf("create call disposition: %w", err)
			}
		case err != nil:
			return fmt.Errorf("load call disposition: %w", err)
		default:
			if err := tx.Model(&model.CallDisposition{}).Where("id = ?", row.ID).Updates(map[string]any{
				"user_id": disposition.UserID, "code": disposition.Code, "label": disposition.Label,
				"note": disposition.Note, "updated_at": now,
			}).Error; err != nil {
				return fmt.Errorf("update call disposition: %w", err)
			}
			row.UserID, row.Code, row.Label, row.Note, row.UpdatedAt =
				disposition.UserID, disposition.Code, disposition.Label, disposition.Note, now
		}
		disposition.ID = row.ID
		disposition.CreatedAt = row.CreatedAt
		disposition.UpdatedAt = now
		if r.annotationOutbox {
			if err := enqueueAnnotationOutboxTx(tx, disposition); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &disposition, nil
}

func (r *DispositionRepository) GetCallDisposition(ctx context.Context, domain, node, callID string) (*CallDisposition, error) {
	var row model.CallDisposition
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND node = ? AND call_id = ?", normalizeFlowDomain(domain), node, callID).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrDispositionNotFound
		}
		return nil, fmt.Errorf("get call disposition: %w", err)
	}
	disposition := callDispositionFromModel(row)
	return &disposition, nil
}

// CallRef identifies one call for the disposition lookup helpers.
type CallRef struct {
	Node   string
	CallID string
}

// ListCallDispositions returns the dispositions of the given calls, keyed by
// node and call id. Calls without a disposition are absent from the result.
func (r *DispositionRepository) ListCallDispositions(ctx context.Context, domain string, refs []CallRef) (map[CallRef]CallDisposition, error) {
	result := make(map[CallRef]CallDisposition, len(refs))
	if len(refs) == 0 {
		return result, nil
	}
	ids := make([]string, 0, len(refs))
	wanted := make(map[CallRef]struct{}, len(refs))
	for _, ref := range refs {
		if ref.CallID == "" {
			continue
		}
		ids = append(ids, ref.CallID)
		wanted[ref] = struct{}{}
	}
	if len(ids) == 0 {
		return result, nil
	}
	var rows []model.CallDisposition
	if err := r.db.WithContext(ctx).
		Where("domain = ? AND call_id IN ?", normalizeFlowDomain(domain), ids).
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list call dispositions: %w", err)
	}
	for _, row := range rows {
		ref := CallRef{Node: row.Node, CallID: row.CallID}
		if _, ok := wanted[ref]; !ok {
			continue
		}
		result[ref] = callDispositionFromModel(row)
	}
	return result, nil
}

func normalizeDispositionCode(code DispositionCode) (DispositionCode, error) {
	code.Domain = normalizeFlowDomain(code.Domain)
	code.QueueName = strings.TrimSpace(code.QueueName)
	code.Code = strings.TrimSpace(code.Code)
	code.Label = strings.TrimSpace(code.Label)
	if !dispositionCodePattern.MatchString(code.Code) {
		return DispositionCode{}, fmt.Errorf("%w: code must match %s", ErrDispositionCodeInvalid, dispositionCodePattern.String())
	}
	if code.Label == "" || len(code.Label) > 128 {
		return DispositionCode{}, fmt.Errorf("%w: label is required and must be at most 128 bytes", ErrDispositionCodeInvalid)
	}
	return code, nil
}

// ensureDispositionQueueExists rejects a queue-scoped code whose queue is not
// in the domain. Domain-wide codes (empty queue) need no queue.
func ensureDispositionQueueExists(tx *gorm.DB, domain, queueName string) error {
	if queueName == "" {
		return nil
	}
	var count int64
	if err := tx.Model(&model.Queue{}).Where("domain = ? AND name = ?", domain, queueName).Count(&count).Error; err != nil {
		return fmt.Errorf("check disposition queue: %w", err)
	}
	if count == 0 {
		return acd.ErrQueueNotFound
	}
	return nil
}

func dispositionCodeFromModel(row model.DispositionCode) DispositionCode {
	return DispositionCode{
		ID: row.ID, Domain: row.Domain, QueueName: row.QueueName, Code: row.Code, Label: row.Label,
		RequireNote: row.RequireNote, Enabled: row.Enabled, Sort: row.Sort, Revision: row.Revision,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}

func callDispositionFromModel(row model.CallDisposition) CallDisposition {
	return CallDisposition{
		ID: row.ID, Domain: row.Domain, Node: row.Node, CallID: row.CallID, UserID: row.UserID,
		QueueName: row.QueueName, Code: row.Code, Label: row.Label, Note: row.Note,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
