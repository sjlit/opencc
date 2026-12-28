package httpapi

import (
	"errors"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/authz"
	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/identity"
)

var roleCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)

type roleCreateBody struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
}

type roleUpdateBody struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	Revision    uint64   `json:"revision"`
}

type roleResponse struct {
	ID          uint64    `json:"id"`
	Domain      string    `json:"domain"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Revision    uint64    `json:"revision"`
	Permissions []string  `json:"permissions,omitempty"`
	UserCount   int64     `json:"user_count"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type roleOptionItem struct {
	Value       uint64 `json:"value"`
	Label       string `json:"label"`
	Enabled     bool   `json:"enabled"`
	ID          uint64 `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func roleResponseFrom(role identity.Role, includePermissions bool) roleResponse {
	resp := roleResponse{
		ID: role.ID, Domain: role.Domain, Code: role.Code, Name: role.Name,
		Description: role.Description, Revision: role.Revision, UserCount: role.UserCount,
		CreatedAt: role.CreatedAt, UpdatedAt: role.UpdatedAt,
	}
	if includePermissions {
		if role.Permissions == nil {
			resp.Permissions = []string{}
		} else {
			resp.Permissions = role.Permissions
		}
	}
	return resp
}

func (s *Server) handleRoles(w http.ResponseWriter, r *http.Request) {
	if s.roles == nil {
		writeError(w, http.StatusServiceUnavailable, "ROLE_STORE_UNAVAILABLE", "role store is not configured", requestID(r.Context()))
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
	roles, total, err := s.roles.ListRolesPage(r.Context(), identity.RoleListFilter{
		Domain: domain, Query: queryString(r, "q"), Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	result := make([]roleResponse, 0, len(roles))
	for _, role := range roles {
		result = append(result, roleResponseFrom(role, false))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleRoleOptions(w http.ResponseWriter, r *http.Request) {
	if s.roles == nil {
		writeError(w, http.StatusServiceUnavailable, "ROLE_STORE_UNAVAILABLE", "role store is not configured", requestID(r.Context()))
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
	roles, err := s.roles.ListRoles(r.Context(), domain)
	if err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	q := strings.ToLower(queryString(r, "q"))
	filtered := make([]identity.Role, 0, len(roles))
	for _, role := range roles {
		if q != "" && !strings.Contains(strings.ToLower(role.Code+" "+role.Name), q) {
			continue
		}
		filtered = append(filtered, role)
	}
	total := int64(len(filtered))
	start := offset
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + limit
	if end > len(filtered) {
		end = len(filtered)
	}
	items := make([]roleOptionItem, 0, end-start)
	for _, role := range filtered[start:end] {
		label := role.Name
		if label == "" {
			label = role.Code
		}
		items = append(items, roleOptionItem{
			Value: role.ID, Label: label + " (" + role.Code + ")", Enabled: true,
			ID: role.ID, Code: role.Code, Name: role.Name, Description: role.Description,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleRole(w http.ResponseWriter, r *http.Request) {
	if s.roles == nil {
		writeError(w, http.StatusServiceUnavailable, "ROLE_STORE_UNAVAILABLE", "role store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	role, ok := s.loadDomainRole(w, r, domain)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, roleResponseFrom(*role, true))
}

func (s *Server) handleRoleCreate(w http.ResponseWriter, r *http.Request) {
	if s.roles == nil {
		writeError(w, http.StatusServiceUnavailable, "ROLE_STORE_UNAVAILABLE", "role store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body roleCreateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	role, ok := s.validateRoleBody(w, r, domain, body.Code, body.Name, body.Description, body.Permissions)
	if !ok {
		return
	}
	if err := s.roles.CreateRole(r.Context(), role); err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	created, err := s.roles.GetRoleByCode(r.Context(), domain, role.Code)
	if err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	full, err := s.roles.GetRole(r.Context(), created.ID)
	if err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, roleResponseFrom(*full, true))
}

func (s *Server) handleRoleUpdate(w http.ResponseWriter, r *http.Request) {
	if s.roles == nil {
		writeError(w, http.StatusServiceUnavailable, "ROLE_STORE_UNAVAILABLE", "role store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	current, ok := s.loadDomainRole(w, r, domain)
	if !ok {
		return
	}
	var body roleUpdateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Revision == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "revision is required", requestID(r.Context()))
		return
	}
	role, ok := s.validateRoleBody(w, r, domain, body.Code, body.Name, body.Description, body.Permissions)
	if !ok {
		return
	}
	role.ID = current.ID
	role.Revision = body.Revision
	if s.authService != nil {
		s.authService.InvalidateRole(current.ID)
	}
	if err := s.roles.UpdateRole(r.Context(), role); err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	if s.authService != nil {
		s.authService.InvalidateRole(current.ID)
	}
	s.disconnectPushRole(current.ID, "role_permissions_changed")
	updated, err := s.roles.GetRole(r.Context(), current.ID)
	if err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, roleResponseFrom(*updated, true))
}

func (s *Server) handleRoleDelete(w http.ResponseWriter, r *http.Request) {
	if s.roles == nil {
		writeError(w, http.StatusServiceUnavailable, "ROLE_STORE_UNAVAILABLE", "role store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	role, ok := s.loadDomainRole(w, r, domain)
	if !ok {
		return
	}
	if s.authService != nil {
		s.authService.InvalidateRole(role.ID)
	}
	if err := s.roles.DeleteRole(r.Context(), role.ID); err != nil {
		s.writeRoleError(w, r, err)
		return
	}
	if s.authService != nil {
		s.authService.InvalidateRole(role.ID)
	}
	s.disconnectPushRole(role.ID, "role_deleted")
	writeJSON(w, http.StatusOK, nil)
}

func (s *Server) validateRoleBody(w http.ResponseWriter, r *http.Request, domain, rawCode, rawName, rawDesc string, permissions []string) (identity.Role, bool) {
	code := strings.ToLower(strings.TrimSpace(rawCode))
	if !roleCodePattern.MatchString(code) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "role code must match "+roleCodePattern.String(), requestID(r.Context()))
		return identity.Role{}, false
	}
	name := strings.TrimSpace(rawName)
	if name == "" || len(name) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "role name is required and must be at most 128 bytes", requestID(r.Context()))
		return identity.Role{}, false
	}
	desc := strings.TrimSpace(rawDesc)
	if len(desc) > 512 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "role description must be at most 512 bytes", requestID(r.Context()))
		return identity.Role{}, false
	}
	normalized, err := authz.NormalizeGranted(permissions)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return identity.Role{}, false
	}
	hasView := false
	for _, code := range normalized {
		if strings.HasSuffix(code, ".view") {
			hasView = true
			break
		}
	}
	if len(normalized) == 0 || !hasView {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "role must grant at least one page view permission", requestID(r.Context()))
		return identity.Role{}, false
	}
	return identity.Role{Domain: domain, Code: code, Name: name, Description: desc, Permissions: normalized}, true
}

func (s *Server) loadDomainRole(w http.ResponseWriter, r *http.Request, domain string) (*identity.Role, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid role id", requestID(r.Context()))
		return nil, false
	}
	role, err := s.roles.GetRole(r.Context(), id)
	if err != nil {
		s.writeRoleError(w, r, err)
		return nil, false
	}
	if role.Domain != domain {
		writeError(w, http.StatusNotFound, "ROLE_NOT_FOUND", "role not found", requestID(r.Context()))
		return nil, false
	}
	return role, true
}

func (s *Server) writeRoleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrRoleNotFound):
		writeError(w, http.StatusNotFound, "ROLE_NOT_FOUND", "role not found", requestID(r.Context()))
	case errors.Is(err, identity.ErrRoleCodeExists):
		writeError(w, http.StatusConflict, "ROLE_CODE_EXISTS", "role code already exists in domain", requestID(r.Context()))
	case errors.Is(err, identity.ErrRoleInUse):
		writeError(w, http.StatusConflict, "ROLE_IN_USE", "role is assigned to users", requestID(r.Context()))
	case errors.Is(err, identity.ErrRoleRequiresPageView):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "ROLE_REVISION_CONFLICT", "role was modified by another request", requestID(r.Context()))
	case errors.Is(err, identity.ErrLastRoleManager):
		writeError(w, http.StatusConflict, "LAST_ROLE_MANAGER", "at least one enabled user must retain organize.role.edit", requestID(r.Context()))
	default:
		s.logger.Error("role operation failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "ROLE_STORE_ERROR", "role operation failed", requestID(r.Context()))
	}
}
