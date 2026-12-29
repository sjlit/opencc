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

func TestDomainUsernameAndPrimaryDeviceConstraints(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domainA := fmt.Sprintf("constraint-a-%d.example.com", time.Now().UnixNano())
	domainB := fmt.Sprintf("constraint-b-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domainA)
	ensureTestDomain(t, st, domainB)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, "DELETE FROM users WHERE domain IN (?, ?)", domainA, domainB)
		testExec(t, st, cleanupCtx, "DELETE FROM devices WHERE domain IN (?, ?)", domainA, domainB)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain IN (?, ?)", domainA, domainB)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name IN (?, ?)", domainA, domainB)
	})

	users := st.Users()
	username := fmt.Sprintf("global-%d", time.Now().UnixNano())
	first := User{Domain: domainA, Username: username, PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domainA), Enabled: true}
	if err := users.CreateUser(ctx, first); err != nil {
		t.Fatal(err)
	}
	// The login namespace is global even when domains differ.
	second := User{Domain: domainB, Username: username, PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domainB), Enabled: true}
	if err := users.CreateUser(ctx, second); !errors.Is(err, ErrUserExists) {
		t.Fatalf("cross-domain duplicate username error = %v, want ErrUserExists", err)
	}
	// primary_device_number is constrained to a device in the same domain.
	if err := st.Devices().CreateDevice(ctx, Device{
		Domain: domainA, Number: "1001", Password: "pwd", CallTimeout: 30,
		UserContext: "default", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	cross := User{
		Domain: domainB, Username: fmt.Sprintf("cross-%d", time.Now().UnixNano()),
		PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domainB), PrimaryDeviceNumber: "1001", Enabled: true,
	}
	if err := users.CreateUser(ctx, cross); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("cross-domain primary device error = %v, want ErrDeviceNotFound", err)
	}
	bound := User{
		Domain: domainA, Username: fmt.Sprintf("bound-%d", time.Now().UnixNano()),
		PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domainA), PrimaryDeviceNumber: "1001", Enabled: true,
	}
	if err := users.CreateUser(ctx, bound); err != nil {
		t.Fatal(err)
	}
	if err := st.Devices().DeleteDevice(ctx, domainA, "1001"); !errors.Is(err, ErrDeviceInUse) {
		t.Fatalf("delete primary device error = %v, want ErrDeviceInUse", err)
	}
	loaded, err := users.GetUserByUsername(ctx, bound.Username)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.DeleteUser(ctx, loaded.ID); err != nil {
		t.Fatal(err)
	}
	if err := st.Devices().DeleteDevice(ctx, domainA, "1001"); err != nil {
		t.Fatal(err)
	}
}

func TestQueueMemberCompositeForeignKey(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domainA := fmt.Sprintf("member-a-%d.example.com", time.Now().UnixNano())
	domainB := fmt.Sprintf("member-b-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domainA)
	ensureTestDomain(t, st, domainB)
	userBID := createTestUser(t, st, domainB)
	userB, err := st.Users().GetUserByID(ctx, userBID)
	if err != nil {
		t.Fatal(err)
	}
	if userB.Domain != domainB {
		t.Fatalf("test user domain = %s", userB.Domain)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		_ = st.Queues().DeleteQueue(cleanupCtx, domainA, "support")
		testExec(t, st, cleanupCtx, "DELETE FROM users WHERE domain IN (?, ?)", domainA, domainB)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain IN (?, ?)", domainA, domainB)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name IN (?, ?)", domainA, domainB)
	})

	def := acd.QueueDefinition{
		Domain: domainA, Name: "support", Strategy: acd.StrategyRoundRobin,
		MaxWait: time.Minute, Enabled: true,
		Members: []acd.QueueMember{{UserID: userBID, Penalty: 0, Enabled: true}},
	}
	if err := st.Queues().CreateQueue(ctx, def); err == nil {
		t.Fatal("queue member from another domain must be rejected by FK")
	}

	userAID := createTestUser(t, st, domainA)
	def.Members = []acd.QueueMember{{UserID: userAID, Penalty: 0, Enabled: true}}
	if err := st.Queues().CreateQueue(ctx, def); err != nil {
		t.Fatal(err)
	}
	if err := st.Users().DeleteUser(ctx, userAID); err != nil {
		t.Fatal(err)
	}
	var members int64
	if err := st.GORM().WithContext(ctx).Model(&model.QueueMember{}).
		Where("domain = ? AND user_id = ?", domainA, userAID).Count(&members).Error; err != nil {
		t.Fatal(err)
	}
	if members != 0 {
		t.Fatalf("queue_members after user delete = %d, want 0", members)
	}
}
