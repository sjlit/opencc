package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/metrics"
)

const consoleRefreshCookie = "opencc_refresh"

type consoleTokenResponse struct {
	AccessToken      string           `json:"access_token"`
	TokenType        string           `json:"token_type"`
	ExpiresIn        int64            `json:"expires_in"`
	RefreshExpiresIn int64            `json:"refresh_expires_in,omitempty"`
	User             authUserResponse `json:"user"`
}

func originMatchesURL(parsed *url.URL, raw string) bool {
	allowed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || allowed.Host == "" {
		return false
	}
	return strings.EqualFold(allowed.Scheme, parsed.Scheme) && strings.EqualFold(allowed.Host, parsed.Host)
}

// sameOriginRequest validates console credential requests. It accepts the
// request Host, configured allowed_origins, and (only when the direct peer is
// a trusted proxy) the proxy-forwarded X-Forwarded-Host.
func (s *Server) sameOriginRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	if site := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); site == "cross-site" {
		return false
	}
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return false
	}
	if s != nil && s.cfg != nil {
		for _, allowed := range s.cfg.Auth.ConsoleCookie.AllowedOrigins {
			if originMatchesURL(parsed, allowed) {
				return true
			}
		}
	}
	if strings.EqualFold(parsed.Host, r.Host) {
		return true
	}
	if s != nil && len(s.trustedProxies) > 0 && ipInNetworks(remoteHost(r.RemoteAddr), s.trustedProxies) {
		for _, header := range r.Header.Values("X-Forwarded-Host") {
			for _, part := range strings.Split(header, ",") {
				host := strings.TrimSpace(part)
				if host != "" && strings.EqualFold(parsed.Host, host) {
					return true
				}
			}
		}
	}
	return false
}

func (s *Server) consoleCookieSecure(r *http.Request) bool {
	mode := "auto"
	if s.cfg != nil && strings.TrimSpace(s.cfg.Auth.ConsoleCookie.Secure) != "" {
		mode = strings.ToLower(strings.TrimSpace(s.cfg.Auth.ConsoleCookie.Secure))
	}
	switch mode {
	case "true":
		return true
	case "false":
		return false
	}
	if r != nil && r.TLS != nil {
		return true
	}
	if r == nil || len(s.trustedProxies) == 0 {
		return false
	}
	peer := remoteHost(r.RemoteAddr)
	if !ipInNetworks(peer, s.trustedProxies) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func (s *Server) setConsoleRefreshCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	cookie := &http.Cookie{
		Name:     consoleRefreshCookie,
		Value:    token,
		Path:     "/api/v1/auth/console",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   s.consoleCookieSecure(r),
		SameSite: http.SameSiteStrictMode,
	}
	if maxAge > 0 {
		cookie.Expires = time.Now().Add(time.Duration(maxAge) * time.Second)
	} else if maxAge < 0 {
		cookie.Expires = time.Unix(1, 0)
	}
	http.SetCookie(w, cookie)
}

func (s *Server) clearConsoleRefreshCookie(w http.ResponseWriter, r *http.Request) {
	s.setConsoleRefreshCookie(w, r, "", -1)
}

func (s *Server) consoleRefreshCookieValue(r *http.Request) string {
	if r == nil {
		return ""
	}
	cookie, err := r.Cookie(consoleRefreshCookie)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(cookie.Value)
}

func (s *Server) handleConsoleLogin(w http.ResponseWriter, r *http.Request) {
	if s.authService == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication is not configured", requestID(r.Context()))
		return
	}
	if !s.sameOriginRequest(r) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "cross-origin console login is not allowed", requestID(r.Context()))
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
		s.logger.Error("console login failed", "error", err, "username", username, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUTH_ERROR", "login failed", requestID(r.Context()))
		return
	}
	if s.loginLimiter != nil {
		s.loginLimiter.reset("login:user:" + strings.ToLower(username))
	}
	setAuditPrincipal(r, *user)
	s.setConsoleRefreshCookie(w, r, pair.RefreshToken, int(pair.RefreshExpiresIn))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, consoleTokenResponse{
		AccessToken:      pair.AccessToken,
		TokenType:        pair.TokenType,
		ExpiresIn:        pair.ExpiresIn,
		RefreshExpiresIn: pair.RefreshExpiresIn,
		User:             authUserFromStore(*user),
	})
}

func (s *Server) handleConsoleRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if s.authService == nil {
		writeError(w, http.StatusServiceUnavailable, "AUTH_UNAVAILABLE", "authentication is not configured", requestID(r.Context()))
		return
	}
	if !s.sameOriginRequest(r) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "cross-origin refresh is not allowed", requestID(r.Context()))
		return
	}
	refreshToken := s.consoleRefreshCookieValue(r)
	if refreshToken == "" {
		s.clearConsoleRefreshCookie(w, r)
		writeError(w, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "missing console session", requestID(r.Context()))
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
	user, pair, err := s.authService.Refresh(r.Context(), refreshToken)
	if err != nil {
		s.clearConsoleRefreshCookie(w, r)
		if errors.Is(err, auth.ErrInvalidRefreshToken) {
			writeError(w, http.StatusUnauthorized, "INVALID_REFRESH_TOKEN", "invalid or expired refresh token", requestID(r.Context()))
			return
		}
		s.logger.Error("console refresh failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "AUTH_ERROR", "token refresh failed", requestID(r.Context()))
		return
	}
	setAuditPrincipal(r, *user)
	s.setConsoleRefreshCookie(w, r, pair.RefreshToken, int(pair.RefreshExpiresIn))
	writeJSON(w, http.StatusOK, consoleTokenResponse{
		AccessToken:      pair.AccessToken,
		TokenType:        pair.TokenType,
		ExpiresIn:        pair.ExpiresIn,
		RefreshExpiresIn: pair.RefreshExpiresIn,
		User:             authUserFromStore(*user),
	})
}

func (s *Server) handleConsoleLogout(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !s.sameOriginRequest(r) {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "cross-origin logout is not allowed", requestID(r.Context()))
		return
	}
	refreshToken := s.consoleRefreshCookieValue(r)
	s.clearConsoleRefreshCookie(w, r)
	if s.authService != nil {
		if refreshToken != "" {
			if resolver, ok := s.authService.(interface {
				SessionIDForRefreshToken(context.Context, string) (string, error)
			}); ok {
				if sessionID, err := resolver.SessionIDForRefreshToken(r.Context(), refreshToken); err != nil {
					s.logger.Warn("console logout session lookup failed", "error", err)
				} else if sessionID != "" {
					s.disconnectPushSession(sessionID, "logout")
				}
			}
			if revoker, ok := s.authService.(interface {
				LogoutRefreshToken(context.Context, string) error
			}); ok {
				if err := revoker.LogoutRefreshToken(r.Context(), refreshToken); err != nil {
					s.logger.Warn("console logout cookie revoke failed", "error", err)
				}
			}
		}
		raw := strings.TrimSpace(r.Header.Get("Authorization"))
		if strings.HasPrefix(strings.ToLower(raw), "bearer ") {
			if principal, err := s.authService.Authenticate(r.Context(), strings.TrimSpace(raw[len("Bearer "):])); err == nil {
				if err := s.authService.Logout(r.Context(), principal.SessionID); err != nil {
					s.logger.Warn("console logout revoke failed", "error", err, "user_id", principal.UserID)
				}
				s.disconnectPushSession(principal.SessionID, "logout")
			}
		}
	}
	writeJSON(w, http.StatusOK, nil)
}
