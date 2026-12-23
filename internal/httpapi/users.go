package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

var usernamePattern = regexp.MustCompile(`^[A-Za-z0-9_.@+-]{1,64}$`)

type userCreateBody struct {
	Username            string `json:"username"`
	Password            string `json:"password"`
	DisplayName         string `json:"display_name"`
	Role                string `json:"role"`
	PrimaryDeviceNumber string `json:"primary_device_number"`
	ACDEnabled          *bool  `json:"acd_enabled"`
	Enabled             *bool  `json:"enabled"`
}

type userUpdateBody struct {
	DisplayName         *string `json:"display_name"`
	Password            *string `json:"password"`
	Role                *string `json:"role"`
	PrimaryDeviceNumber *string `json:"primary_device_number"`
	ACDEnabled          *bool   `json:"acd_enabled"`
	Enabled             *bool   `json:"enabled"`
	Revision            *uint64 `json:"revision"`
}

type userResponse struct {
	ID                  uint64     `json:"id"`
	Domain              string     `json:"domain"`
	Username            string     `json:"username"`
	DisplayName         string     `json:"display_name,omitempty"`
	Role                string     `json:"role"`
	PrimaryDeviceNumber string     `json:"primary_device_number,omitempty"`
	ACDEnabled          bool       `json:"acd_enabled"`
	Enabled             bool       `json:"enabled"`
	Revision            uint64     `json:"revision"`
	LastLoginAt         *time.Time `json:"last_login_at,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	if _, ok := s.requireAdmin(w, r); !ok {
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
	users, total, err := s.users.ListUsersPage(r.Context(), store.UserListFilter{
		Domain:  domain,
		Query:   queryString(r, "q"),
		Role:    queryString(r, "role"),
		Enabled: enabled,
		Limit:   limit,
		Offset:  offset,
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
	if _, ok := s.requireAdmin(w, r); !ok {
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
	role := queryString(r, "role")
	users, total, err := s.users.ListUsersPage(r.Context(), store.UserListFilter{
		Domain: domain, Query: queryString(r, "q"), Role: role, Enabled: enabled, Limit: limit, Offset: offset,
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
		items = append(items, userOptionItem{
			Value: user.ID, Label: label, Enabled: user.Enabled, ACDEnabled: user.ACDEnabled,
			Role: user.Role, Username: user.Username, DisplayName: user.DisplayName,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleUser(w http.ResponseWriter, r *http.Request) {
	if s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "USER_STORE_UNAVAILABLE", "user store is not configured", requestID(r.Context()))
		return
	}
	if _, ok := s.requireAdmin(w, r); !ok {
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
	if _, ok := s.requireAdmin(w, r); !ok {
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
	role, err := normalizeUserRole(body.Role, store.UserRoleAgent)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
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
	} else {
		acdEnabled = role == store.UserRoleAgent
	}
	user := store.User{
		Domain:              domain,
		Username:            username,
		DisplayName:         displayName,
		PasswordHash:        hash,
		Role:                role,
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
	principal, ok := s.requireAdmin(w, r)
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
	wasRole := user.Role
	wasEnabled := user.Enabled
	if body.DisplayName != nil {
		user.DisplayName = strings.TrimSpace(*body.DisplayName)
		if len(user.DisplayName) > 128 {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "display_name is too long", requestID(r.Context()))
			return
		}
	}
	if body.Role != nil {
		role, err := normalizeUserRole(*body.Role, user.Role)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
			return
		}
		user.Role = role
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
	// Everything above validates without side effects. From here, a request
	// that strips ACD eligibility must be rejected while an assignment is
	// active, before anything is written.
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
	// Revoke ACD eligibility in the registry before committing, so no new
	// assignment can start in the window before the post-write logout.
	// Rolled back if the write below fails.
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
	// Password changes must revoke other sessions before mutating the hash.
	// If revocation fails we abort, so an old session can never survive a
	// password reset. Disable does not need this ordering because the auth
	// middleware checks enabled=1 on every request.
	// NOTE: this is the one side effect that deliberately stays before the
	// database write (security): if UpdateUser then fails, sessions are gone
	// but the password itself is unchanged.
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
	if err := s.users.UpdateUser(r.Context(), *user); err != nil {
		restoreACD()
		s.writeUserError(w, r, err)
		return
	}
	// The write committed: apply agent side effects now.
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
	roleChanged := user.Role != wasRole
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

// logoutAgent ends the agent runtime session after a user update revoked ACD
// eligibility. Eligibility was already revoked in the registry before the
// write, so a busy result here can only come from a call that predates the
// revocation; the update itself has committed either way.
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
	principal, ok := s.requireAdmin(w, r)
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
	if err := s.users.DeleteUser(r.Context(), user.ID); err != nil {
		s.writeUserError(w, r, err)
		return
	}
	s.notifyDirectoryChanged(domain)
	s.disconnectPushUser(user.ID, "", "account_deleted")
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, nil)
}

func (s *Server) loadDomainUser(w http.ResponseWriter, r *http.Request, domain string) (*store.User, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid user id", requestID(r.Context()))
		return nil, false
	}
	user, err := s.users.GetUserByID(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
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
	case errors.Is(err, store.ErrUserNotFound):
		writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
	case errors.Is(err, store.ErrUserExists):
		writeError(w, http.StatusConflict, "USER_EXISTS", "username already exists", requestID(r.Context()))
	case errors.Is(err, store.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "USER_REVISION_CONFLICT", "user was modified by another request", requestID(r.Context()))
	case errors.Is(err, store.ErrLastAdmin):
		writeError(w, http.StatusConflict, "LAST_ADMIN", "at least one enabled administrator is required", requestID(r.Context()))
	case errors.Is(err, store.ErrUserPrimaryDeviceTaken):
		writeError(w, http.StatusConflict, "PRIMARY_DEVICE_IN_USE", "primary device is already bound to another user", requestID(r.Context()))
	case errors.Is(err, store.ErrDomainNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrDeviceNotFound):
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
		if errors.Is(err, store.ErrDeviceNotFound) {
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

func normalizeUserRole(raw, fallback string) (string, error) {
	role := strings.ToLower(strings.TrimSpace(raw))
	if role == "" {
		role = fallback
	}
	switch role {
	case store.UserRoleAdmin, store.UserRoleSupervisor, store.UserRoleAgent:
		return role, nil
	default:
		return "", errors.New("role must be admin, supervisor or agent")
	}
}

func userResponseFrom(user store.User) userResponse {
	return userResponse{
		ID:                  user.ID,
		Domain:              user.Domain,
		Username:            user.Username,
		DisplayName:         user.DisplayName,
		Role:                user.Role,
		PrimaryDeviceNumber: user.PrimaryDeviceNumber,
		ACDEnabled:          user.ACDEnabled,
		Enabled:             user.Enabled,
		Revision:            user.Revision,
		LastLoginAt:         user.LastLoginAt,
		CreatedAt:           user.CreatedAt,
		UpdatedAt:           user.UpdatedAt,
	}
}
