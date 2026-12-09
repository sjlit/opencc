package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/sjlit/opencc/internal/acd"
)

type QueueRepository struct {
	db *sql.DB
}

func (s *Store) Queues() *QueueRepository {
	return &QueueRepository{db: s.db}
}

func (r *QueueRepository) LoadQueue(ctx context.Context, domain, name string) (*acd.QueueDefinition, error) {
	row := r.db.QueryRowContext(ctx, `
SELECT id, domain, name, strategy, max_wait, ring_timeout, retry_delay, wrap_up,
       max_waiting, service_level, moh, tts_engine, tts_voice, announce_interval,
       announce_template, enabled, version
FROM queues
WHERE domain = ? AND name = ?`, domain, name)
	def, id, err := scanQueueRow(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, acd.ErrQueueNotFound
		}
		return nil, fmt.Errorf("load queue %s/%s: %w", domain, name, err)
	}
	members, err := r.loadMembers(ctx, id)
	if err != nil {
		return nil, err
	}
	def.Members = members
	if err := acd.NormalizeQueueDefinition(def); err != nil {
		return nil, err
	}
	return def, nil
}

func (r *QueueRepository) ListQueues(ctx context.Context, domain string) ([]acd.QueueDefinition, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT id, domain, name, strategy, max_wait, ring_timeout, retry_delay, wrap_up,
       max_waiting, service_level, moh, tts_engine, tts_voice, announce_interval,
       announce_template, enabled, version
FROM queues
WHERE domain = ?
ORDER BY name`, domain)
	if err != nil {
		return nil, fmt.Errorf("list queues %s: %w", domain, err)
	}
	defer rows.Close()
	result := make([]acd.QueueDefinition, 0)
	ids := make([]int64, 0)
	for rows.Next() {
		def, id, err := scanQueueRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan queue %s: %w", domain, err)
		}
		result = append(result, *def)
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range result {
		members, err := r.loadMembers(ctx, ids[i])
		if err != nil {
			return nil, err
		}
		result[i].Members = members
		if err := acd.NormalizeQueueDefinition(&result[i]); err != nil {
			return nil, err
		}
	}
	return result, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanQueueRow(row rowScanner) (*acd.QueueDefinition, int64, error) {
	var (
		id                                        int64
		def                                       acd.QueueDefinition
		strategy                                  string
		maxWait, ringTimeout, retryDelay, wrapUp  int
		maxWaiting, serviceLevel, announceSeconds int
		enabled                                   int
		version                                   uint64
	)
	if err := row.Scan(
		&id, &def.Domain, &def.Name, &strategy, &maxWait, &ringTimeout, &retryDelay, &wrapUp,
		&maxWaiting, &serviceLevel, &def.MOH, &def.TTSEngine, &def.TTSVoice, &announceSeconds,
		&def.AnnounceTemplate, &enabled, &version,
	); err != nil {
		return nil, 0, err
	}
	def.Strategy = acd.Strategy(strategy)
	def.MaxWait = time.Duration(maxWait) * time.Second
	def.RingTimeout = time.Duration(ringTimeout) * time.Second
	def.RetryDelay = time.Duration(retryDelay) * time.Second
	def.WrapUp = time.Duration(wrapUp) * time.Second
	def.MaxWaiting = maxWaiting
	def.ServiceLevel = time.Duration(serviceLevel) * time.Second
	def.AnnounceInterval = time.Duration(announceSeconds) * time.Second
	def.Enabled = enabled != 0
	def.Version = version
	return &def, id, nil
}

func (r *QueueRepository) loadMembers(ctx context.Context, queueID int64) ([]acd.QueueMember, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT extension, penalty, enabled
FROM queue_members
WHERE queue_id = ?
ORDER BY penalty, extension`, queueID)
	if err != nil {
		return nil, fmt.Errorf("load queue members %d: %w", queueID, err)
	}
	defer rows.Close()
	members := make([]acd.QueueMember, 0)
	for rows.Next() {
		var (
			member  acd.QueueMember
			enabled int
		)
		if err := rows.Scan(&member.Extension, &member.Penalty, &enabled); err != nil {
			return nil, fmt.Errorf("scan queue member %d: %w", queueID, err)
		}
		member.Enabled = enabled != 0
		members = append(members, member)
	}
	return members, rows.Err()
}

func (r *QueueRepository) CreateQueue(ctx context.Context, def acd.QueueDefinition) error {
	if err := acd.NormalizeQueueDefinition(&def); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, err := tx.ExecContext(ctx, `
INSERT INTO queues
(domain, name, strategy, max_wait, ring_timeout, retry_delay, wrap_up,
 max_waiting, service_level, moh, tts_engine, tts_voice, announce_interval,
 announce_template, enabled)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		def.Domain, def.Name, string(def.Strategy), seconds(def.MaxWait), seconds(def.RingTimeout),
		seconds(def.RetryDelay), seconds(def.WrapUp), def.MaxWaiting, seconds(def.ServiceLevel),
		def.MOH, def.TTSEngine, def.TTSVoice, seconds(def.AnnounceInterval),
		def.AnnounceTemplate, boolInt(def.Enabled))
	if err != nil {
		if isDuplicateKey(err) {
			return acd.ErrQueueExists
		}
		return fmt.Errorf("create queue %s/%s: %w", def.Domain, def.Name, err)
	}
	queueID, err := result.LastInsertId()
	if err != nil {
		return err
	}
	if err := insertMembers(ctx, tx, queueID, def.Members); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *QueueRepository) UpdateQueue(ctx context.Context, def acd.QueueDefinition) error {
	if err := acd.NormalizeQueueDefinition(&def); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var queueID int64
	if err := tx.QueryRowContext(ctx,
		"SELECT id FROM queues WHERE domain = ? AND name = ? FOR UPDATE", def.Domain, def.Name).Scan(&queueID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return acd.ErrQueueNotFound
		}
		return err
	}
	query := `
UPDATE queues
SET strategy = ?, max_wait = ?, ring_timeout = ?, retry_delay = ?, wrap_up = ?,
    max_waiting = ?, service_level = ?, moh = ?, tts_engine = ?, tts_voice = ?,
    announce_interval = ?, announce_template = ?, enabled = ?, version = version + 1
WHERE id = ?`
	args := []any{
		string(def.Strategy), seconds(def.MaxWait), seconds(def.RingTimeout),
		seconds(def.RetryDelay), seconds(def.WrapUp), def.MaxWaiting,
		seconds(def.ServiceLevel), def.MOH, def.TTSEngine, def.TTSVoice,
		seconds(def.AnnounceInterval), def.AnnounceTemplate, boolInt(def.Enabled),
		queueID,
	}
	if def.Version > 0 {
		query += " AND version = ?"
		args = append(args, def.Version)
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("update queue %s/%s: %w", def.Domain, def.Name, err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows == 0 {
		return ErrVersionConflict
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM queue_members WHERE queue_id = ?", queueID); err != nil {
		return err
	}
	if err := insertMembers(ctx, tx, queueID, def.Members); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *QueueRepository) ReplaceMembers(ctx context.Context, domain, name string, members []acd.QueueMember, expectedVersion uint64) error {
	normalized := acd.QueueDefinition{Domain: domain, Name: name, Members: members, Enabled: true}
	if err := acd.NormalizeQueueDefinition(&normalized); err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var queueID int64
	if err := tx.QueryRowContext(ctx,
		"SELECT id FROM queues WHERE domain = ? AND name = ? FOR UPDATE", domain, name).Scan(&queueID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return acd.ErrQueueNotFound
		}
		return err
	}
	if expectedVersion > 0 {
		var current uint64
		if err := tx.QueryRowContext(ctx,
			"SELECT version FROM queues WHERE id = ?", queueID).Scan(&current); err != nil {
			return err
		}
		if current != expectedVersion {
			return ErrVersionConflict
		}
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM queue_members WHERE queue_id = ?", queueID); err != nil {
		return err
	}
	if err := insertMembers(ctx, tx, queueID, normalized.Members); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE queues SET version = version + 1 WHERE id = ?", queueID); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *QueueRepository) DeleteQueue(ctx context.Context, domain, name string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var queueID int64
	if err := tx.QueryRowContext(ctx,
		"SELECT id FROM queues WHERE domain = ? AND name = ?", domain, name).Scan(&queueID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return acd.ErrQueueNotFound
		}
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM queue_members WHERE queue_id = ?", queueID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM queues WHERE id = ?", queueID); err != nil {
		return err
	}
	return tx.Commit()
}

func insertMembers(ctx context.Context, tx *sql.Tx, queueID int64, members []acd.QueueMember) error {
	for _, member := range members {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO queue_members (queue_id, extension, penalty, enabled)
VALUES (?, ?, ?, ?)`, queueID, member.Extension, member.Penalty, boolInt(member.Enabled)); err != nil {
			return fmt.Errorf("insert queue member %s: %w", member.Extension, err)
		}
	}
	return nil
}

func seconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(d / time.Second)
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func isDuplicateKey(err error) bool {
	var mysqlErr *mysql.MySQLError
	return errors.As(err, &mysqlErr) && mysqlErr.Number == 1062
}

func (r *QueueRepository) ListAllQueues(ctx context.Context) ([]acd.QueueDefinition, error) {
	rows, err := r.db.QueryContext(ctx, `
SELECT id, domain, name, strategy, max_wait, ring_timeout, retry_delay, wrap_up,
       max_waiting, service_level, moh, tts_engine, tts_voice, announce_interval,
       announce_template, enabled, version
FROM queues
ORDER BY domain, name`)
	if err != nil {
		return nil, fmt.Errorf("list all queues: %w", err)
	}
	defer rows.Close()
	result := make([]acd.QueueDefinition, 0)
	ids := make([]int64, 0)
	for rows.Next() {
		def, id, err := scanQueueRow(rows)
		if err != nil {
			return nil, fmt.Errorf("scan all queues: %w", err)
		}
		result = append(result, *def)
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range result {
		members, err := r.loadMembers(ctx, ids[i])
		if err != nil {
			return nil, err
		}
		result[i].Members = members
		if err := acd.NormalizeQueueDefinition(&result[i]); err != nil {
			return nil, err
		}
	}
	return result, nil
}
