package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultRedisRegKeyPrefix = "opencc"
	defaultRedisDialTimeout  = 2 * time.Second
	redisRegMaxRetries       = 32
)

// RedisRegistrationStoreOptions configures the shared registration store.
type RedisRegistrationStoreOptions struct {
	Addr         string
	Username     string
	Password     string
	DB           int
	KeyPrefix    string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

// RedisRegistrationStore shares normalized registration state across opencc
// instances. Single-device mutations are optimistic transactions on the item
// key with index updates committed in the same MULTI/EXEC block.
type RedisRegistrationStore struct {
	client    *redis.Client
	keyPrefix string
	retries   int
}

var _ RegistrationStore = (*RedisRegistrationStore)(nil)

func NewRedisRegistrationStore(ctx context.Context, opts RedisRegistrationStoreOptions) (*RedisRegistrationStore, error) {
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		return nil, fmt.Errorf("state.redis.addr is required")
	}
	prefix := strings.TrimSpace(opts.KeyPrefix)
	if prefix == "" {
		prefix = defaultRedisRegKeyPrefix
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultRedisDialTimeout
	}
	client := redis.NewClient(&redis.Options{
		Addr:         addr,
		Username:     strings.TrimSpace(opts.Username),
		Password:     opts.Password,
		DB:           opts.DB,
		DialTimeout:  dialTimeout,
		ReadTimeout:  opts.ReadTimeout,
		WriteTimeout: opts.WriteTimeout,
	})
	if ctx == nil {
		ctx = context.Background()
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("connect state.redis %s: %w", addr, err)
	}
	return &RedisRegistrationStore{
		client:    client,
		keyPrefix: prefix,
		retries:   redisRegMaxRetries,
	}, nil
}

func (s *RedisRegistrationStore) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

func (s *RedisRegistrationStore) key(parts ...string) string {
	return s.keyPrefix + ":reg:" + strings.Join(parts, ":")
}

func (s *RedisRegistrationStore) itemKey(key DeviceKey) string {
	return s.key("item", key.Domain, key.Number)
}

func (s *RedisRegistrationStore) allKey() string {
	return s.key("all")
}

func (s *RedisRegistrationStore) expiryKey() string {
	return s.key("expiry")
}

func (s *RedisRegistrationStore) scopeKey(source RegistrationSource, scope string) string {
	encoded := base64.RawURLEncoding.EncodeToString([]byte(scope))
	return s.key("scope", string(source), encoded)
}

func registrationMember(key DeviceKey) string {
	return key.Domain + ":" + key.Number
}

func parseRegistrationMember(member string) (DeviceKey, bool) {
	domain, number, ok := strings.Cut(member, ":")
	if !ok || domain == "" || number == "" {
		return DeviceKey{}, false
	}
	return NewDeviceKey(domain, number), true
}

func (s *RedisRegistrationStore) mutateRecord(
	ctx context.Context,
	key DeviceKey,
	now time.Time,
	fn func(rec registrationRecord, oldActive, exists bool) (registrationRecord, recordMutation, bool, error),
) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !registrationKeyValid(key) {
		return false, ErrInvalidArgument
	}
	itemKey := s.itemKey(key)
	member := registrationMember(key)
	allKey := s.allKey()
	expiryKey := s.expiryKey()

	for attempt := 0; attempt < s.retries; attempt++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		applied := false
		err := s.client.Watch(ctx, func(tx *redis.Tx) error {
			raw, err := tx.Get(ctx, itemKey).Result()
			rec := registrationRecord{}
			exists := false
			switch {
			case err == nil:
				exists = true
				if err := json.Unmarshal([]byte(raw), &rec); err != nil {
					return fmt.Errorf("decode registration record: %w", err)
				}
			case errors.Is(err, redis.Nil):
			default:
				return err
			}

			next, mode, changed, err := fn(rec, rec.active(), exists)
			if err != nil || !changed {
				applied = changed && err == nil
				return err
			}
			if mode == recordMutationNone {
				applied = false
				return nil
			}

			_, err = tx.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
				if rec.active() {
					pipe.SRem(ctx, allKey, member)
					pipe.SRem(ctx, s.scopeKey(rec.Registration.Source, rec.Registration.Scope), member)
					pipe.ZRem(ctx, expiryKey, member)
				}
				switch mode {
				case recordMutationDelete:
					pipe.Del(ctx, itemKey)
				case recordMutationWrite:
					data, err := json.Marshal(next)
					if err != nil {
						return err
					}
					if next.active() {
						pipe.Set(ctx, itemKey, data, 0)
						pipe.SAdd(ctx, allKey, member)
						pipe.SAdd(ctx, s.scopeKey(next.Registration.Source, next.Registration.Scope), member)
						if next.Registration.ExpiresAt != nil {
							pipe.ZAdd(ctx, expiryKey, redis.Z{
								Score:  float64(next.Registration.ExpiresAt.UnixNano()),
								Member: member,
							})
						}
					} else {
						pipe.Set(ctx, itemKey, data, registrationTombstoneTTL)
					}
				}
				return nil
			})
			if err != nil {
				return err
			}
			applied = true
			return nil
		}, itemKey)
		if errors.Is(err, redis.TxFailedErr) {
			continue
		}
		if err != nil {
			return false, err
		}
		return applied, nil
	}
	return false, fmt.Errorf("%w: too many concurrent updates", ErrRegistrationStoreUnavailable)
}

type recordMutation int

const (
	recordMutationNone recordMutation = iota
	recordMutationWrite
	recordMutationDelete
)

func (s *RedisRegistrationStore) Apply(ctx context.Context, key DeviceKey, reg Registration, opts RegistrationApplyOptions) (bool, error) {
	now := time.Now()
	return s.mutateRecord(ctx, key, now, func(rec registrationRecord, _, _ bool) (registrationRecord, recordMutation, bool, error) {
		if !applyRegistrationRecord(&rec, reg, opts, now) {
			return rec, recordMutationNone, false, nil
		}
		return rec, recordMutationWrite, true, nil
	})
}

func (s *RedisRegistrationStore) Clear(ctx context.Context, key DeviceKey, opts RegistrationClearOptions) (bool, error) {
	now := time.Now()
	return s.mutateRecord(ctx, key, now, func(rec registrationRecord, _, _ bool) (registrationRecord, recordMutation, bool, error) {
		if !clearRegistrationRecord(&rec, opts, now) {
			return rec, recordMutationNone, false, nil
		}
		return rec, recordMutationWrite, true, nil
	})
}

func (s *RedisRegistrationStore) Get(ctx context.Context, key DeviceKey, now time.Time) (Registration, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !registrationKeyValid(key) {
		return Registration{}, false, nil
	}
	raw, err := s.client.Get(ctx, s.itemKey(key)).Result()
	if errors.Is(err, redis.Nil) {
		return Registration{}, false, nil
	}
	if err != nil {
		return Registration{}, false, err
	}
	var rec registrationRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return Registration{}, false, fmt.Errorf("decode registration record: %w", err)
	}
	if !rec.active() {
		return Registration{}, false, nil
	}
	if registrationExpired(rec.Registration, now) {
		_, _ = s.mutateRecord(ctx, key, now, func(current registrationRecord, _, exists bool) (registrationRecord, recordMutation, bool, error) {
			if !exists || !current.active() || !registrationExpired(current.Registration, now) {
				return current, recordMutationNone, false, nil
			}
			return registrationRecord{}, recordMutationDelete, true, nil
		})
		return Registration{}, false, nil
	}
	return rec.Registration, true, nil
}

func (s *RedisRegistrationStore) Peek(ctx context.Context, key DeviceKey, now time.Time) (Registration, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !registrationKeyValid(key) {
		return Registration{}, false, nil
	}
	raw, err := s.client.Get(ctx, s.itemKey(key)).Result()
	if errors.Is(err, redis.Nil) {
		return Registration{}, false, nil
	}
	if err != nil {
		return Registration{}, false, err
	}
	var rec registrationRecord
	if err := json.Unmarshal([]byte(raw), &rec); err != nil {
		return Registration{}, false, fmt.Errorf("decode registration record: %w", err)
	}
	if !rec.active() || registrationExpired(rec.Registration, now) {
		return Registration{}, false, nil
	}
	return rec.Registration, true, nil
}

func (s *RedisRegistrationStore) ReconcileScope(ctx context.Context, source RegistrationSource, scope string, seen map[DeviceKey]struct{}, startedAt time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	members, err := s.client.SMembers(ctx, s.scopeKey(source, scope)).Result()
	if err != nil {
		return 0, err
	}
	now := time.Now()
	removed := 0
	for _, member := range members {
		key, ok := parseRegistrationMember(member)
		if !ok {
			continue
		}
		if _, present := seen[key]; present {
			continue
		}
		changed, err := s.mutateRecord(ctx, key, now, func(rec registrationRecord, _, exists bool) (registrationRecord, recordMutation, bool, error) {
			if !exists || !rec.active() {
				return rec, recordMutationNone, false, nil
			}
			if rec.Registration.Source != source || rec.Registration.Scope != scope {
				return rec, recordMutationNone, false, nil
			}
			if rec.LastSeen.After(startedAt) {
				return rec, recordMutationNone, false, nil
			}
			return registrationRecord{}, recordMutationDelete, true, nil
		})
		if err != nil {
			return removed, err
		}
		if changed {
			removed++
		}
	}
	return removed, nil
}

func (s *RedisRegistrationStore) ClearScope(ctx context.Context, source RegistrationSource, scope string, now time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	members, err := s.client.SMembers(ctx, s.scopeKey(source, scope)).Result()
	if err != nil {
		return 0, err
	}
	removed := 0
	opts := RegistrationClearOptions{Source: source, Scope: scope, At: now}
	for _, member := range members {
		key, ok := parseRegistrationMember(member)
		if !ok {
			continue
		}
		applied, err := s.Clear(ctx, key, opts)
		if err != nil {
			return removed, err
		}
		if applied {
			removed++
		}
	}
	return removed, nil
}

func (s *RedisRegistrationStore) ClearAll(ctx context.Context, now time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	members, err := s.client.SMembers(ctx, s.allKey()).Result()
	if err != nil {
		return 0, err
	}
	removed := 0
	opts := RegistrationClearOptions{At: now}
	for _, member := range members {
		key, ok := parseRegistrationMember(member)
		if !ok {
			continue
		}
		applied, err := s.Clear(ctx, key, opts)
		if err != nil {
			return removed, err
		}
		if applied {
			removed++
		}
	}
	return removed, nil
}

func (s *RedisRegistrationStore) SweepExpired(ctx context.Context, now time.Time) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	max := strconv.FormatFloat(float64(now.UnixNano()), 'f', 0, 64)
	members, err := s.client.ZRangeByScore(ctx, s.expiryKey(), &redis.ZRangeBy{
		Min: "-inf",
		Max: max,
	}).Result()
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, member := range members {
		key, ok := parseRegistrationMember(member)
		if !ok {
			continue
		}
		changed, err := s.mutateRecord(ctx, key, now, func(rec registrationRecord, _, exists bool) (registrationRecord, recordMutation, bool, error) {
			if !exists || !rec.active() || !registrationExpired(rec.Registration, now) {
				return rec, recordMutationNone, false, nil
			}
			return registrationRecord{}, recordMutationDelete, true, nil
		})
		if err != nil {
			return removed, err
		}
		if changed {
			removed++
		}
	}
	return removed, nil
}
