package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/store/model"
)

func TestUserRepositoryCRUD(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Users()

	username := fmt.Sprintf("user-%d", time.Now().UnixNano())
	domain := fmt.Sprintf("auth-test-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	if err := st.Devices().CreateDevice(ctx, Device{
		Domain: domain, Number: "1001", Password: "pwd", CallTimeout: 30,
		UserContext: "default", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, `DELETE FROM users WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM devices WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM domains WHERE name = ?`, domain)
	})

	user := User{
		Domain:              domain,
		Username:            username,
		DisplayName:         "Auth Test",
		PasswordHash:        "hash",
		RoleID:              defaultTestRoleID(t, st, domain),
		PrimaryDeviceNumber: "1001",
		ACDEnabled:          true,
		Enabled:             true,
	}
	if err := repo.CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(ctx, user); !errors.Is(err, ErrUserExists) {
		t.Fatalf("duplicate error = %v", err)
	}
	stored, err := repo.GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	if stored.RoleID == 0 || !stored.Enabled || !stored.ACDEnabled || stored.PrimaryDeviceNumber != "1001" {
		t.Fatalf("unexpected user: %+v", stored)
	}
	if _, err := repo.GetUserByID(ctx, stored.ID); err != nil {
		t.Fatal(err)
	}
	list, err := repo.ListUsers(ctx, domain)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("list = %d", len(list))
	}

	stored.DisplayName = "Updated"
	stored.Revision = 1
	if err := repo.UpdateUser(ctx, *stored); err != nil {
		t.Fatal(err)
	}
	stored.Revision = 1
	if err := repo.UpdateUser(ctx, *stored); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("version conflict error = %v", err)
	}

	if err := repo.UpdateLastLogin(ctx, stored.ID); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteUser(ctx, stored.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := repo.GetUserByID(ctx, stored.ID); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("deleted user error = %v", err)
	}
}

func TestUserRepositoryLastRoleManagerGuard(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Users()
	domain := fmt.Sprintf("manager-guard-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, `DELETE FROM users WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM domains WHERE name = ?`, domain)
	})

	managerRole := managerTestRoleID(t, st, domain)
	agentRole := defaultTestRoleID(t, st, domain)
	if err := repo.CreateUser(ctx, User{Domain: domain, Username: "manager-a", PasswordHash: "hash", RoleID: managerRole, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(ctx, User{Domain: domain, Username: "manager-b", PasswordHash: "hash", RoleID: managerRole, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	storedA, err := repo.GetUserByUsername(ctx, "manager-a")
	if err != nil {
		t.Fatal(err)
	}
	storedB, err := repo.GetUserByUsername(ctx, "manager-b")
	if err != nil {
		t.Fatal(err)
	}

	storedA.RoleID = agentRole
	if err := repo.UpdateUser(ctx, *storedA); err != nil {
		t.Fatalf("demote first manager: %v", err)
	}
	storedB, err = repo.GetUserByUsername(ctx, "manager-b")
	if err != nil {
		t.Fatal(err)
	}
	storedB.RoleID = agentRole
	if err := repo.UpdateUser(ctx, *storedB); !errors.Is(err, ErrLastRoleManager) {
		t.Fatalf("demote last manager error = %v", err)
	}
	storedB, err = repo.GetUserByUsername(ctx, "manager-b")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteUser(ctx, storedB.ID); !errors.Is(err, ErrLastRoleManager) {
		t.Fatalf("delete last manager error = %v", err)
	}
	if err := repo.DeleteUser(ctx, storedA.ID); err != nil {
		t.Fatalf("delete non-manager: %v", err)
	}
}

func TestUserRepositoryExtensionUnique(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.Users()
	domain := fmt.Sprintf("ext-unique-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	if err := st.Devices().CreateDevice(ctx, Device{
		Domain: domain, Number: "1001", Password: "pwd", CallTimeout: 30,
		UserContext: "default", Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, `DELETE FROM users WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM devices WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM domains WHERE name = ?`, domain)
	})

	first := User{Domain: domain, Username: "ext-a", PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domain), PrimaryDeviceNumber: "1001", Enabled: true}
	second := User{Domain: domain, Username: "ext-b", PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domain), PrimaryDeviceNumber: "1001", Enabled: true}
	if err := repo.CreateUser(ctx, first); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(ctx, second); !errors.Is(err, ErrUserPrimaryDeviceTaken) {
		t.Fatalf("duplicate extension error = %v", err)
	}
	// Empty extensions are allowed for multiple accounts.
	third := User{Domain: domain, Username: "ext-c", PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domain), Enabled: true}
	fourth := User{Domain: domain, Username: "ext-d", PasswordHash: "hash", RoleID: defaultTestRoleID(t, st, domain), Enabled: true}
	if err := repo.CreateUser(ctx, third); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateUser(ctx, fourth); err != nil {
		t.Fatalf("multiple empty extensions rejected: %v", err)
	}
}

func TestSessionRepositoryLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	users := st.Users()
	sessions := st.Sessions()
	domain := "auth-session-test.example.com"
	username := fmt.Sprintf("session-%d", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if user, err := users.GetUserByUsername(cleanupCtx, username); err == nil {
			_ = users.DeleteUser(cleanupCtx, user.ID)
		}
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM domains WHERE name = ?`, domain)
	})

	if err := users.CreateUser(ctx, User{
		Domain: domain, Username: username, PasswordHash: "hash",
		RoleID: defaultTestRoleID(t, st, domain), Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	user, err := users.GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	session := AuthSession{
		ID:        fmt.Sprintf("sess-%d", time.Now().UnixNano()),
		UserID:    user.ID,
		TokenHash: "hash-1-" + username,
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := sessions.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	validated, validatedUser, err := sessions.ValidateSession(ctx, session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if validated.ID != session.ID || validatedUser.ID != user.ID {
		t.Fatalf("unexpected validation: %+v %+v", validated, validatedUser)
	}

	rotated, _, err := sessions.ConsumeRefreshToken(ctx, session.TokenHash, "hash-2-"+username)
	if err != nil {
		t.Fatal(err)
	}
	if rotated.ID != session.ID {
		t.Fatalf("session id changed on rotation: %s", rotated.ID)
	}
	// The access token's session id remains valid after refresh rotation.
	if _, _, err := sessions.ValidateSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	// Replaying the previous refresh token is detected as reuse.
	if _, _, err := sessions.ConsumeRefreshToken(ctx, session.TokenHash, "hash-3-"+username); !errors.Is(err, ErrSessionReuse) {
		t.Fatalf("reuse error = %v", err)
	}
	if _, _, err := sessions.ValidateSession(ctx, session.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("session after reuse = %v", err)
	}

	if err := sessions.RevokeSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessions.ValidateSession(ctx, session.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("revoked session = %v", err)
	}
}

func TestUserDeleteCascadesSessions(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	users := st.Users()
	sessions := st.Sessions()
	domain := fmt.Sprintf("cascade-%d.example.com", time.Now().UnixNano())
	username := fmt.Sprintf("cascade-%d", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	var user *User
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		if user != nil {
			_ = users.DeleteUser(cleanupCtx, user.ID)
		}
		testExec(t, st, cleanupCtx, `DELETE FROM roles WHERE domain = ?`, domain)
		testExec(t, st, cleanupCtx, `DELETE FROM domains WHERE name = ?`, domain)
	})

	if err := users.CreateUser(ctx, User{
		Domain: domain, Username: username, PasswordHash: "hash",
		RoleID: defaultTestRoleID(t, st, domain), Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	var err error
	user, err = users.GetUserByUsername(ctx, username)
	if err != nil {
		t.Fatal(err)
	}
	session := AuthSession{
		ID:        fmt.Sprintf("sess-%d", time.Now().UnixNano()),
		UserID:    user.ID,
		TokenHash: fmt.Sprintf("token-%d", time.Now().UnixNano()),
		ExpiresAt: time.Now().Add(time.Hour),
	}
	if err := sessions.CreateSession(ctx, session); err != nil {
		t.Fatal(err)
	}
	if _, _, err := sessions.ValidateSession(ctx, session.ID); err != nil {
		t.Fatal(err)
	}

	if err := users.DeleteUser(ctx, user.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := st.GORM().WithContext(ctx).Model(&model.AuthSession{}).
		Where("user_id = ?", user.ID).Count(&count).Error; err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("auth_sessions after user delete = %d, want 0", count)
	}
	if _, _, err := sessions.ValidateSession(ctx, session.ID); !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("session after user delete = %v", err)
	}
}

func TestAuditRepositoryWriteList(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	repo := st.AuditLogs()
	domain := fmt.Sprintf("audit-%d.example.com", time.Now().UnixNano())

	entry := AuditLog{
		RequestID: "request-1", UserID: 1, Username: "tester", Domain: domain,
		Method: "POST", Path: "/api/v1/devices", Status: 201, RemoteAddr: "127.0.0.1:1234",
		UserAgent: "test", DurationMS: 5,
	}
	if err := repo.Write(ctx, entry); err != nil {
		t.Fatal(err)
	}
	logs, total, err := repo.List(ctx, AuditLogFilter{Domain: domain, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(logs) != 1 {
		t.Fatalf("audit list total=%d len=%d", total, len(logs))
	}
	if logs[0].Username != "tester" || logs[0].Path != entry.Path {
		t.Fatalf("unexpected audit log: %+v", logs[0])
	}
}
