package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/metrics"
)

type loginBody struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type refreshBody struct {
	RefreshToken string `json:"refresh_token"`
}

type passwordChangeBody struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

type authUserResponse struct {
	ID                  uint64                 `json:"id"`
	Domain              string                 `json:"domain"`
	Username            string                 `json:"username"`
	DisplayName         string                 `json:"display_name,omitempty"`
	RoleID              uint64                 `json:"role_id"`
	Role                roleRefResponse        `json:"role"`
	DepartmentID        *uint64                `json:"department_id,omitempty"`
	Department          *departmentRefResponse `json:"department,omitempty"`
	Permissions         []string               `json:"permissions"`
	PrimaryDeviceNumber string                 `json:"primary_device_number,omitempty"`
	Enabled             bool                   `json:"enabled"`
	LastLoginAt         *time.Time             `json:"last_login_at,omitempty"`
}

type tokenResponse struct {
	AccessToken      string           `json:"access_token"`
	TokenType        string           `json:"token_type"`
	ExpiresIn        int64            `json:"expires_in"`
	RefreshToken     string           `json:"refresh_token"`
	RefreshExpiresIn int64            `json:"refresh_expires_in"`
	User             authUserResponse `json:"user"`
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if s.authService == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication is not configured", requestID(r.Context()))
		return
	}
	var body loginBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	username := strings.TrimSpace(body.Username)
	if username == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "username and password are required", requestID(r.Context()))
		return
	}
	if s.cfg != nil && s.loginLimiter != nil {
		limit := s.cfg.Auth.LoginRateLimit
		if ip := s.clientIP(r); ip != "" {
			if ok, retry := s.loginLimiter.allow("login:ip:"+ip, limit.PerIPPerMinute, limit.Burst); !ok {
				metrics.Counter("auth_rate_limited_total", map[string]string{"dimension": "ip"}).Add(1)
				writeRateLimited(w, r, retry)
				return
			}
		}
		if ok, retry := s.loginLimiter.allow("login:user:"+strings.ToLower(username), limit.PerUsernamePerMinute, limit.Burst); !ok {
			metrics.Counter("auth_rate_limited_total", map[string]string{"dimension": "username"}).Add(1)
			writeRateLimited(w, r, retry)
			return
		}
	}
	user, pair, err := s.authService.Login(r.Context(), username, body.Password, auth.SessionMeta{
		UserAgent:  r.UserAgent(),
		RemoteAddr: r.RemoteAddr,
	})
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeError(w, http.StatusUnauthorized, "INVALID_CREDENTIALS", "invalid username or password", requestID(r.Context()))
			return
		}
		s.logger.Error("login failed", "error", err, "username", username, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUTH_ERROR", "login failed", requestID(r.Context()))
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.reset("login:user:" + strings.ToLower(username))
	}
	setAuditPrincipal(r, *user)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken:      pair.AccessToken,
		TokenType:        pair.TokenType,
		ExpiresIn:        pair.ExpiresIn,
		RefreshToken:     pair.RefreshToken,
		RefreshExpiresIn: pair.RefreshExpiresIn,
		User:             authUserFromStore(*user),
	})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if s.authService == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication is not configured", requestID(r.Context()))
		return
	}
	if s.cfg != nil && s.loginLimiter != nil {
		limit := s.cfg.Auth.LoginRateLimit
		if ip := s.clientIP(r); ip != "" {
			if ok, retry := s.loginLimiter.allow("refresh:ip:"+ip, limit.RefreshPerIPPerMinute, limit.Burst); !ok {
				metrics.Counter("auth_rate_limited_total", map[string]string{"dimension": "refresh_ip"}).Add(1)
				writeRateLimited(w, r, retry)
				return
			}
		}
	}
	var body refreshBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	user, pair, err := s.authService.Refresh(r.Context(), strings.TrimSpace(body.RefreshToken))
	if err != nil {
		if errors.Is(err, auth.ErrInvalidRefreshToken) {
			writeError(w, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "invalid or expired refresh token", requestID(r.Context()))
			return
		}
		s.logger.Error("refresh failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUTH_ERROR", "token refresh failed", requestID(r.Context()))
		return
	}
	setAuditPrincipal(r, *user)
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, tokenResponse{
		AccessToken:      pair.AccessToken,
		TokenType:        pair.TokenType,
		ExpiresIn:        pair.ExpiresIn,
		RefreshToken:     pair.RefreshToken,
		RefreshExpiresIn: pair.RefreshExpiresIn,
		User:             authUserFromStore(*user),
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	resp := authUserResponse{
		ID:                  principal.UserID,
		Domain:              principal.Domain,
		Username:            principal.Username,
		DisplayName:         principal.DisplayName,
		RoleID:              principal.RoleID,
		Role:                roleRefResponse{ID: principal.RoleID, Code: principal.RoleCode, Name: principal.RoleName},
		DepartmentID:        principal.DepartmentID,
		Permissions:         principal.PermissionCodes(),
		PrimaryDeviceNumber: principal.PrimaryDeviceNumber,
		Enabled:             principal.Enabled,
	}
	if principal.DepartmentID != nil {
		resp.Department = &departmentRefResponse{ID: *principal.DepartmentID, Name: principal.DepartmentName}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if s.authService == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	if err := s.authService.Logout(r.Context(), principal.SessionID); err != nil {
		s.logger.Error("logout failed", "error", err, "user_id", principal.UserID, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUTH_ERROR", "logout failed", requestID(r.Context()))
		return
	}
	s.disconnectPushSession(principal.SessionID, "logout")
	writeJSON(w, http.StatusOK, nil)
}

func (s *Server) handlePasswordChange(w http.ResponseWriter, r *http.Request) {
	if s.authService == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication is not configured", requestID(r.Context()))
		return
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	var body passwordChangeBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if err := auth.ValidatePassword(body.NewPassword); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	err := s.authService.ChangePassword(r.Context(), principal.UserID, principal.SessionID, body.OldPassword, body.NewPassword)
	if err != nil {
		if errors.Is(err, auth.ErrInvalidCredentials) {
			writeError(w, http.StatusBadRequest, "INVALID_OLD_PASSWORD", "old password is incorrect", requestID(r.Context()))
			return
		}
		if errors.Is(err, identity.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
			return
		}
		if errors.Is(err, configstate.ErrRevisionConflict) {
			writeError(w, http.StatusConflict, "USER_REVISION_CONFLICT", "user was modified by another request", requestID(r.Context()))
			return
		}
		s.logger.Error("change password failed", "error", err, "user_id", principal.UserID, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUTH_ERROR", "change password failed", requestID(r.Context()))
		return
	}
	s.disconnectPushUser(principal.UserID, principal.SessionID, "password_changed")
	writeJSON(w, http.StatusOK, nil)
}

func permissionSet(codes []string) map[string]struct{} {
	set := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		set[code] = struct{}{}
	}
	return set
}

func authUserFromStore(user identity.User) authUserResponse {
	permissions := user.Permissions
	if permissions == nil {
		permissions = []string{}
	}
	resp := authUserResponse{
		ID:                  user.ID,
		Domain:              user.Domain,
		Username:            user.Username,
		DisplayName:         user.DisplayName,
		RoleID:              user.RoleID,
		Role:                roleRefResponse{ID: user.RoleID, Code: user.RoleCode, Name: user.RoleName},
		DepartmentID:        user.DepartmentID,
		Permissions:         permissions,
		PrimaryDeviceNumber: user.PrimaryDeviceNumber,
		Enabled:             user.Enabled,
		LastLoginAt:         user.LastLoginAt,
	}
	if user.DepartmentID != nil {
		resp.Department = &departmentRefResponse{ID: *user.DepartmentID, Name: user.DepartmentName}
	}
	return resp
}

func setAuditPrincipal(r *http.Request, user identity.User) {
	auth.SetPrincipal(r.Context(), auth.Principal{
		UserID:              user.ID,
		Username:            user.Username,
		DisplayName:         user.DisplayName,
		Domain:              user.Domain,
		RoleID:              user.RoleID,
		RoleCode:            user.RoleCode,
		RoleName:            user.RoleName,
		DepartmentID:        user.DepartmentID,
		DepartmentName:      user.DepartmentName,
		Permissions:         permissionSet(user.Permissions),
		PrimaryDeviceNumber: user.PrimaryDeviceNumber,
		Enabled:             user.Enabled,
	})
}
