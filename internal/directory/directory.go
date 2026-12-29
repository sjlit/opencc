package directory

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// DirectoryStore persists versioned public state snapshots (calls, agents,
// monitors, queue waiting) for cross-instance lookup. It stores opaque JSON
// keyed by (kind, domain, key); owners remain responsible for producing the
// snapshots.
type DirectoryStore interface {
	Get(ctx context.Context, kind, domain, key string) (json.RawMessage, bool, error)
	List(ctx context.Context, kind, domain string) (map[string]json.RawMessage, error)
	Apply(ctx context.Context, changes []DirectoryChange) error
}

// DirectoryChange is one upsert or removal within a kind/domain namespace.
type DirectoryChange struct {
	Kind   string
	Domain string
	Key    string
	Item   json.RawMessage
	Remove bool
}

var (
	ErrDirectoryStoreUnavailable = errors.New("directory store is unavailable")
	ErrInvalidDirectoryChange    = errors.New("invalid directory change")
)

func validateDirectoryChange(change DirectoryChange) error {
	if strings.TrimSpace(change.Kind) == "" || strings.TrimSpace(change.Domain) == "" || strings.TrimSpace(change.Key) == "" {
		return ErrInvalidDirectoryChange
	}
	if !change.Remove && len(change.Item) == 0 {
		return ErrInvalidDirectoryChange
	}
	return nil
}

type directoryNamespace struct {
	kind   string
	domain string
}

// MemoryDirectoryStore is the single-process directory backend.
type MemoryDirectoryStore struct {
	mu    sync.RWMutex
	items map[directoryNamespace]map[string]json.RawMessage
}

func NewMemoryDirectoryStore() *MemoryDirectoryStore {
	return &MemoryDirectoryStore{items: make(map[directoryNamespace]map[string]json.RawMessage)}
}

func (s *MemoryDirectoryStore) Apply(ctx context.Context, changes []DirectoryChange) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, change := range changes {
		if err := validateDirectoryChange(change); err != nil {
			return err
		}
		ns := directoryNamespace{kind: change.Kind, domain: change.Domain}
		if change.Remove {
			if bucket := s.items[ns]; bucket != nil {
				delete(bucket, change.Key)
				if len(bucket) == 0 {
					delete(s.items, ns)
				}
			}
			continue
		}
		bucket := s.items[ns]
		if bucket == nil {
			bucket = make(map[string]json.RawMessage)
			s.items[ns] = bucket
		}
		bucket[change.Key] = append(json.RawMessage(nil), change.Item...)
	}
	return nil
}

func (s *MemoryDirectoryStore) Get(ctx context.Context, kind, domain, key string) (json.RawMessage, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	item, ok := s.items[directoryNamespace{kind: kind, domain: domain}][key]
	if !ok {
		return nil, false, nil
	}
	return append(json.RawMessage(nil), item...), true, nil
}

func (s *MemoryDirectoryStore) List(ctx context.Context, kind, domain string) (map[string]json.RawMessage, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.items[directoryNamespace{kind: kind, domain: domain}]
	result := make(map[string]json.RawMessage, len(bucket))
	for key, item := range bucket {
		result[key] = append(json.RawMessage(nil), item...)
	}
	return result, nil
}

// RedisDirectoryStore shares directory snapshots across opencc instances.
type RedisDirectoryStore struct {
	client    *redis.Client
	keyPrefix string
}

// RedisDirectoryOptions configures the Redis directory backend.
type RedisDirectoryOptions struct {
	Addr         string
	Username     string
	Password     string
	DB           int
	KeyPrefix    string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

func NewRedisDirectoryStore(ctx context.Context, opts RedisDirectoryOptions) (*RedisDirectoryStore, error) {
	addr := strings.TrimSpace(opts.Addr)
	if addr == "" {
		return nil, errors.New("state.redis.addr is required")
	}
	prefix := strings.TrimSpace(opts.KeyPrefix)
	if prefix == "" {
		prefix = "opencc"
	}
	client := redis.NewClient(&redis.Options{
		Addr:         addr,
		Username:     strings.TrimSpace(opts.Username),
		Password:     opts.Password,
		DB:           opts.DB,
		DialTimeout:  opts.DialTimeout,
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
		return nil, err
	}
	return &RedisDirectoryStore{client: client, keyPrefix: prefix}, nil
}

func (s *RedisDirectoryStore) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

func (s *RedisDirectoryStore) indexPath(kind, domain string) string {
	return s.keyPrefix + ":dir:idx:" + kind + ":" + domain
}

func (s *RedisDirectoryStore) itemPath(kind, domain, key string) string {
	return s.keyPrefix + ":dir:item:" + kind + ":" + domain + ":" + key
}

func (s *RedisDirectoryStore) Apply(ctx context.Context, changes []DirectoryChange) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(changes) == 0 {
		return nil
	}
	for _, change := range changes {
		if err := validateDirectoryChange(change); err != nil {
			return err
		}
	}
	_, err := s.client.TxPipelined(ctx, func(pipe redis.Pipeliner) error {
		for _, change := range changes {
			itemKey := s.itemPath(change.Kind, change.Domain, change.Key)
			idxKey := s.indexPath(change.Kind, change.Domain)
			if change.Remove {
				pipe.Del(ctx, itemKey)
				pipe.SRem(ctx, idxKey, change.Key)
				continue
			}
			pipe.Set(ctx, itemKey, []byte(change.Item), 0)
			pipe.SAdd(ctx, idxKey, change.Key)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return nil
}

func (s *RedisDirectoryStore) Get(ctx context.Context, kind, domain, key string) (json.RawMessage, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	raw, err := s.client.Get(ctx, s.itemPath(kind, domain, key)).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(raw), true, nil
}

func (s *RedisDirectoryStore) List(ctx context.Context, kind, domain string) (map[string]json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	keys, err := s.client.SMembers(ctx, s.indexPath(kind, domain)).Result()
	if err != nil {
		return nil, err
	}
	result := make(map[string]json.RawMessage, len(keys))
	if len(keys) == 0 {
		return result, nil
	}
	sort.Strings(keys)
	itemKeys := make([]string, len(keys))
	for i, key := range keys {
		itemKeys[i] = s.itemPath(kind, domain, key)
	}
	values, err := s.client.MGet(ctx, itemKeys...).Result()
	if err != nil {
		return nil, err
	}
	stale := make([]string, 0)
	for i, value := range values {
		if value == nil {
			stale = append(stale, keys[i])
			continue
		}
		raw, ok := value.(string)
		if !ok {
			continue
		}
		result[keys[i]] = json.RawMessage(raw)
	}
	if len(stale) > 0 {
		_, _ = s.client.SRem(ctx, s.indexPath(kind, domain), toAnySlice(stale)...).Result()
	}
	return result, nil
}

func toAnySlice(values []string) []any {
	result := make([]any, len(values))
	for i, value := range values {
		result[i] = value
	}
	return result
}
