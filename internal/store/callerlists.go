package store

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/sjlit/opencc/internal/store/model"
)

var (
	ErrCallerListNotFound  = errors.New("caller list not found")
	ErrCallerListExists    = errors.New("caller list already exists")
	ErrCallerListInvalid   = errors.New("caller list is invalid")
	ErrCallerEntryNotFound = errors.New("caller entry not found")
)

const MaxCallerEntries = 50000

var (
	callerListNamePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	callerListKindPattern = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
	callerNumberPattern   = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
)

// CallerList is the API/config view of one named caller list.
type CallerList struct {
	ID          uint64
	Domain      string
	Name        string
	Kind        string
	Description string
	Enabled     bool
	Revision    uint64
	EntryCount  int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// CallerEntry is one number/note pair in a caller list.
type CallerEntry struct {
	Number string
	Note   string
}

// CallerEntryRecord is one entry row with its owning list id for snapshot loading.
type CallerEntryRecord struct {
	ListID uint64
	Number string
	Note   string
}

type CallerListRepository struct {
	db *gorm.DB
}

func (s *Store) CallerLists() *CallerListRepository { return &CallerListRepository{db: s.db} }

func (r *CallerListRepository) ListCallerLists(ctx context.Context, domain string, enabledOnly bool) ([]CallerList, error) {
	query := r.db.WithContext(ctx).Model(&model.CallerList{}).Where("domain = ?", normalizeFlowDomain(domain))
	if enabledOnly {
		query = query.Where("enabled = ?", true)
	}
	var rows []model.CallerList
	if err := query.Order("name ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list caller lists: %w", err)
	}
	counts, err := r.entryCounts(ctx, callerListIDs(rows))
	if err != nil {
		return nil, err
	}
	result := make([]CallerList, 0, len(rows))
	for _, row := range rows {
		item := callerListFromModel(row)
		item.EntryCount = counts[row.ID]
		result = append(result, item)
	}
	return result, nil
}

func (r *CallerListRepository) ListAllCallerLists(ctx context.Context) ([]CallerList, error) {
	var rows []model.CallerList
	if err := r.db.WithContext(ctx).Order("domain ASC, name ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all caller lists: %w", err)
	}
	result := make([]CallerList, 0, len(rows))
	for _, row := range rows {
		result = append(result, callerListFromModel(row))
	}
	return result, nil
}

func (r *CallerListRepository) ListAllCallerEntryRecords(ctx context.Context) ([]CallerEntryRecord, error) {
	var rows []model.CallerEntry
	if err := r.db.WithContext(ctx).Order("list_id ASC, number ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list all caller entries: %w", err)
	}
	result := make([]CallerEntryRecord, 0, len(rows))
	for _, row := range rows {
		result = append(result, CallerEntryRecord{ListID: row.ListID, Number: row.Number, Note: row.Note})
	}
	return result, nil
}

func (r *CallerListRepository) GetCallerList(ctx context.Context, domain, name string) (*CallerList, error) {
	row, err := r.loadCallerListRow(ctx, r.db, domain, name)
	if err != nil {
		return nil, err
	}
	var count int64
	if err := r.db.WithContext(ctx).Model(&model.CallerEntry{}).Where("list_id = ?", row.ID).Count(&count).Error; err != nil {
		return nil, fmt.Errorf("count caller entries: %w", err)
	}
	item := callerListFromModel(*row)
	item.EntryCount = count
	return &item, nil
}

func (r *CallerListRepository) CreateCallerList(ctx context.Context, list CallerList) (*CallerList, error) {
	return r.CreateCallerListWithEntries(ctx, list, nil)
}

// CreateCallerListWithEntries creates the list and its initial entries in one
// transaction. Validation happens before any row is written so an invalid
// entry cannot leave a half-created list behind.
func (r *CallerListRepository) CreateCallerListWithEntries(ctx context.Context, list CallerList, entries []CallerEntry) (*CallerList, error) {
	normalized, err := normalizeCallerList(list)
	if err != nil {
		return nil, err
	}
	normalizedEntries, err := normalizeCallerEntries(entries)
	if err != nil {
		return nil, err
	}
	if len(normalizedEntries) > MaxCallerEntries {
		return nil, fmt.Errorf("%w: at most %d entries per list", ErrCallerListInvalid, MaxCallerEntries)
	}
	now := time.Now()
	var created CallerList
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row := model.CallerList{
			Domain: normalized.Domain, Name: normalized.Name, Kind: normalized.Kind,
			Description: normalized.Description, Enabled: normalized.Enabled,
			Revision: 1, CreatedAt: now, UpdatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			if isDuplicateKey(err) {
				return ErrCallerListExists
			}
			if mapped := classifyDomainError(ctx, tx, normalized.Domain, err); mapped != nil {
				return mapped
			}
			return fmt.Errorf("create caller list: %w", err)
		}
		if len(normalizedEntries) > 0 {
			batch := make([]model.CallerEntry, 0, len(normalizedEntries))
			for _, item := range normalizedEntries {
				batch = append(batch, model.CallerEntry{
					ListID: row.ID, Number: item.Number, Note: item.Note,
					CreatedAt: now, UpdatedAt: now,
				})
			}
			if err := tx.CreateInBatches(&batch, 500).Error; err != nil {
				return fmt.Errorf("create caller entries: %w", err)
			}
		}
		created = callerListFromModel(row)
		created.EntryCount = int64(len(normalizedEntries))
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (r *CallerListRepository) UpdateCallerList(ctx context.Context, list CallerList) error {
	normalized, err := normalizeCallerList(list)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := r.loadCallerListRowForUpdate(ctx, tx, normalized.Domain, normalized.Name)
		if err != nil {
			return err
		}
		if normalized.Revision == 0 || row.Revision != normalized.Revision {
			return ErrRevisionConflict
		}
		return tx.Model(&model.CallerList{}).Where("id = ?", row.ID).Updates(map[string]any{
			"kind":        normalized.Kind,
			"description": normalized.Description,
			"enabled":     normalized.Enabled,
			"revision":    gorm.Expr("revision + 1"),
			"updated_at":  time.Now(),
		}).Error
	})
}

func (r *CallerListRepository) DeleteCallerList(ctx context.Context, domain, name string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := r.loadCallerListRowForUpdate(ctx, tx, domain, name)
		if err != nil {
			return err
		}
		if err := tx.Where("list_id = ?", row.ID).Delete(&model.CallerEntry{}).Error; err != nil {
			return fmt.Errorf("delete caller entries: %w", err)
		}
		if err := tx.Delete(&model.CallerList{}, row.ID).Error; err != nil {
			return fmt.Errorf("delete caller list: %w", err)
		}
		return nil
	})
}

func (r *CallerListRepository) ListCallerEntries(ctx context.Context, domain, name, query string, limit, offset int) ([]CallerEntry, int64, error) {
	row, err := r.loadCallerListRow(ctx, r.db, domain, name)
	if err != nil {
		return nil, 0, err
	}
	build := func() *gorm.DB {
		q := r.db.WithContext(ctx).Model(&model.CallerEntry{}).Where("list_id = ?", row.ID)
		if qtext := strings.TrimSpace(query); qtext != "" {
			q = q.Where(likeClause("number"), LikePattern(qtext))
		}
		return q
	}
	var total int64
	if err := build().Count(&total).Error; err != nil {
		return nil, 0, fmt.Errorf("count caller entries: %w", err)
	}
	limit, offset = NormalizePage(limit, offset)
	var rows []model.CallerEntry
	if err := build().Order("number ASC").Limit(limit).Offset(offset).Find(&rows).Error; err != nil {
		return nil, 0, fmt.Errorf("list caller entries: %w", err)
	}
	result := make([]CallerEntry, 0, len(rows))
	for _, item := range rows {
		result = append(result, CallerEntry{Number: item.Number, Note: item.Note})
	}
	return result, total, nil
}

func (r *CallerListRepository) AllCallerEntries(ctx context.Context, domain, name string) ([]CallerEntry, error) {
	row, err := r.loadCallerListRow(ctx, r.db, domain, name)
	if err != nil {
		return nil, err
	}
	var rows []model.CallerEntry
	if err := r.db.WithContext(ctx).Where("list_id = ?", row.ID).Order("number ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list caller entries: %w", err)
	}
	result := make([]CallerEntry, 0, len(rows))
	for _, item := range rows {
		result = append(result, CallerEntry{Number: item.Number, Note: item.Note})
	}
	return result, nil
}

func (r *CallerListRepository) ReplaceCallerEntries(ctx context.Context, domain, name string, entries []CallerEntry) error {
	normalized, err := normalizeCallerEntries(entries)
	if err != nil {
		return err
	}
	if len(normalized) > MaxCallerEntries {
		return fmt.Errorf("%w: at most %d entries per list", ErrCallerListInvalid, MaxCallerEntries)
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := r.loadCallerListRowForUpdate(ctx, tx, domain, name)
		if err != nil {
			return err
		}
		if err := tx.Where("list_id = ?", row.ID).Delete(&model.CallerEntry{}).Error; err != nil {
			return fmt.Errorf("replace caller entries: %w", err)
		}
		now := time.Now()
		batch := make([]model.CallerEntry, 0, len(normalized))
		for _, item := range normalized {
			batch = append(batch, model.CallerEntry{
				ListID: row.ID, Number: item.Number, Note: item.Note, CreatedAt: now, UpdatedAt: now,
			})
		}
		if len(batch) > 0 {
			if err := tx.CreateInBatches(&batch, 500).Error; err != nil {
				return fmt.Errorf("replace caller entries: %w", err)
			}
		}
		return touchCallerList(tx, row.ID, now)
	})
}

func (r *CallerListRepository) AddCallerEntries(ctx context.Context, domain, name string, entries []CallerEntry) (added int, updated int, err error) {
	normalized, err := normalizeCallerEntries(entries)
	if err != nil {
		return 0, 0, err
	}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := r.loadCallerListRowForUpdate(ctx, tx, domain, name)
		if err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&model.CallerEntry{}).Where("list_id = ?", row.ID).Count(&count).Error; err != nil {
			return err
		}
		existing := make(map[string]struct{}, len(normalized))
		numbers := make([]string, 0, len(normalized))
		for _, item := range normalized {
			numbers = append(numbers, item.Number)
		}
		const lookupBatch = 1000
		for start := 0; start < len(numbers); start += lookupBatch {
			end := min(start+lookupBatch, len(numbers))
			var rows []model.CallerEntry
			if err := tx.Model(&model.CallerEntry{}).Select("number").
				Where("list_id = ? AND number IN ?", row.ID, numbers[start:end]).
				Find(&rows).Error; err != nil {
				return fmt.Errorf("load caller entries: %w", err)
			}
			for _, item := range rows {
				existing[item.Number] = struct{}{}
			}
		}
		newCount := int64(len(normalized) - len(existing))
		if newCount > 0 && count+newCount > MaxCallerEntries {
			return fmt.Errorf("%w: at most %d entries per list", ErrCallerListInvalid, MaxCallerEntries)
		}
		now := time.Now()
		if len(normalized) > 0 {
			batch := make([]model.CallerEntry, 0, len(normalized))
			for _, item := range normalized {
				batch = append(batch, model.CallerEntry{
					ListID: row.ID, Number: item.Number, Note: item.Note,
					CreatedAt: now, UpdatedAt: now,
				})
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "list_id"}, {Name: "number"}},
				DoUpdates: clause.AssignmentColumns([]string{"note", "updated_at"}),
			}).CreateInBatches(&batch, 500).Error; err != nil {
				return fmt.Errorf("upsert caller entries: %w", err)
			}
		}
		added = len(normalized) - len(existing)
		updated = len(existing)
		return touchCallerList(tx, row.ID, now)
	})
	return added, updated, err
}

func (r *CallerListRepository) DeleteCallerEntry(ctx context.Context, domain, name, number string) error {
	number, err := normalizeCallerNumber(number)
	if err != nil {
		return err
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		row, err := r.loadCallerListRowForUpdate(ctx, tx, domain, name)
		if err != nil {
			return err
		}
		result := tx.Where("list_id = ? AND number = ?", row.ID, number).Delete(&model.CallerEntry{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrCallerEntryNotFound
		}
		return touchCallerList(tx, row.ID, time.Now())
	})
}

func touchCallerList(tx *gorm.DB, id uint64, now time.Time) error {
	return tx.Model(&model.CallerList{}).Where("id = ?", id).Updates(map[string]any{
		"revision": gorm.Expr("revision + 1"), "updated_at": now,
	}).Error
}

func (r *CallerListRepository) loadCallerListRow(ctx context.Context, db *gorm.DB, domain, name string) (*model.CallerList, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrCallerListNotFound
	}
	var row model.CallerList
	if err := db.WithContext(ctx).
		Where("domain = ? AND name = ?", normalizeFlowDomain(domain), name).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCallerListNotFound
		}
		return nil, fmt.Errorf("get caller list %s/%s: %w", domain, name, err)
	}
	return &row, nil
}

func (r *CallerListRepository) loadCallerListRowForUpdate(ctx context.Context, db *gorm.DB, domain, name string) (*model.CallerList, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, ErrCallerListNotFound
	}
	var row model.CallerList
	if err := db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("domain = ? AND name = ?", normalizeFlowDomain(domain), name).
		First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrCallerListNotFound
		}
		return nil, fmt.Errorf("get caller list %s/%s: %w", domain, name, err)
	}
	return &row, nil
}

func (r *CallerListRepository) entryCounts(ctx context.Context, ids []uint64) (map[uint64]int64, error) {
	result := make(map[uint64]int64, len(ids))
	if len(ids) == 0 {
		return result, nil
	}
	var rows []struct {
		ListID uint64
		Count  int64
	}
	if err := r.db.WithContext(ctx).Model(&model.CallerEntry{}).
		Select("list_id, COUNT(*) AS count").Where("list_id IN ?", ids).
		Group("list_id").Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("count caller entries: %w", err)
	}
	for _, row := range rows {
		result[row.ListID] = row.Count
	}
	return result, nil
}

func callerListIDs(rows []model.CallerList) []uint64 {
	ids := make([]uint64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func normalizeCallerList(list CallerList) (CallerList, error) {
	list.Domain = normalizeFlowDomain(list.Domain)
	list.Name = strings.TrimSpace(list.Name)
	list.Kind = strings.ToLower(strings.TrimSpace(list.Kind))
	if list.Kind == "" {
		list.Kind = "custom"
	}
	list.Description = strings.TrimSpace(list.Description)
	if !callerListNamePattern.MatchString(list.Name) {
		return CallerList{}, fmt.Errorf("%w: name must match %s", ErrCallerListInvalid, callerListNamePattern.String())
	}
	if !callerListKindPattern.MatchString(list.Kind) {
		return CallerList{}, fmt.Errorf("%w: kind must match %s", ErrCallerListInvalid, callerListKindPattern.String())
	}
	if len(list.Description) > 255 {
		return CallerList{}, fmt.Errorf("%w: description must be at most 255 bytes", ErrCallerListInvalid)
	}
	return list, nil
}

func normalizeCallerEntry(entry CallerEntry) (CallerEntry, error) {
	number, err := normalizeCallerNumber(entry.Number)
	if err != nil {
		return CallerEntry{}, err
	}
	note := strings.TrimSpace(entry.Note)
	if len(note) > 255 {
		return CallerEntry{}, fmt.Errorf("%w: note must be at most 255 bytes", ErrCallerListInvalid)
	}
	return CallerEntry{Number: number, Note: note}, nil
}

func normalizeCallerNumber(raw string) (string, error) {
	number := strings.TrimSpace(raw)
	if !callerNumberPattern.MatchString(number) {
		return "", fmt.Errorf("%w: number %q must match %s", ErrCallerListInvalid, raw, callerNumberPattern.String())
	}
	return number, nil
}

func normalizeCallerEntries(entries []CallerEntry) ([]CallerEntry, error) {
	result := make([]CallerEntry, 0, len(entries))
	index := make(map[string]int, len(entries))
	for _, entry := range entries {
		normalized, err := normalizeCallerEntry(entry)
		if err != nil {
			return nil, err
		}
		if at, exists := index[normalized.Number]; exists {
			result[at] = normalized
			continue
		}
		index[normalized.Number] = len(result)
		result = append(result, normalized)
	}
	return result, nil
}

// ParseCallerEntriesCSV parses a UTF-8 CSV with optional header number,note.
// Blank lines are skipped and duplicate numbers keep the last row.
func ParseCallerEntriesCSV(text string) ([]CallerEntry, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	reader := csv.NewReader(strings.NewReader(text))
	reader.TrimLeadingSpace = true
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("%w: invalid CSV: %v", ErrCallerListInvalid, err)
	}
	if len(rows) == 0 {
		return []CallerEntry{}, nil
	}
	start := 0
	first := rows[0]
	if len(first) > 0 && strings.EqualFold(strings.TrimSpace(first[0]), "number") {
		start = 1
	}
	entries := make([]CallerEntry, 0, len(rows)-start)
	for i := start; i < len(rows); i++ {
		row := rows[i]
		if len(row) == 0 || strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		if len(row) > 2 {
			return nil, fmt.Errorf("%w: line %d has more than 2 columns", ErrCallerListInvalid, i+1)
		}
		entry := CallerEntry{Number: row[0]}
		if len(row) == 2 {
			entry.Note = row[1]
		}
		normalized, err := normalizeCallerEntry(entry)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		entries = append(entries, normalized)
	}
	if len(entries) > MaxCallerEntries {
		return nil, fmt.Errorf("%w: at most %d entries per list", ErrCallerListInvalid, MaxCallerEntries)
	}
	return entries, nil
}

// CallerEntriesCSV renders entries as number,note CSV.
func CallerEntriesCSV(entries []CallerEntry) string {
	var buf bytes.Buffer
	writer := csv.NewWriter(&buf)
	_ = writer.Write([]string{"number", "note"})
	for _, entry := range entries {
		_ = writer.Write([]string{entry.Number, entry.Note})
	}
	writer.Flush()
	return buf.String()
}

func callerListFromModel(row model.CallerList) CallerList {
	return CallerList{
		ID: row.ID, Domain: row.Domain, Name: row.Name, Kind: row.Kind,
		Description: row.Description, Enabled: row.Enabled, Revision: row.Revision,
		CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt,
	}
}
