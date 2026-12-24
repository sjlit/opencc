package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/acd"
	"github.com/sjlit/opencc/internal/store/model"
)

func TestQueueDeleteCascadesMembers(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Queues()
	domain := fmt.Sprintf("queue-cascade-%d.example.com", time.Now().UnixNano())
	name := "support"
	ensureTestDomain(t, st, domain)
	userID := createTestUser(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, "DELETE FROM users WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})
	def := acd.QueueDefinition{
		Domain: domain, Name: name, Strategy: acd.StrategyRoundRobin,
		MaxWait: time.Minute, Enabled: true,
		Members: []acd.QueueMember{{UserID: userID, Penalty: 0, Enabled: true}},
	}
	if err := repo.CreateQueue(ctx, def); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = repo.DeleteQueue(cleanupCtx, domain, name)
	})

	var queue model.Queue
	if err := st.GORM().WithContext(ctx).
		Where("domain = ? AND name = ?", domain, name).
		First(&queue).Error; err != nil {
		t.Fatal(err)
	}
	var before int64
	if err := st.GORM().WithContext(ctx).Model(&model.QueueMember{}).
		Where("queue_id = ?", queue.ID).Count(&before).Error; err != nil {
		t.Fatal(err)
	}
	if before != 1 {
		t.Fatalf("queue_members before delete = %d, want 1", before)
	}

	if err := repo.DeleteQueue(ctx, domain, name); err != nil {
		t.Fatal(err)
	}
	var after int64
	if err := st.GORM().WithContext(ctx).Model(&model.QueueMember{}).
		Where("queue_id = ?", queue.ID).Count(&after).Error; err != nil {
		t.Fatal(err)
	}
	if after != 0 {
		t.Fatalf("queue_members after delete = %d, want 0", after)
	}
}

func TestQueueRepositoryCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Queues()
	domain := fmt.Sprintf("queue-test-%d.example.com", time.Now().UnixNano())
	name := "support"
	ensureTestDomain(t, st, domain)
	user1001 := createTestUser(t, st, domain)
	user1002 := createTestUser(t, st, domain)
	user1003 := createTestUser(t, st, domain)
	user1004 := createTestUser(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = repo.DeleteQueue(cleanupCtx, domain, name)
		testExec(t, st, cleanupCtx, "DELETE FROM users WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	def := acd.QueueDefinition{
		Domain:             domain,
		Name:               name,
		Strategy:           acd.StrategyRoundRobin,
		MaxWait:            time.Minute,
		RingTimeout:        20 * time.Second,
		RetryDelay:         5 * time.Second,
		WrapUp:             15 * time.Second,
		MaxWaitingCalls:    50,
		ServiceLevelTarget: 20 * time.Second,
		MOH:                "local_stream://default",
		Enabled:            true,
		Members: []acd.QueueMember{
			{UserID: user1002, Penalty: 1, Enabled: true},
			{UserID: user1001, Penalty: 0, Enabled: true},
		},
	}
	if err := repo.CreateQueue(ctx, def); err != nil {
		t.Fatal(err)
	}
	loaded, err := repo.LoadQueue(ctx, domain, name)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Strategy != acd.StrategyRoundRobin || loaded.MaxWait != time.Minute || len(loaded.Members) != 2 {
		t.Fatalf("unexpected queue: %+v", loaded)
	}
	if loaded.Members[0].UserID != user1001 {
		t.Fatalf("members should be ordered by penalty: %+v", loaded.Members)
	}
	if err := repo.CreateQueue(ctx, def); !errors.Is(err, acd.ErrQueueExists) {
		t.Fatalf("expected queue exists, got %v", err)
	}

	def.Strategy = acd.StrategyLongestIdle
	def.MaxWait = 90 * time.Second
	def.Members = []acd.QueueMember{{UserID: user1003, Penalty: 0, Enabled: true}}
	if err := repo.UpdateQueue(ctx, def); err != nil {
		t.Fatal(err)
	}
	loaded, err = repo.LoadQueue(ctx, domain, name)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Strategy != acd.StrategyLongestIdle || loaded.MaxWait != 90*time.Second || len(loaded.Members) != 1 {
		t.Fatalf("unexpected updated queue: %+v", loaded)
	}

	if err := repo.ReplaceMembers(ctx, domain, name, []acd.QueueMember{{UserID: user1004, Penalty: 0, Enabled: true}}, 0); err != nil {
		t.Fatal(err)
	}
	loaded, err = repo.LoadQueue(ctx, domain, name)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Members) != 1 || loaded.Members[0].UserID != user1004 {
		t.Fatalf("unexpected members: %+v", loaded.Members)
	}

	list, err := repo.ListQueues(ctx, domain)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Name != name {
		t.Fatalf("unexpected list: %+v", list)
	}

	if err := repo.DeleteQueue(ctx, domain, name); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.LoadQueue(ctx, domain, name); !errors.Is(err, acd.ErrQueueNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}
