package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/queue"
	"github.com/sjlit/opencc/internal/store/model"
)

type QueueRepository struct {
	db *gorm.DB
}

func (s *Store) Queues() *QueueRepository {
	return &QueueRepository{db: s.db}
}

func (r *QueueRepository) LoadQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error) {
	var row model.Queue
	err := r.db.WithContext(ctx).
		Preload("Members", func(db *gorm.DB) *gorm.DB {
			return db.Order("penalty, user_id")
		}).
		Where("domain = ? AND name = ?", domain, name).
		First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, queue.ErrQueueNotFound
		}
		return nil, fmt.Errorf("load queue %s/%s: %w", domain, name, err)
	}
	def := queueFromModel(row)
	if err := queue.NormalizeQueueDefinition(&def); err != nil {
		return nil, err
	}
	return &def, nil
}

func (r *QueueRepository) ListQueues(ctx context.Context, domain string) ([]queue.QueueDefinition, error) {
	var rows []model.Queue
	if err := r.db.WithContext(ctx).
		Preload("Members", func(db *gorm.DB) *gorm.DB {
			return db.Order("penalty, user_id")
		}).
		Where("domain = ?", domain).
		Order("name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list queues %s: %w", domain, err)
	}
	return queuesFromModels(rows)
}

func (r *QueueRepository) ListQueuesPage(ctx context.Context, filter QueueListFilter) ([]queue.QueueDefinition, int64, error) {
	domain := normalizeFlowDomain(filter.Domain)
	build := func() *gorm.DB {
		query := r.db.WithContext(ctx).Model(&model.Queue{}).Where("domain = ?", domain)
		if q := strings.TrimSpace(filter.Query); q != "" {
			query = query.Where(likeClause("name"), LikePattern(q))
		}
		if filter.Enabled != nil {
			query = query.Where("enabled = ?", *filter.Enabled)
		}
		return query
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count queues %s: %w", domain, err)
	}
	limit, offset := NormalizePage(filter.Limit, filter.Offset)
	var rows []model.Queue
	if err := build().Preload("Members", func(db *gorm.DB) *gorm.DB {
		return db.Order("penalty, user_id")
	}).Order("name ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list queues %s: %w", domain, err)
	}
	items, err := queuesFromModels(rows)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *QueueRepository) ListAllQueues(ctx context.Context) ([]queue.QueueDefinition, error) {
	var rows []model.Queue
	if err := r.db.WithContext(ctx).
		Preload("Members", func(db *gorm.DB) *gorm.DB {
			return db.Order("penalty, user_id")
		}).
		Order("domain, name").
		Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all queues: %w", err)
	}
	return queuesFromModels(rows)
}

func (r *QueueRepository) CreateQueue(ctx context.Context, def queue.QueueDefinition) error {
	if err := queue.NormalizeQueueDefinition(&def); err != nil {
		return err
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := newQueueModel(def)
		var createErr error
		_ = tx.Transaction(func(sp *gorm.DB) error {
			createErr = sp.Omit("Members").Create(&row).Error
			return createErr
		})
		if createErr != nil {
			if isDuplicateKey(createErr) {
				return queue.ErrQueueExists
			}
			if mapped := classifyDomainError(ctx, tx, def.Domain, createErr); mapped != nil {
				return mapped
			}
			return fmt.Errorf("create queue %s/%s: %w", def.Domain, def.Name, createErr)
		}
		if err := insertMembers(ctx, tx, def.Domain, row.ID, def.Members); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (r *QueueRepository) UpdateQueue(ctx context.Context, def queue.QueueDefinition) error {
	if err := queue.NormalizeQueueDefinition(&def); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Queue
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "revision").
			Where("domain = ? AND name = ?", def.Domain, def.Name).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return queue.ErrQueueNotFound
			}
			return err
		}
		query := tx.Model(&model.Queue{}).Where("id = ?", row.ID)
		if def.Revision > 0 {
			query = query.Where("revision = ?", def.Revision)
		}
		result := query.Updates(map[string]any{
			"strategy":                     string(def.Strategy),
			"max_wait_seconds":             seconds(def.MaxWait),
			"ring_timeout_seconds":         seconds(def.RingTimeout),
			"retry_delay_seconds":          seconds(def.RetryDelay),
			"wrap_up_seconds":              seconds(def.WrapUp),
			"max_waiting_calls":            def.MaxWaitingCalls,
			"service_level_target_seconds": seconds(def.ServiceLevelTarget),
			"moh":                          def.MOH,
			"tts_engine":                   def.TTSEngine,
			"tts_voice":                    def.TTSVoice,
			"announce_interval_seconds":    seconds(def.AnnounceInterval),
			"announce_template":            def.AnnounceTemplate,
			"disposition_required":         def.DispositionRequired,
			"enabled":                      def.Enabled,
			"revision":                     gorm.Expr("revision + 1"),
		})
		if result.Error != nil {
			if mapped := classifyDomainError(ctx, tx, def.Domain, result.Error); mapped != nil {
				return mapped
			}
			return fmt.Errorf("update queue %s/%s: %w", def.Domain, def.Name, result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrRevisionConflict
		}
		if err := tx.Where("queue_id = ?", row.ID).Delete(&model.QueueMember{}).Error; err != nil {
			return err
		}
		return insertMembers(ctx, tx, def.Domain, row.ID, def.Members)
	})
}

func (r *QueueRepository) ReplaceMembers(ctx context.Context, domain, name string, members []queue.QueueMember, expectedRevision uint64) error {
	normalized := queue.QueueDefinition{Domain: domain, Name: name, Members: members, Enabled: true}
	if err := queue.NormalizeQueueDefinition(&normalized); err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Queue
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Select("id", "revision").
			Where("domain = ? AND name = ?", domain, name).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return queue.ErrQueueNotFound
			}
			return err
		}
		if expectedRevision > 0 && row.Revision != expectedRevision {
			return ErrRevisionConflict
		}
		if err := tx.Where("queue_id = ?", row.ID).Delete(&model.QueueMember{}).Error; err != nil {
			return err
		}
		if err := insertMembers(ctx, tx, domain, row.ID, normalized.Members); err != nil {
			return err
		}
		if err := tx.Model(&model.Queue{}).Where("id = ?", row.ID).
			Updates(map[string]any{
				"revision": gorm.Expr("revision + 1"),
			}).Error; err != nil {
			return err
		}
		return nil
	})
}

func (r *QueueRepository) DeleteQueue(ctx context.Context, domain, name string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row model.Queue
		if err := tx.Select("id").
			Where("domain = ? AND name = ?", domain, name).
			First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return queue.ErrQueueNotFound
			}
			return err
		}
		// queue_members.queue_id has ON DELETE CASCADE.
		if err := tx.Where("id = ?", row.ID).Delete(&model.Queue{}).Error; err != nil {
			return err
		}
		return nil
	})
}

func insertMembers(ctx context.Context, tx *gorm.DB, domain string, queueID uint64, members []queue.QueueMember) error {
	if len(members) == 0 {
		return nil
	}
	rows := make([]model.QueueMember, 0, len(members))
	for _, member := range members {
		rows = append(rows, model.QueueMember{
			Domain:  normalizeFlowDomain(domain),
			QueueID: queueID,
			UserID:  member.UserID,
			Penalty: member.Penalty,
			Enabled: member.Enabled,
		})
	}
	if err := tx.WithContext(ctx).Create(&rows).Error; err != nil {
		if isForeignKeyViolation(err) {
			return fmt.Errorf("%w: %w", ErrQueueMemberInvalid, err)
		}
		return fmt.Errorf("insert queue members: %w", err)
	}
	return nil
}

func seconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d / time.Second)
}

func queueFromModel(row model.Queue) queue.QueueDefinition {
	def := queue.QueueDefinition{
		Domain:              row.Domain,
		Name:                row.Name,
		Revision:            row.Revision,
		Strategy:            queue.Strategy(row.Strategy),
		MaxWait:             time.Duration(row.MaxWaitSeconds) * time.Second,
		RingTimeout:         time.Duration(row.RingTimeoutSeconds) * time.Second,
		RetryDelay:          time.Duration(row.RetryDelaySeconds) * time.Second,
		WrapUp:              time.Duration(row.WrapUpSeconds) * time.Second,
		MaxWaitingCalls:     row.MaxWaitingCalls,
		ServiceLevelTarget:  time.Duration(row.ServiceLevelTargetSeconds) * time.Second,
		MOH:                 row.MOH,
		TTSEngine:           row.TTSEngine,
		TTSVoice:            row.TTSVoice,
		AnnounceTemplate:    row.AnnounceTemplate,
		AnnounceInterval:    time.Duration(row.AnnounceIntervalSeconds) * time.Second,
		DispositionRequired: row.DispositionRequired,
		Enabled:             row.Enabled,
		Members:             queueMembersFromModels(row.Members),
	}
	return def
}

func queuesFromModels(rows []model.Queue) ([]queue.QueueDefinition, error) {
	result := make([]queue.QueueDefinition, 0, len(rows))
	for _, row := range rows {
		def := queueFromModel(row)
		if err := queue.NormalizeQueueDefinition(&def); err != nil {
			return nil, err
		}
		result = append(result, def)
	}
	return result, nil
}

func queueMembersFromModels(rows []model.QueueMember) []queue.QueueMember {
	members := make([]queue.QueueMember, 0, len(rows))
	for _, row := range rows {
		members = append(members, queue.QueueMember{
			UserID:  row.UserID,
			Penalty: row.Penalty,
			Enabled: row.Enabled,
		})
	}
	return members
}

func newQueueModel(def queue.QueueDefinition) model.Queue {
	return model.Queue{
		Domain:                    def.Domain,
		Name:                      def.Name,
		Strategy:                  string(def.Strategy),
		MaxWaitSeconds:            seconds(def.MaxWait),
		RingTimeoutSeconds:        seconds(def.RingTimeout),
		RetryDelaySeconds:         seconds(def.RetryDelay),
		WrapUpSeconds:             seconds(def.WrapUp),
		MaxWaitingCalls:           def.MaxWaitingCalls,
		ServiceLevelTargetSeconds: seconds(def.ServiceLevelTarget),
		MOH:                       def.MOH,
		TTSEngine:                 def.TTSEngine,
		TTSVoice:                  def.TTSVoice,
		AnnounceIntervalSeconds:   seconds(def.AnnounceInterval),
		AnnounceTemplate:          def.AnnounceTemplate,
		DispositionRequired:       def.DispositionRequired,
		Enabled:                   def.Enabled,
		Revision:                  1,
	}
}
