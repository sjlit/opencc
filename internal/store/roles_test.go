package store

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"testing"
	"time"
)

func TestRoleLifecyclePermissionsAndLastManager(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("role-test-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, "DELETE FROM users WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	role := Role{Domain: domain, Code: "ops", Name: "运营", Permissions: []string{"monitor.listen"}}
	if err := st.Roles().CreateRole(ctx, role); err != nil {
		t.Fatal(err)
	}
	created, err := st.Roles().GetRoleByCode(ctx, domain, "ops")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"monitor.listen", "monitor.agent.view", "monitor.call.view"} {
		if !containsString(created.Permissions, want) {
			t.Fatalf("role permissions %v missing %s", created.Permissions, want)
		}
	}
	if err := st.Roles().CreateRole(ctx, role); !errors.Is(err, ErrRoleCodeExists) {
		t.Fatalf("duplicate role error = %v", err)
	}

	user := User{Domain: domain, Username: "role-user", PasswordHash: "x", RoleID: created.ID, Enabled: true}
	if err := st.Users().CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.Users().GetUserByUsername(ctx, user.Username)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.RoleCode != "ops" || loaded.RoleName != "运营" {
		t.Fatalf("user role summary = %+v", loaded)
	}
	if err := st.Roles().DeleteRole(ctx, created.ID); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("delete role in use error = %v", err)
	}

	managerRole := Role{Domain: domain, Code: "manager", Name: "权限管理", Permissions: []string{"organize.role.edit"}}
	if err := st.Roles().CreateRole(ctx, managerRole); err != nil {
		t.Fatal(err)
	}
	manager, err := st.Roles().GetRoleByCode(ctx, domain, "manager")
	if err != nil {
		t.Fatal(err)
	}
	managerUser := User{Domain: domain, Username: "role-manager", PasswordHash: "x", RoleID: manager.ID, Enabled: true}
	if err := st.Users().CreateUser(ctx, managerUser); err != nil {
		t.Fatal(err)
	}
	// Removing the last role manager permission must be rejected.
	manager.Permissions = []string{"monitor.realtime.view"}
	if err := st.Roles().UpdateRole(ctx, *manager); !errors.Is(err, ErrLastRoleManager) {
		t.Fatalf("remove last manager error = %v", err)
	}
	manager, err = st.Roles().GetRole(ctx, manager.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Roles().UpdateRole(ctx, Role{
		ID: manager.ID, Domain: domain, Code: "manager", Name: "权限管理", Revision: manager.Revision,
		Permissions: []string{"organize.role.edit", "monitor.realtime.view"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Roles().DeleteRole(ctx, created.ID); !errors.Is(err, ErrRoleInUse) {
		t.Fatalf("delete in-use role error = %v", err)
	}
}

func TestDepartmentTreeMoveFilterAndDeleteGuards(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("dept-test-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, "DELETE FROM users WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		if depts, err := st.Departments().ListDepartments(cleanupCtx, domain); err == nil {
			sort.Slice(depts, func(i, j int) bool { return len(depts[i].Path) > len(depts[j].Path) })
			for _, dept := range depts {
				_ = st.Departments().DeleteDepartment(cleanupCtx, dept.ID)
			}
		}
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	if err := st.Departments().CreateDepartment(ctx, Department{Domain: domain, Name: "总部", Sort: 1}); err != nil {
		t.Fatal(err)
	}
	depts, err := st.Departments().ListDepartments(ctx, domain)
	if err != nil || len(depts) != 1 {
		t.Fatalf("root departments = %+v err=%v", depts, err)
	}
	root := depts[0]
	if err := st.Departments().CreateDepartment(ctx, Department{Domain: domain, ParentID: &root.ID, Name: "一组"}); err != nil {
		t.Fatal(err)
	}
	depts, _ = st.Departments().ListDepartments(ctx, domain)
	var child Department
	for _, dept := range depts {
		if dept.ParentID != nil && *dept.ParentID == root.ID {
			child = dept
		}
	}
	if child.ID == 0 || child.Path != root.Path+fmt.Sprintf("%d/", child.ID) {
		t.Fatalf("child department path = %+v", child)
	}
	if err := st.Departments().CreateDepartment(ctx, Department{Domain: domain, ParentID: &root.ID, Name: "一组"}); !errors.Is(err, ErrDepartmentNameExists) {
		t.Fatalf("duplicate sibling error = %v", err)
	}

	roleID := defaultTestRoleID(t, st, domain)
	if err := st.Users().CreateUser(ctx, User{
		Domain: domain, Username: "dept-user", PasswordHash: "x", RoleID: roleID,
		DepartmentID: &child.ID, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Departments().CreateDepartment(ctx, Department{Domain: domain, ParentID: &child.ID, Name: "一组-A"}); err != nil {
		t.Fatal(err)
	}
	// Include children filter finds the user under the root department.
	users, total, err := st.Users().ListUsersPage(ctx, UserListFilter{
		Domain: domain, DepartmentID: root.ID, IncludeChildren: true, Limit: 20,
	})
	if err != nil || total != 1 || len(users) != 1 {
		t.Fatalf("department subtree users = %+v total=%d err=%v", users, total, err)
	}
	users, total, err = st.Users().ListUsersPage(ctx, UserListFilter{Domain: domain, DepartmentID: root.ID, Limit: 20})
	if err != nil || total != 0 || len(users) != 0 {
		t.Fatalf("exact department users = %+v total=%d err=%v", users, total, err)
	}
	if err := st.Departments().DeleteDepartment(ctx, root.ID); !errors.Is(err, ErrDepartmentHasChildren) {
		t.Fatalf("delete parent with children error = %v", err)
	}
	if err := st.Departments().DeleteDepartment(ctx, child.ID); !errors.Is(err, ErrDepartmentHasChildren) {
		t.Fatalf("delete child with grandchild error = %v", err)
	}
	// Moving root under its descendant must fail.
	moved, _ := st.Departments().GetDepartment(ctx, root.ID)
	moved.ParentID = &child.ID
	if err := st.Departments().UpdateDepartment(ctx, *moved); !errors.Is(err, ErrDepartmentCycle) {
		t.Fatalf("department cycle error = %v", err)
	}
}

func TestRoleRepositoryRequiresPageView(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	st := openTestStore(t, ctx)
	domain := fmt.Sprintf("role-view-test-%d.example.com", time.Now().UnixNano())
	ensureTestDomain(t, st, domain)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanupCancel()
		testExec(t, st, cleanupCtx, "DELETE FROM roles WHERE domain = ?", domain)
		testExec(t, st, cleanupCtx, "DELETE FROM domains WHERE name = ?", domain)
	})

	if err := st.Roles().CreateRole(ctx, Role{Domain: domain, Code: "empty", Name: "空角色", Permissions: nil}); !errors.Is(err, ErrRoleRequiresPageView) {
		t.Fatalf("create empty role error = %v", err)
	}
	role := Role{Domain: domain, Code: "view", Name: "查看", Permissions: []string{"monitor.realtime.view"}}
	if err := st.Roles().CreateRole(ctx, role); err != nil {
		t.Fatal(err)
	}
	created, err := st.Roles().GetRoleByCode(ctx, domain, "view")
	if err != nil {
		t.Fatal(err)
	}
	// A permission removed from the catalog may still exist as a stale row;
	// it must not be surfaced to the API or block a later role save.
	if err := st.GORM().Exec(
		"INSERT INTO role_permissions (role_id, permission_code) VALUES (?, ?)",
		created.ID, "setting.queue.members",
	).Error; err != nil {
		t.Fatal(err)
	}
	loaded, err := st.Roles().GetRole(ctx, created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if containsString(loaded.Permissions, "setting.queue.members") {
		t.Fatalf("stale permission leaked: %v", loaded.Permissions)
	}
	if err := st.Roles().UpdateRole(ctx, Role{
		ID: created.ID, Domain: domain, Code: "view", Name: "查看",
		Revision: created.Revision, Permissions: []string{"unknown.code"},
	}); err == nil {
		t.Fatal("unknown permission accepted")
	}
	if err := st.Roles().UpdateRole(ctx, Role{
		ID: created.ID, Domain: domain, Code: "view", Name: "查看",
		Revision: created.Revision, Permissions: nil,
	}); !errors.Is(err, ErrRoleRequiresPageView) {
		t.Fatalf("update empty role error = %v", err)
	}
}
