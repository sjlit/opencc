package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/identity"
)

type fakeRoleStore struct {
	mu     sync.Mutex
	roles  map[uint64]identity.Role
	nextID uint64
}

func newFakeRoleStore(roles ...identity.Role) *fakeRoleStore {
	f := &fakeRoleStore{roles: make(map[uint64]identity.Role)}
	for _, role := range roles {
		if role.ID == 0 {
			f.nextID++
			role.ID = f.nextID
		}
		if role.ID > f.nextID {
			f.nextID = role.ID
		}
		f.roles[role.ID] = role
	}
	return f
}

func (f *fakeRoleStore) ListRoles(_ context.Context, domain string) ([]identity.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]identity.Role, 0, len(f.roles))
	for _, role := range f.roles {
		if role.Domain == domain {
			result = append(result, role)
		}
	}
	return result, nil
}

func (f *fakeRoleStore) ListRolesPage(ctx context.Context, _ identity.RoleListFilter) ([]identity.Role, int64, error) {
	roles, err := f.ListRoles(ctx, testDomain)
	return roles, int64(len(roles)), err
}

func (f *fakeRoleStore) GetRole(_ context.Context, id uint64) (*identity.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	role, ok := f.roles[id]
	if !ok {
		return nil, identity.ErrRoleNotFound
	}
	return &role, nil
}

func (f *fakeRoleStore) GetRoleByCode(_ context.Context, domain, code string) (*identity.Role, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, role := range f.roles {
		if role.Domain == domain && role.Code == code {
			copy := role
			return &copy, nil
		}
	}
	return nil, identity.ErrRoleNotFound
}

func (f *fakeRoleStore) CreateRole(_ context.Context, role identity.Role) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	role.ID = f.nextID
	f.roles[role.ID] = role
	return nil
}

func (f *fakeRoleStore) UpdateRole(_ context.Context, role identity.Role) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.roles[role.ID]
	if !ok {
		return identity.ErrRoleNotFound
	}
	role.Revision = existing.Revision + 1
	f.roles[role.ID] = role
	return nil
}

func (f *fakeRoleStore) DeleteRole(_ context.Context, id uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.roles[id]; !ok {
		return identity.ErrRoleNotFound
	}
	delete(f.roles, id)
	return nil
}

func newInvalidationTestServer(users UserStore, roles RoleStore, authService AuthService) *Server {
	return New(Deps{
		Config: config.Default(),
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Users:  users,
		Roles:  roles,
		Auth:   authService,
	})
}

func TestUserMutationsInvalidateAuthCache(t *testing.T) {
	users := newFakeUserStore()
	for _, user := range []identity.User{
		{Domain: testDomain, Username: "admin", PasswordHash: "x", RoleID: 1, RoleCode: "admin", RoleName: "admin", Enabled: true},
		{Domain: testDomain, Username: "alice", PasswordHash: "x", RoleID: 1, RoleCode: "admin", RoleName: "admin", Enabled: true},
	} {
		if err := users.CreateUser(context.Background(), user); err != nil {
			t.Fatal(err)
		}
	}
	authService := &fakeAuthService{}
	server := newInvalidationTestServer(users, nil, authService)

	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, userRequest(http.MethodPut, "/api/v1/users/2",
		`{"display_name":"Alice Updated","revision":1}`, testDomain, "admin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d: %s", rec.Code, rec.Body.String())
	}
	if authService.invalidatedUser != 2 {
		t.Fatalf("updated user invalidation = %d, want 2", authService.invalidatedUser)
	}

	authService.invalidatedUser = 0
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, userRequest(http.MethodDelete, "/api/v1/users/2", "", testDomain, "admin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if authService.invalidatedUser != 2 {
		t.Fatalf("deleted user invalidation = %d, want 2", authService.invalidatedUser)
	}
}

func TestRoleMutationsInvalidateAuthCache(t *testing.T) {
	roles := newFakeRoleStore(identity.Role{
		ID:          1,
		Domain:      testDomain,
		Code:        "ops",
		Name:        "Ops",
		Permissions: []string{"monitor.agent.view"},
		Revision:    1,
	})
	authService := &fakeAuthService{}
	server := newInvalidationTestServer(nil, roles, authService)

	rec := httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, userRequest(http.MethodPut, "/api/v1/roles/1",
		`{"code":"ops","name":"Operations","permissions":["monitor.agent.view","monitor.listen"],"revision":1}`,
		testDomain, "admin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("role update status = %d: %s", rec.Code, rec.Body.String())
	}
	if authService.invalidatedRole != 1 {
		t.Fatalf("updated role invalidation = %d, want 1", authService.invalidatedRole)
	}

	authService.invalidatedRole = 0
	rec = httptest.NewRecorder()
	server.Handler().ServeHTTP(rec, userRequest(http.MethodDelete, "/api/v1/roles/1", "", testDomain, "admin"))
	if rec.Code != http.StatusOK {
		t.Fatalf("role delete status = %d: %s", rec.Code, rec.Body.String())
	}
	if authService.invalidatedRole != 1 {
		t.Fatalf("deleted role invalidation = %d, want 1", authService.invalidatedRole)
	}
}
