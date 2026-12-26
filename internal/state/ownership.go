package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	defaultNodeLeaseTTL           = 15 * time.Second
	defaultNodeLeaseRenewInterval = 5 * time.Second
)

// NodeOwner is the single-writer lease for one FreeSWITCH node.
type NodeOwner struct {
	Node       string    `json:"node,omitempty"`
	InstanceID string    `json:"instance_id"`
	Epoch      uint64    `json:"epoch"`
	AcquiredAt time.Time `json:"acquired_at"`
	ExpiresAt  time.Time `json:"expires_at,omitempty"`
}

// OwnershipStore elects one owner instance per FreeSWITCH node.
type OwnershipStore interface {
	Acquire(ctx context.Context, node, instanceID string, ttl time.Duration) (NodeOwner, bool, error)
	Renew(ctx context.Context, node, instanceID string, epoch uint64, ttl time.Duration) (NodeOwner, bool, error)
	Release(ctx context.Context, node, instanceID string, epoch uint64) (bool, error)
	Get(ctx context.Context, node string) (NodeOwner, bool, error)
}

var ErrInvalidNodeLease = errors.New("invalid node lease")

func validateLeaseArgs(node, instanceID string, ttl time.Duration) error {
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	if node == "" || instanceID == "" {
		return ErrInvalidNodeLease
	}
	if strings.ContainsAny(node, "|\r\n") || strings.ContainsAny(instanceID, "|\r\n") {
		return ErrInvalidNodeLease
	}
	if ttl <= 0 {
		return ErrInvalidNodeLease
	}
	return nil
}

// MemoryOwnershipStore is the single-process ownership backend. It grants all
// configured nodes to the first caller in this process.
type MemoryOwnershipStore struct {
	mu     sync.Mutex
	owners map[string]NodeOwner
	epochs map[string]uint64
	now    func() time.Time
}

func NewMemoryOwnershipStore() *MemoryOwnershipStore {
	return &MemoryOwnershipStore{
		owners: make(map[string]NodeOwner),
		epochs: make(map[string]uint64),
		now:    time.Now,
	}
}

func (s *MemoryOwnershipStore) Acquire(ctx context.Context, node, instanceID string, ttl time.Duration) (NodeOwner, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return NodeOwner{}, false, err
		}
	}
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	if err := validateLeaseArgs(node, instanceID, ttl); err != nil {
		return NodeOwner{}, false, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.owners[node]; ok && now.Before(cur.ExpiresAt) {
		if cur.InstanceID != instanceID {
			return cur, false, nil
		}
		cur.ExpiresAt = now.Add(ttl)
		s.owners[node] = cur
		return cur, true, nil
	}
	s.epochs[node]++
	owner := NodeOwner{
		Node:       node,
		InstanceID: instanceID,
		Epoch:      s.epochs[node],
		AcquiredAt: now,
		ExpiresAt:  now.Add(ttl),
	}
	s.owners[node] = owner
	return owner, true, nil
}

func (s *MemoryOwnershipStore) Renew(ctx context.Context, node, instanceID string, epoch uint64, ttl time.Duration) (NodeOwner, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return NodeOwner{}, false, err
		}
	}
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	if err := validateLeaseArgs(node, instanceID, ttl); err != nil {
		return NodeOwner{}, false, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.owners[node]
	if !ok || !now.Before(cur.ExpiresAt) || cur.InstanceID != instanceID || cur.Epoch != epoch {
		if ok && !now.Before(cur.ExpiresAt) {
			delete(s.owners, node)
		}
		return cur, false, nil
	}
	cur.ExpiresAt = now.Add(ttl)
	s.owners[node] = cur
	return cur, true, nil
}

func (s *MemoryOwnershipStore) Release(ctx context.Context, node, instanceID string, epoch uint64) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.owners[node]
	if !ok || cur.InstanceID != instanceID || cur.Epoch != epoch {
		return false, nil
	}
	delete(s.owners, node)
	return true, nil
}

func (s *MemoryOwnershipStore) Get(ctx context.Context, node string) (NodeOwner, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return NodeOwner{}, false, err
		}
	}
	node = strings.TrimSpace(node)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.owners[node]
	if !ok || !now.Before(cur.ExpiresAt) {
		delete(s.owners, node)
		return NodeOwner{}, false, nil
	}
	return cur, true, nil
}

// RedisOwnershipStore stores each node's owner lease in Redis with a TTL. The
// epoch counter is monotonic per node so a recovered old owner cannot write
// with its previous fencing token.
type RedisOwnershipStore struct {
	client    *redis.Client
	keyPrefix string
}

// RedisOwnershipOptions configures the Redis ownership backend.
type RedisOwnershipOptions struct {
	Addr         string
	Username     string
	Password     string
	DB           int
	KeyPrefix    string
	DialTimeout  time.Duration
	ReadTimeout  time.Duration
	WriteTimeout time.Duration
}

const redisAcquireLeaseScript = `
local raw = redis.call('GET', KEYS[1])
local prefix = ARGV[1] .. '|'
if raw then
  if string.sub(raw, 1, #prefix) == prefix then
    redis.call('PEXPIRE', KEYS[1], ARGV[2])
    return {1, raw}
  end
  return {0, raw}
end
local epoch = redis.call('INCR', KEYS[2])
local value = prefix .. tostring(epoch) .. '|' .. ARGV[3]
redis.call('PSETEX', KEYS[1], ARGV[2], value)
return {1, value}
`

const redisRenewLeaseScript = `
local raw = redis.call('GET', KEYS[1])
if not raw then
  return {0, ''}
end
local prefix = ARGV[1] .. '|' .. ARGV[2] .. '|'
if string.sub(raw, 1, #prefix) ~= prefix then
  return {0, raw}
end
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return {1, raw}
`

const redisReleaseLeaseScript = `
local raw = redis.call('GET', KEYS[1])
if not raw then
  return 0
end
local prefix = ARGV[1] .. '|' .. ARGV[2] .. '|'
if string.sub(raw, 1, #prefix) ~= prefix then
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`

func NewRedisOwnershipStore(ctx context.Context, opts RedisOwnershipOptions) (*RedisOwnershipStore, error) {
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
	return &RedisOwnershipStore{client: client, keyPrefix: prefix}, nil
}

func (s *RedisOwnershipStore) Close() error {
	if s == nil || s.client == nil {
		return nil
	}
	return s.client.Close()
}

func (s *RedisOwnershipStore) ownerKey(node string) string {
	return s.keyPrefix + ":node:owner:" + node
}

func (s *RedisOwnershipStore) epochKey(node string) string {
	return s.keyPrefix + ":node:owner-epoch:" + node
}

func parseLeaseValue(node, raw string) (NodeOwner, error) {
	parts := strings.SplitN(raw, "|", 3)
	if len(parts) != 3 {
		return NodeOwner{}, fmt.Errorf("malformed node lease value")
	}
	epoch, err := strconv.ParseUint(parts[1], 10, 64)
	if err != nil {
		return NodeOwner{}, fmt.Errorf("invalid node lease epoch: %w", err)
	}
	acquiredNS, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return NodeOwner{}, fmt.Errorf("invalid node lease acquired_at: %w", err)
	}
	return NodeOwner{
		Node:       node,
		InstanceID: parts[0],
		Epoch:      epoch,
		AcquiredAt: time.Unix(0, acquiredNS),
	}, nil
}

func leaseTtlMillis(ttl time.Duration) string {
	ms := ttl.Milliseconds()
	if ms <= 0 {
		ms = 1
	}
	return strconv.FormatInt(ms, 10)
}

func (s *RedisOwnershipStore) Acquire(ctx context.Context, node, instanceID string, ttl time.Duration) (NodeOwner, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	if err := validateLeaseArgs(node, instanceID, ttl); err != nil {
		return NodeOwner{}, false, err
	}
	acquired := time.Now()
	raw, err := s.client.Eval(ctx, redisAcquireLeaseScript,
		[]string{s.ownerKey(node), s.epochKey(node)},
		instanceID, leaseTtlMillis(ttl), strconv.FormatInt(acquired.UnixNano(), 10),
	).Slice()
	if err != nil {
		return NodeOwner{}, false, err
	}
	if len(raw) != 2 {
		return NodeOwner{}, false, fmt.Errorf("unexpected acquire lease reply")
	}
	okValue, _ := raw[0].(int64)
	value, _ := raw[1].(string)
	owner, err := parseLeaseValue(node, value)
	if err != nil {
		return NodeOwner{}, false, err
	}
	owner.ExpiresAt = time.Now().Add(ttl)
	return owner, okValue == 1, nil
}

func (s *RedisOwnershipStore) Renew(ctx context.Context, node, instanceID string, epoch uint64, ttl time.Duration) (NodeOwner, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	if err := validateLeaseArgs(node, instanceID, ttl); err != nil {
		return NodeOwner{}, false, err
	}
	raw, err := s.client.Eval(ctx, redisRenewLeaseScript,
		[]string{s.ownerKey(node)},
		instanceID, strconv.FormatUint(epoch, 10), leaseTtlMillis(ttl),
	).Slice()
	if err != nil {
		return NodeOwner{}, false, err
	}
	if len(raw) != 2 {
		return NodeOwner{}, false, fmt.Errorf("unexpected renew lease reply")
	}
	okValue, _ := raw[0].(int64)
	value, _ := raw[1].(string)
	if okValue != 1 || value == "" {
		owner, _ := parseLeaseValue(node, value)
		return owner, false, nil
	}
	owner, err := parseLeaseValue(node, value)
	if err != nil {
		return NodeOwner{}, false, err
	}
	owner.ExpiresAt = time.Now().Add(ttl)
	return owner, true, nil
}

func (s *RedisOwnershipStore) Release(ctx context.Context, node, instanceID string, epoch uint64) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	node = strings.TrimSpace(node)
	instanceID = strings.TrimSpace(instanceID)
	res, err := s.client.Eval(ctx, redisReleaseLeaseScript,
		[]string{s.ownerKey(node)},
		instanceID, strconv.FormatUint(epoch, 10),
	).Int()
	if err != nil {
		return false, err
	}
	return res == 1, nil
}

func (s *RedisOwnershipStore) Get(ctx context.Context, node string) (NodeOwner, bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	node = strings.TrimSpace(node)
	key := s.ownerKey(node)
	pipe := s.client.Pipeline()
	getCmd := pipe.Get(ctx, key)
	ttlCmd := pipe.PTTL(ctx, key)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return NodeOwner{}, false, err
	}
	value, err := getCmd.Result()
	if errors.Is(err, redis.Nil) {
		return NodeOwner{}, false, nil
	}
	if err != nil {
		return NodeOwner{}, false, err
	}
	owner, err := parseLeaseValue(node, value)
	if err != nil {
		return NodeOwner{}, false, err
	}
	ttl := ttlCmd.Val()
	if ttl > 0 {
		owner.ExpiresAt = time.Now().Add(ttl)
	}
	return owner, true, nil
}

// NodeLeaseManager keeps this instance's node leases renewed and reports
// ownership transitions. Run must be called in one goroutine.
type NodeLeaseManager struct {
	store         OwnershipStore
	instanceID    string
	nodes         []string
	ttl           time.Duration
	renewInterval time.Duration
	logger        *slog.Logger
	onChange      func(node string, owned bool, owner NodeOwner)

	mu    sync.Mutex
	owned map[string]NodeOwner
}

type NodeLeaseOptions struct {
	Store         OwnershipStore
	InstanceID    string
	Nodes         []string
	TTL           time.Duration
	RenewInterval time.Duration
	Logger        *slog.Logger
	OnChange      func(node string, owned bool, owner NodeOwner)
}

func NewNodeLeaseManager(opts NodeLeaseOptions) (*NodeLeaseManager, error) {
	if opts.Store == nil {
		return nil, errors.New("node lease manager requires an ownership store")
	}
	instanceID := strings.TrimSpace(opts.InstanceID)
	if instanceID == "" {
		return nil, errors.New("node lease manager requires an instance id")
	}
	ttl := opts.TTL
	if ttl <= 0 {
		ttl = defaultNodeLeaseTTL
	}
	renew := opts.RenewInterval
	if renew <= 0 {
		renew = defaultNodeLeaseRenewInterval
	}
	if renew >= ttl {
		renew = ttl / 2
		if renew <= 0 {
			renew = time.Second
		}
	}
	seen := make(map[string]struct{})
	nodes := make([]string, 0, len(opts.Nodes))
	for _, raw := range opts.Nodes {
		node := strings.TrimSpace(raw)
		if node == "" {
			continue
		}
		if _, ok := seen[node]; ok {
			continue
		}
		seen[node] = struct{}{}
		nodes = append(nodes, node)
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &NodeLeaseManager{
		store:         opts.Store,
		instanceID:    instanceID,
		nodes:         nodes,
		ttl:           ttl,
		renewInterval: renew,
		logger:        logger,
		onChange:      opts.OnChange,
		owned:         make(map[string]NodeOwner),
	}, nil
}

func (m *NodeLeaseManager) InstanceID() string {
	if m == nil {
		return ""
	}
	return m.instanceID
}

func (m *NodeLeaseManager) Owned(node string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.owned[node]
	return ok
}

func (m *NodeLeaseManager) Owner(node string) (NodeOwner, bool) {
	if m == nil {
		return NodeOwner{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	owner, ok := m.owned[node]
	return owner, ok
}

func (m *NodeLeaseManager) setOwned(node string, owner NodeOwner, owned bool) {
	m.mu.Lock()
	prev, had := m.owned[node]
	if owned {
		m.owned[node] = owner
	} else {
		delete(m.owned, node)
	}
	m.mu.Unlock()
	changed := had != owned || (owned && prev.Epoch != owner.Epoch) || (owned && prev.InstanceID != owner.InstanceID)
	if changed && m.onChange != nil {
		m.onChange(node, owned, owner)
	}
}

// RunOnce performs one acquisition/renewal pass for every configured node.
func (m *NodeLeaseManager) RunOnce(ctx context.Context) {
	if m == nil || len(m.nodes) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	for _, node := range m.nodes {
		owner, ok := m.Owner(node)
		if ok {
			next, renewed, err := m.store.Renew(ctx, node, m.instanceID, owner.Epoch, m.ttl)
			if err != nil {
				m.logger.Warn("node lease renew failed", "node", node, "epoch", owner.Epoch, "error", err)
				if !owner.ExpiresAt.IsZero() && time.Now().After(owner.ExpiresAt) {
					m.setOwned(node, owner, false)
				}
				continue
			}
			if renewed {
				m.setOwned(node, next, true)
				continue
			}
			m.logger.Warn("node lease lost", "node", node, "epoch", owner.Epoch)
			m.setOwned(node, owner, false)
			continue
		}
		next, acquired, err := m.store.Acquire(ctx, node, m.instanceID, m.ttl)
		if err != nil {
			if ctx.Err() == nil {
				m.logger.Warn("node lease acquire failed", "node", node, "error", err)
			}
			continue
		}
		if !acquired {
			continue
		}
		m.logger.Info("node lease acquired",
			"node", node, "instance_id", m.instanceID, "epoch", next.Epoch, "ttl", m.ttl)
		m.setOwned(node, next, true)
	}
}

// Run acquires leases immediately and keeps renewing until ctx is cancelled.
func (m *NodeLeaseManager) Run(ctx context.Context) {
	if m == nil || len(m.nodes) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.RunOnce(ctx)
	ticker := time.NewTicker(m.renewInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.releaseAll()
			return
		case <-ticker.C:
			m.RunOnce(ctx)
		}
	}
}

func (m *NodeLeaseManager) releaseAll() {
	m.mu.Lock()
	owners := make(map[string]NodeOwner, len(m.owned))
	for node, owner := range m.owned {
		owners[node] = owner
	}
	m.mu.Unlock()
	releaseCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for node, owner := range owners {
		if released, err := m.store.Release(releaseCtx, node, m.instanceID, owner.Epoch); err != nil {
			m.logger.Warn("release node lease failed", "node", node, "error", err)
		} else if released {
			m.logger.Info("node lease released", "node", node, "epoch", owner.Epoch)
		}
		m.setOwned(node, owner, false)
	}
}
