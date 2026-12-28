// Package lock provides the process-local sharded lock used to serialize
// immutable CDR fact writes for the same node/call pair.
package lock

import (
	"hash/fnv"
	"sort"
	"sync"
)

const shardCount = 64

// CallLocks serializes CDR writes for overlapping keys.
type CallLocks struct {
	shards [shardCount]sync.Mutex
}

func NewCallLocks() *CallLocks { return &CallLocks{} }

func (l *CallLocks) Lock(keys []string) func() {
	if l == nil || len(keys) == 0 {
		return func() {}
	}
	shardSet := make(map[int]struct{}, len(keys))
	for _, key := range keys {
		h := fnv.New32a()
		_, _ = h.Write([]byte(key))
		shardSet[int(h.Sum32()%shardCount)] = struct{}{}
	}
	shards := make([]int, 0, len(shardSet))
	for shard := range shardSet {
		shards = append(shards, shard)
	}
	sort.Ints(shards)
	for _, shard := range shards {
		l.shards[shard].Lock()
	}
	return func() {
		for i := len(shards) - 1; i >= 0; i-- {
			l.shards[shards[i]].Unlock()
		}
	}
}
