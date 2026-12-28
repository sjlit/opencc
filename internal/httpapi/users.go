package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/routing"
	"github.com/sjlit/opencc/internal/telephony"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.@+-]{1,64}$`)

type optionalUint64 struct {
	Set   bool
	Value *uint64
}

func (o *optionalUint64) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		o.Value = nil
		return nil
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err == nil {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			o.Value = nil
			return nil
		}
		n, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return errors.New("invalid id")
		}
		o.Value = &n
		return nil
	}
	var n uint64
	if err := json.Unmarshal(trimmed, &n); err != nil {
		return errors.New("invalid id")
	}
	o.Value = &n
	return nil
}

func uintFromQuery(r *http.Request, key string) (uint64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(key))
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return value, nil
}

type roleRefResponse struct {
	ID   uint64 `json:"id"`
	Code string `json:"code"`
	Name string `json:"name"`
}

type departmentRefResponse struct {
	ID   uint64 `json:"id"`
	Name string `json:"name"`
}

type userCreateBody struct {
	Username            string  `json:"username"`
	Password            string  `json:"password"`
	DisplayName         string  `json:"display_name"`
	RoleID              uint64  `json:"role_id"`
	DepartmentID        *uint64 `json:"department_id"`
	PrimaryDeviceNumber string  `json:"primary_device_number"`
	ACDEnabled          *bool   `json:"acd_enabled"`
	Enabled             *bool   `json:"enabled"`
}

type userUpdateBody struct {
	DisplayName         *string        `json:"display_name"`
	Password            *string        `json:"password"`
	RoleID              *uint64        `json:"role_id"`
	DepartmentID        optionalUint64 `json:"department_id"`
	PrimaryDeviceNumber *string        `json:"primary_device_number"`
	ACDEnabled          *bool          `json:"acd_enabled"`
	Enabled             *bool          `json:"enabled"`
	Revision            *uint64        `json:"revision"`
}

type userResponse struct {
	ID                  uint64                 `json:"id"`
	Domain              string                 `json:"domain"`
	Username            string                 `json:"username"`
	DisplayName         string                 `json:"display_name,omitempty"`
	RoleID              uint64                 `json:"role_id"`
	Role                roleRefResponse        `json:"role"`
	DepartmentID        *uint64                `json:"department_id,omitempty"`
	Department          *departmentRefResponse `json:"department,omitempty"`
	PrimaryDeviceNumber string                 `json:"primary_device_number,omitempty"`
	ACDEnabled          bool                   `json:"acd_enabled"`
	Enabled             bool                   `json:"enabled"`
	Revision            uint64                 `json:"revision"`
	LastLoginAt         *time.Time             `json:"last_login_at,omitempty"`
	CreatedAt           time.Time              `json:"created_at"`
	UpdatedAt           time.Time              `json:"updated_at"`
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	roleID, err := uintFromQuery(r, "role_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	departmentID, err := uintFromQuery(r, "department_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	includeChildren, err := queryBool(r, "include_children")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	users, total, err := s.users.ListUsersPage(r.Context(), identity.UserListFilter{
		Domain:          domain,
		Query:           queryString(r, "q"),
		RoleID:          roleID,
		DepartmentID:    departmentID,
		IncludeChildren: includeChildren != nil && *includeChildren,
		Enabled:         enabled,
		Limit:           limit,
		Offset:          offset,
	})
	if err != nil {
		s.writeUserError(w, r, err)
		return
	}
	result := make([]userResponse, 0, len(users))
	for _, user := range users {
		result = append(result, userResponseFrom(user))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleUserOptions(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	limit, offset, err := parseOptionPage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	roleID, err := uintFromQuery(r, "role_id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	users, total, err := s.users.ListUsersPage(r.Context(), identity.UserListFilter{
		Domain: domain, Query: queryString(r, "q"), RoleID: roleID, Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeUserError(w, r, err)
		return
	}
	items := make([]userOptionItem, 0, len(users))
	for _, user := range users {
		label := user.DisplayName
		if label == "" {
			label = user.Username
		}
		if user.DisplayName != "" {
			label = user.DisplayName + " (" + user.Username + ")"
		}
		items = append(items, userOptionItemFromUser(user, label))
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleUser(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	user, ok := s.loadDomainUser(w, r, domain)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, userResponseFrom(*user))
}

func (s *Server) handleUserCreate(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body userCreateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	username := strings.TrimSpace(body.Username)
	if !usernamePattern.MatchString(username) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid username", requestID(r.Context()))
		return
	}
	if body.RoleID == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "role_id is required", requestID(r.Context()))
		return
	}
	var departmentID *uint64
	if body.DepartmentID != nil && *body.DepartmentID > 0 {
		value := *body.DepartmentID
		departmentID = &value
	}
	primaryDeviceNumber := strings.TrimSpace(body.PrimaryDeviceNumber)
	if primaryDeviceNumber != "" && !deviceNumberPattern.MatchString(primaryDeviceNumber) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid primary_device_number", requestID(r.Context()))
		return
	}
	if !s.validatePrimaryDevice(w, r, domain, primaryDeviceNumber) {
		return
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if len(displayName) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "display_name is too long", requestID(r.Context()))
		return
	}
	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	acdEnabled := false
	if body.ACDEnabled != nil {
		acdEnabled = *body.ACDEnabled
	}
	user := identity.User{
		Domain:              domain,
		Username:            username,
		DisplayName:         displayName,
		PasswordHash:        hash,
		RoleID:              body.RoleID,
		DepartmentID:        departmentID,
		PrimaryDeviceNumber: primaryDeviceNumber,
		ACDEnabled:          acdEnabled,
		Enabled:             enabled,
	}
	if err := s.users.CreateUser(r.Context(), user); err != nil {
		s.writeUserError(w, r, err)
		return
	}
	s.notifyDirectoryChanged(domain)
	created, err := s.users.GetUserByUsername(r.Context(), username)
	if err != nil {
		s.writeUserError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, userResponseFrom(*created))
}

func (s *Server) handleUserUpdate(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	user, ok := s.loadDomainUser(w, r, domain)
	if !ok {
		return
	}
	var body userUpdateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Revision == nil || *body.Revision == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "revision is required", requestID(r.Context()))
		return
	}
	passwordChanged := false
	wasACDEnabled := user.ACDEnabled
	wasRoleID := user.RoleID
	wasEnabled := user.Enabled
	if body.DisplayName != nil {
		user.DisplayName = strings.TrimSpace(*body.DisplayName)
		if len(user.DisplayName) > 128 {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "display_name is too long", requestID(r.Context()))
			return
		}
	}
	if body.RoleID != nil {
		if *body.RoleID == 0 {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "role_id is required", requestID(r.Context()))
			return
		}
		user.RoleID = *body.RoleID
	}
	if body.DepartmentID.Set {
		if body.DepartmentID.Value == nil || *body.DepartmentID.Value == 0 {
			user.DepartmentID = nil
		} else {
			value := *body.DepartmentID.Value
			user.DepartmentID = &value
		}
	}
	if body.PrimaryDeviceNumber != nil {
		number := strings.TrimSpace(*body.PrimaryDeviceNumber)
		if number != "" && !deviceNumberPattern.MatchString(number) {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid primary_device_number", requestID(r.Context()))
			return
		}
		if !s.validatePrimaryDevice(w, r, domain, number) {
			return
		}
		user.PrimaryDeviceNumber = number
	}
	if body.ACDEnabled != nil {
		user.ACDEnabled = *body.ACDEnabled
	}
	if body.Password != nil {
		hash, err := auth.HashPassword(*body.Password)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
			return
		}
		user.PasswordHash = hash
		passwordChanged = true
	}
	wantsDisable := body.Enabled != nil && !*body.Enabled
	acdDisable := body.ACDEnabled != nil && !*body.ACDEnabled && wasACDEnabled
	revokesACD := wantsDisable || acdDisable
	if revokesACD && s.calls != nil {
		if info, ok := s.calls.Devices().AgentInfo(domain, user.ID); ok && info.Assignment != nil {
			writeError(w, http.StatusConflict, "USER_BUSY", "user has an active ACD assignment", requestID(r.Context()))
			return
		}
	}
	disabled := false
	if body.Enabled != nil {
		if user.ID == principal.UserID && !*body.Enabled {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "cannot disable your own account", requestID(r.Context()))
			return
		}
		if user.Enabled && !*body.Enabled {
			disabled = true
		}
		user.Enabled = *body.Enabled
	}
	acdRevoked := false
	if revokesACD && s.calls != nil && s.calls.Devices() != nil {
		if !s.calls.Devices().DisableAgentACD(domain, user.ID) {
			writeError(w, http.StatusConflict, "USER_BUSY", "user has an active ACD assignment", requestID(r.Context()))
			return
		}
		acdRevoked = true
	}
	restoreACD := func() {
		if acdRevoked && s.calls != nil && s.calls.Devices() != nil {
			s.calls.Devices().RestoreAgentACD(domain, user.ID)
		}
	}
	exceptSession := ""
	if user.ID == principal.UserID {
		exceptSession = principal.SessionID
	}
	if passwordChanged && s.authService != nil {
		if err := s.authService.RevokeUserSessions(r.Context(), user.ID, exceptSession); err != nil {
			restoreACD()
			s.logger.Error("revoke user sessions failed", "user_id", user.ID, "error", err)
			writeError(w, http.StatusInternalServerError, "USER_STORE_ERROR", "failed to revoke user sessions", requestID(r.Context()))
			return
		}
	}
	user.Revision = *body.Revision
	if s.authService != nil {
		s.authService.InvalidateUser(user.ID)
	}
	if err := s.users.UpdateUser(r.Context(), *user); err != nil {
		restoreACD()
		s.writeUserError(w, r, err)
		return
	}
	if s.authService != nil {
		s.authService.InvalidateUser(user.ID)
	}
	if revokesACD {
		s.logoutAgent(r, domain, user.ID)
	} else if user.Enabled && user.ACDEnabled && s.calls != nil && s.calls.Devices() != nil {
		s.calls.Devices().RestoreAgentACD(domain, user.ID)
	}
	if disabled && s.authService != nil {
		if err := s.authService.RevokeUserSessions(r.Context(), user.ID, exceptSession); err != nil {
			s.logger.Warn("revoke disabled user sessions failed", "user_id", user.ID, "error", err)
		}
	}
	s.notifyDirectoryChanged(domain)
	roleChanged := user.RoleID != wasRoleID
	enabledChanged := user.Enabled != wasEnabled
	switch {
	case roleChanged || (wasEnabled && !user.Enabled):
		s.disconnectPushUser(user.ID, "", "account_changed")
	case passwordChanged:
		except := ""
		if user.ID == principal.UserID {
			except = principal.SessionID
		}
		s.disconnectPushUser(user.ID, except, "password_changed")
	case enabledChanged:
		s.disconnectPushUser(user.ID, "", "account_changed")
	}
	updated, err := s.users.GetUserByID(r.Context(), user.ID)
	if err != nil {
		s.writeUserError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, userResponseFrom(*updated))
}

func (s *Server) logoutAgent(r *http.Request, domain string, userID uint64) {
	if s.calls == nil || s.deviceControl == nil {
		return
	}
	info, ok := s.calls.Devices().AgentInfo(domain, userID)
	if !ok || info.CurrentDeviceNumber == "" {
		return
	}
	if _, err := s.deviceControl.AgentLogout(r.Context(), domain, userID); err != nil &&
		!errors.Is(err, telephony.ErrAgentBusy) && !errors.Is(err, telephony.ErrUserBusy) {
		s.logger.Warn("agent logout after user change failed", "user_id", userID, "error", err)
	}
}

func (s *Server) handleUserDelete(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	user, ok := s.loadDomainUser(w, r, domain)
	if !ok {
		return
	}
	if user.ID == principal.UserID {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "cannot delete your own account", requestID(r.Context()))
		return
	}
	if s.calls != nil {
		if info, ok := s.calls.Devices().AgentInfo(domain, user.ID); ok && (info.Assignment != nil || info.CurrentDeviceNumber != "") {
			writeError(w, http.StatusConflict, "USER_BUSY", "user is logged in or assigned", requestID(r.Context()))
			return
		}
	}
	if s.authService != nil {
		s.authService.InvalidateUser(user.ID)
	}
	if err := s.users.DeleteUser(r.Context(), user.ID); err != nil {
		s.writeUserError(w, r, err)
		return
	}
	if s.authService != nil {
		s.authService.InvalidateUser(user.ID)
	}
	s.notifyDirectoryChanged(domain)
	s.disconnectPushUser(user.ID, "", "account_deleted")
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, nil)
}

func (s *Server) loadDomainUser(w http.ResponseWriter, r *http.Request, domain string) (*identity.User, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid user id", requestID(r.Context()))
		return nil, false
	}
	user, err := s.users.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, identity.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
			return nil, false
		}
		s.writeUserError(w, r, err)
		return nil, false
	}
	if telephony.NormalizeDomain(user.Domain) != domain {
		writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
		return nil, false
	}
	return user, true
}

func (s *Server) writeUserError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
	case errors.Is(err, identity.ErrUserExists):
		writeError(w, http.StatusConflict, "USER_EXISTS", "username already exists", requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "USER_REVISION_CONFLICT", "user was modified by another request", requestID(r.Context()))
	case errors.Is(err, identity.ErrLastRoleManager):
		writeError(w, http.StatusConflict, "LAST_ROLE_MANAGER", "at least one enabled user must retain organize.role.edit", requestID(r.Context()))
	case errors.Is(err, identity.ErrUserPrimaryDeviceTaken):
		writeError(w, http.StatusConflict, "PRIMARY_DEVICE_IN_USE", "primary device is already bound to another user", requestID(r.Context()))
	case errors.Is(err, identity.ErrRoleNotFound):
		writeError(w, http.StatusBadRequest, "ROLE_NOT_FOUND", "role not found in domain", requestID(r.Context()))
	case errors.Is(err, identity.ErrDepartmentNotFound):
		writeError(w, http.StatusBadRequest, "DEPARTMENT_NOT_FOUND", "department not found in domain", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrDeviceNotFound):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "device not found", requestID(r.Context()))
	default:
		s.logger.Error("user operation failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "USER_STORE_ERROR", "user operation failed", requestID(r.Context()))
	}
}

func (s *Server) validatePrimaryDevice(w http.ResponseWriter, r *http.Request, domain, number string) bool {
	if number == "" || s.devices == nil {
		return true
	}
	device, err := s.devices.GetDevice(r.Context(), domain, number)
	if err != nil {
		if errors.Is(err, routing.ErrDeviceNotFound) {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "device not found", requestID(r.Context()))
			return false
		}
		s.writeDeviceError(w, r, err)
		return false
	}
	if !device.Enabled {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "device is disabled", requestID(r.Context()))
		return false
	}
	return true
}

func userResponseFrom(user identity.User) userResponse {
	resp := userResponse{
		ID:                  user.ID,
		Domain:              user.Domain,
		Username:            user.Username,
		DisplayName:         user.DisplayName,
		RoleID:              user.RoleID,
		Role:                roleRefResponse{ID: user.RoleID, Code: user.RoleCode, Name: user.RoleName},
		DepartmentID:        user.DepartmentID,
		PrimaryDeviceNumber: user.PrimaryDeviceNumber,
		ACDEnabled:          user.ACDEnabled,
		Enabled:             user.Enabled,
		Revision:            user.Revision,
		LastLoginAt:         user.LastLoginAt,
		CreatedAt:           user.CreatedAt,
		UpdatedAt:           user.UpdatedAt,
	}
	if user.DepartmentID != nil {
		id := *user.DepartmentID
		resp.Department = &departmentRefResponse{ID: id, Name: user.DepartmentName}
	}
	return resp
}

func userOptionItemFromUser(user identity.User, label string) userOptionItem {
	item := userOptionItem{
		Value: user.ID, Label: label, Enabled: user.Enabled, ACDEnabled: user.ACDEnabled,
		RoleID: user.RoleID, Role: roleRefResponse{ID: user.RoleID, Code: user.RoleCode, Name: user.RoleName},
		DepartmentID: user.DepartmentID, Username: user.Username, DisplayName: user.DisplayName,
	}
	if user.DepartmentID != nil {
		id := *user.DepartmentID
		item.Department = &departmentRefResponse{ID: id, Name: user.DepartmentName}
	}
	return item
}
