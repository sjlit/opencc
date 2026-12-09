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
	Username    string `json:"username"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Extension   string `json:"extension"`
	Enabled     *bool  `json:"enabled"`
}

type userUpdateBody struct {
	DisplayName *string `json:"display_name"`
	Password    *string `json:"password"`
	Role        *string `json:"role"`
	Extension   *string `json:"extension"`
	Enabled     *bool   `json:"enabled"`
	Version     *uint64 `json:"version"`
}

type userResponse struct {
	ID          uint64     `json:"id"`
	Domain      string     `json:"domain"`
	Username    string     `json:"username"`
	DisplayName string     `json:"display_name,omitempty"`
	Role        string     `json:"role"`
	Extension   string     `json:"extension,omitempty"`
	Enabled     bool       `json:"enabled"`
	Version     uint64     `json:"version"`
	LastLoginAt *time.Time `json:"last_login_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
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
	users, err := s.users.ListUsers(r.Context(), domain)
	if err != nil {
		s.writeUserError(w, r, err)
		return
	}
	result := make([]userResponse, 0, len(users))
	for _, user := range users {
		result = append(result, userResponseFrom(user))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": result})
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
	extension := strings.TrimSpace(body.Extension)
	if extension != "" && !deviceExtensionPattern.MatchString(extension) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid extension", requestID(r.Context()))
		return
	}
	if !s.validateUserExtension(w, r, domain, extension) {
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
	user := store.User{
		Domain:       domain,
		Username:     username,
		DisplayName:  displayName,
		PasswordHash: hash,
		Role:         role,
		Extension:    extension,
		Enabled:      enabled,
	}
	if err := s.users.CreateUser(r.Context(), user); err != nil {
		s.writeUserError(w, r, err)
		return
	}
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
	if body.Version == nil || *body.Version == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "version is required", requestID(r.Context()))
		return
	}
	passwordChanged := false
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
	if body.Extension != nil {
		extension := strings.TrimSpace(*body.Extension)
		if extension != "" && !deviceExtensionPattern.MatchString(extension) {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid extension", requestID(r.Context()))
			return
		}
		if !s.validateUserExtension(w, r, domain, extension) {
			return
		}
		user.Extension = extension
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
	// Password changes must revoke other sessions before mutating the hash.
	// If revocation fails we abort, so an old session can never survive a
	// password reset. Disable does not need this ordering because the auth
	// middleware checks enabled=1 on every request.
	exceptSession := ""
	if user.ID == principal.UserID {
		exceptSession = principal.SessionID
	}
	if passwordChanged && s.authService != nil {
		if err := s.authService.RevokeUserSessions(r.Context(), user.ID, exceptSession); err != nil {
			s.logger.Error("revoke user sessions failed", "user_id", user.ID, "error", err)
			writeError(w, http.StatusInternalServerError, "USER_STORE_ERROR", "failed to revoke user sessions", requestID(r.Context()))
			return
		}
	}
	user.Version = *body.Version
	if err := s.users.UpdateUser(r.Context(), *user); err != nil {
		s.writeUserError(w, r, err)
		return
	}
	if disabled && s.authService != nil {
		if err := s.authService.RevokeUserSessions(r.Context(), user.ID, exceptSession); err != nil {
			s.logger.Warn("revoke disabled user sessions failed", "user_id", user.ID, "error", err)
		}
	}
	updated, err := s.users.GetUserByID(r.Context(), user.ID)
	if err != nil {
		s.writeUserError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, userResponseFrom(*updated))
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
	if err := s.users.DeleteUser(r.Context(), user.ID); err != nil {
		s.writeUserError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	case errors.Is(err, store.ErrVersionConflict):
		writeError(w, http.StatusConflict, "USER_VERSION_CONFLICT", "user was modified by another request", requestID(r.Context()))
	case errors.Is(err, store.ErrLastAdmin):
		writeError(w, http.StatusConflict, "LAST_ADMIN", "at least one enabled administrator is required", requestID(r.Context()))
	case errors.Is(err, store.ErrUserExtensionTaken):
		writeError(w, http.StatusConflict, "EXTENSION_IN_USE", "extension is already bound to another user", requestID(r.Context()))
	default:
		s.logger.Error("user operation failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "USER_STORE_ERROR", "user operation failed", requestID(r.Context()))
	}
}

func (s *Server) validateUserExtension(w http.ResponseWriter, r *http.Request, domain, extension string) bool {
	if extension == "" || s.devices == nil {
		return true
	}
	device, err := s.devices.GetDevice(r.Context(), domain, extension)
	if err != nil {
		if errors.Is(err, store.ErrDeviceNotFound) {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "extension not found", requestID(r.Context()))
			return false
		}
		s.writeDeviceError(w, r, err)
		return false
	}
	if !device.Enabled {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "extension is disabled", requestID(r.Context()))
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
		ID:          user.ID,
		Domain:      user.Domain,
		Username:    user.Username,
		DisplayName: user.DisplayName,
		Role:        user.Role,
		Extension:   user.Extension,
		Enabled:     user.Enabled,
		Version:     user.Version,
		LastLoginAt: user.LastLoginAt,
		CreatedAt:   user.CreatedAt,
		UpdatedAt:   user.UpdatedAt,
	}
}
