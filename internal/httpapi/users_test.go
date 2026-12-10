package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/store"
)

type fakeUserStore struct {
	mu     sync.Mutex
	nextID uint64
	byID   map[uint64]store.User
	byName map[string]uint64
}

func newFakeUserStore() *fakeUserStore {
	return &fakeUserStore{byID: make(map[uint64]store.User), byName: make(map[string]uint64)}
}

func (f *fakeUserStore) GetUserByID(_ context.Context, id uint64) (*store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, ok := f.byID[id]
	if !ok {
		return nil, store.ErrUserNotFound
	}
	return &user, nil
}

func (f *fakeUserStore) GetUserByUsername(_ context.Context, username string) (*store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id, ok := f.byName[username]
	if !ok {
		return nil, store.ErrUserNotFound
	}
	user := f.byID[id]
	return &user, nil
}

func (f *fakeUserStore) GetUserByPrimaryDeviceNumber(_ context.Context, domain, number string) (*store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, user := range f.byID {
		if user.Domain == domain && user.PrimaryDeviceNumber == number {
			copy := user
			return &copy, nil
		}
	}
	return nil, store.ErrUserNotFound
}

func (f *fakeUserStore) ListUsers(_ context.Context, domain string) ([]store.User, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result := make([]store.User, 0)
	for _, user := range f.byID {
		if user.Domain == domain {
			result = append(result, user)
		}
	}
	return result, nil
}

func (f *fakeUserStore) CreateUser(_ context.Context, user store.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.byName[user.Username]; ok {
		return store.ErrUserExists
	}
	if f.extensionTakenLocked(user.Domain, user.PrimaryDeviceNumber, 0) {
		return store.ErrUserPrimaryDeviceTaken
	}
	f.nextID++
	user.ID = f.nextID
	user.Revision = 1
	now := time.Now()
	user.CreatedAt = now
	user.UpdatedAt = now
	f.byID[user.ID] = user
	f.byName[user.Username] = user.ID
	return nil
}

func (f *fakeUserStore) UpdateUser(_ context.Context, user store.User) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, ok := f.byID[user.ID]
	if !ok {
		return store.ErrUserNotFound
	}
	if user.Revision > 0 && user.Revision != existing.Revision {
		return store.ErrRevisionConflict
	}
	if f.extensionTakenLocked(user.Domain, user.PrimaryDeviceNumber, user.ID) {
		return store.ErrUserPrimaryDeviceTaken
	}
	if isActiveAdmin(existing) && !isActiveAdmin(user) && f.adminCountLocked(existing.Domain, user.ID) == 0 {
		return store.ErrLastAdmin
	}
	user.Revision = existing.Revision + 1
	user.CreatedAt = existing.CreatedAt
	user.UpdatedAt = time.Now()
	f.byID[user.ID] = user
	return nil
}

func (f *fakeUserStore) DeleteUser(_ context.Context, id uint64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	user, ok := f.byID[id]
	if !ok {
		return store.ErrUserNotFound
	}
	if isActiveAdmin(user) && f.adminCountLocked(user.Domain, id) == 0 {
		return store.ErrLastAdmin
	}
	delete(f.byName, user.Username)
	delete(f.byID, id)
	return nil
}

func (f *fakeUserStore) extensionTakenLocked(domain, extension string, excludeID uint64) bool {
	if extension == "" {
		return false
	}
	for _, user := range f.byID {
		if user.ID != excludeID && user.Domain == domain && user.PrimaryDeviceNumber == extension {
			return true
		}
	}
	return false
}

func (f *fakeUserStore) adminCountLocked(domain string, excludeID uint64) int64 {
	var count int64
	for _, user := range f.byID {
		if user.Domain == domain && user.Role == store.UserRoleAdmin && user.Enabled && user.ID != excludeID {
			count++
		}
	}
	return count
}

func isActiveAdmin(user store.User) bool {
	return user.Role == store.UserRoleAdmin && user.Enabled
}

func (f *fakeUserStore) CountEnabledAdmins(_ context.Context, domain string, excludeID uint64) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var count int64
	for _, user := range f.byID {
		if user.Domain == domain && user.Role == store.UserRoleAdmin && user.Enabled && user.ID != excludeID {
			count++
		}
	}
	return count, nil
}

func newUserTestServer(users UserStore) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Users: users})
}

func userRequest(method, path, body string, domain, role string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req = authorizeTestRequestWith(req, domain, role, "")
	return req
}

func TestUserCRUD(t *testing.T) {
	users := newFakeUserStore()
	if err := users.CreateUser(context.Background(), store.User{
		Domain: testDomain, Username: "admin", PasswordHash: "x", Role: store.UserRoleAdmin, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	s := newUserTestServer(users)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPost, "/api/v1/users",
		`{"username":"alice","password":"Pwd#12345","display_name":"Alice","role":"agent","primary_device_number":"1001"}`,
		testDomain, "admin"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "password_hash") {
		t.Fatalf("password hash leaked: %s", rec.Body.String())
	}
	var created userResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.Username != "alice" || created.Domain != testDomain || created.Revision != 1 {
		t.Fatalf("unexpected user: %+v", created)
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodGet, "/api/v1/users", "", testDomain, "admin"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"username":"alice"`) {
		t.Fatalf("list status=%d body=%s", rec.Code, rec.Body.String())
	}

	path := "/api/v1/users/" + strconv.FormatUint(created.ID, 10)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPut, path,
		`{"display_name":"Alice 2","enabled":true,"revision":1}`, testDomain, "admin"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"display_name":"Alice 2"`) {
		t.Fatalf("update status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPut, path,
		`{"display_name":"stale","revision":1}`, testDomain, "admin"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("stale update status = %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodDelete, path, "", testDomain, "admin"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUserStoreRequiresAdmin(t *testing.T) {
	s := newUserTestServer(newFakeUserStore())
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodGet, "/api/v1/users", "", testDomain, "agent"))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("agent list status = %d", rec.Code)
	}
}

func TestUserDomainIsolation(t *testing.T) {
	users := newFakeUserStore()
	if err := users.CreateUser(context.Background(), store.User{
		Domain: testDomainAlt, Username: "bob", PasswordHash: "x", Role: store.UserRoleAdmin, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	s := newUserTestServer(users)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodGet, "/api/v1/users/1", "", testDomain, "admin"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("cross-domain get status = %d", rec.Code)
	}
}

func TestUserSelfProtectionAndLastAdmin(t *testing.T) {
	users := newFakeUserStore()
	if err := users.CreateUser(context.Background(), store.User{
		Domain: testDomain, Username: "admin", PasswordHash: "x", Role: store.UserRoleAdmin, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	s := newUserTestServer(users)

	// Principal user id is 1 (the first created admin).
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodDelete, "/api/v1/users/1", "", testDomain, "admin"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self delete status = %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPut, "/api/v1/users/1",
		`{"enabled":false,"revision":1}`, testDomain, "admin"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("self disable status = %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPut, "/api/v1/users/1",
		`{"role":"agent","revision":1}`, testDomain, "admin"))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "LAST_ADMIN") {
		t.Fatalf("last admin demotion status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUserExtensionValidation(t *testing.T) {
	users := newFakeUserStore()
	devices := newFakeDeviceStore()
	devices.devices[deviceKey(testDomain, "1001")] = store.Device{Domain: testDomain, Number: "1001", Enabled: true}
	devices.devices[deviceKey(testDomain, "1002")] = store.Device{Domain: testDomain, Number: "1002", Enabled: false}
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := New(Deps{Config: cfg, Logger: logger, Users: users, Devices: devices})

	create := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req = authorizeTestRequest(req, testDomain)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}

	if rec := create(`{"username":"missing-ext","password":"Pwd#12345","primary_device_number":"9999"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("missing extension status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := create(`{"username":"disabled-ext","password":"Pwd#12345","primary_device_number":"1002"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("disabled extension status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := create(`{"username":"alice","password":"Pwd#12345","primary_device_number":"1001"}`); rec.Code != http.StatusCreated {
		t.Fatalf("valid extension status = %d: %s", rec.Code, rec.Body.String())
	}
	if rec := create(`{"username":"bob","password":"Pwd#12345","primary_device_number":"1001"}`); rec.Code != http.StatusConflict {
		t.Fatalf("duplicate extension status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUserDuplicate(t *testing.T) {
	users := newFakeUserStore()
	if err := users.CreateUser(context.Background(), store.User{
		Domain: testDomain, Username: "alice", PasswordHash: "x", Role: store.UserRoleAgent, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	s := newUserTestServer(users)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPost, "/api/v1/users",
		`{"username":"alice","password":"Pwd#12345"}`, testDomain, "admin"))
	if rec.Code != http.StatusConflict {
		t.Fatalf("duplicate status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUserUpdateMissing(t *testing.T) {
	s := newUserTestServer(newFakeUserStore())
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, userRequest(http.MethodPut, "/api/v1/users/99",
		`{"display_name":"x","revision":1}`, testDomain, "admin"))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing update status = %d", rec.Code)
	}
}
