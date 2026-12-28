package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/identity"
)

type departmentCreateBody struct {
	ParentID *uint64 `json:"parent_id"`
	Name     string  `json:"name"`
	Sort     int     `json:"sort"`
}

type departmentUpdateBody struct {
	ParentID optionalUint64 `json:"parent_id"`
	Name     string         `json:"name"`
	Sort     int            `json:"sort"`
	Revision uint64         `json:"revision"`
}

type departmentResponse struct {
	ID        uint64    `json:"id"`
	Domain    string    `json:"domain"`
	ParentID  *uint64   `json:"parent_id,omitempty"`
	Name      string    `json:"name"`
	Path      string    `json:"path"`
	Sort      int       `json:"sort"`
	Revision  uint64    `json:"revision"`
	UserCount int64     `json:"user_count"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type departmentOptionItem struct {
	Value    uint64  `json:"value"`
	Label    string  `json:"label"`
	Enabled  bool    `json:"enabled"`
	ID       uint64  `json:"id"`
	ParentID *uint64 `json:"parent_id,omitempty"`
	Name     string  `json:"name"`
	Path     string  `json:"path"`
}

func departmentResponseFrom(dept identity.Department) departmentResponse {
	return departmentResponse{
		ID: dept.ID, Domain: dept.Domain, ParentID: dept.ParentID, Name: dept.Name,
		Path: dept.Path, Sort: dept.Sort, Revision: dept.Revision, UserCount: dept.UserCount,
		CreatedAt: dept.CreatedAt, UpdatedAt: dept.UpdatedAt,
	}
}

func (s *Server) handleDepartments(w http.ResponseWriter, r *http.Request) {
	if s.departments == nil {
		writeError(w, http.StatusServiceUnavailable, "DEPARTMENT_STORE_UNAVAILABLE", "department store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	depts, err := s.departments.ListDepartments(r.Context(), domain)
	if err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	items := make([]departmentResponse, 0, len(depts))
	for _, dept := range depts {
		items = append(items, departmentResponseFrom(dept))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleDepartmentOptions(w http.ResponseWriter, r *http.Request) {
	if s.departments == nil {
		writeError(w, http.StatusServiceUnavailable, "DEPARTMENT_STORE_UNAVAILABLE", "department store is not configured", requestID(r.Context()))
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
	depts, err := s.departments.ListDepartments(r.Context(), domain)
	if err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	q := strings.ToLower(queryString(r, "q"))
	filtered := make([]identity.Department, 0, len(depts))
	for _, dept := range depts {
		if q != "" && !strings.Contains(strings.ToLower(dept.Name), q) {
			continue
		}
		filtered = append(filtered, dept)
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
	items := make([]departmentOptionItem, 0, end-start)
	for _, dept := range filtered[start:end] {
		items = append(items, departmentOptionItem{
			Value: dept.ID, Label: dept.Name, Enabled: true, ID: dept.ID,
			ParentID: dept.ParentID, Name: dept.Name, Path: dept.Path,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleDepartment(w http.ResponseWriter, r *http.Request) {
	if s.departments == nil {
		writeError(w, http.StatusServiceUnavailable, "DEPARTMENT_STORE_UNAVAILABLE", "department store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	dept, ok := s.loadDomainDepartment(w, r, domain)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, departmentResponseFrom(*dept))
}

func (s *Server) handleDepartmentCreate(w http.ResponseWriter, r *http.Request) {
	if s.departments == nil {
		writeError(w, http.StatusServiceUnavailable, "DEPARTMENT_STORE_UNAVAILABLE", "department store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body departmentCreateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "department name is required and must be at most 128 bytes", requestID(r.Context()))
		return
	}
	var parentID *uint64
	if body.ParentID != nil && *body.ParentID > 0 {
		value := *body.ParentID
		parentID = &value
	}
	dept := identity.Department{Domain: domain, ParentID: parentID, Name: name, Sort: body.Sort}
	if err := s.departments.CreateDepartment(r.Context(), dept); err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	created, err := s.findDepartmentByName(r.Context(), domain, name, parentID)
	if err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, departmentResponseFrom(*created))
}

func (s *Server) handleDepartmentUpdate(w http.ResponseWriter, r *http.Request) {
	if s.departments == nil {
		writeError(w, http.StatusServiceUnavailable, "DEPARTMENT_STORE_UNAVAILABLE", "department store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	current, ok := s.loadDomainDepartment(w, r, domain)
	if !ok {
		return
	}
	var body departmentUpdateBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Revision == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "revision is required", requestID(r.Context()))
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || len(name) > 128 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "department name is required and must be at most 128 bytes", requestID(r.Context()))
		return
	}
	parentID := current.ParentID
	if body.ParentID.Set {
		if body.ParentID.Value == nil || *body.ParentID.Value == 0 {
			parentID = nil
		} else {
			value := *body.ParentID.Value
			parentID = &value
		}
	}
	dept := identity.Department{Domain: domain, ID: current.ID, ParentID: parentID, Name: name, Sort: body.Sort, Revision: body.Revision}
	if err := s.departments.UpdateDepartment(r.Context(), dept); err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	updated, err := s.departments.GetDepartment(r.Context(), current.ID)
	if err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, departmentResponseFrom(*updated))
}

func (s *Server) handleDepartmentDelete(w http.ResponseWriter, r *http.Request) {
	if s.departments == nil {
		writeError(w, http.StatusServiceUnavailable, "DEPARTMENT_STORE_UNAVAILABLE", "department store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	dept, ok := s.loadDomainDepartment(w, r, domain)
	if !ok {
		return
	}
	if err := s.departments.DeleteDepartment(r.Context(), dept.ID); err != nil {
		s.writeDepartmentError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, nil)
}

func (s *Server) loadDomainDepartment(w http.ResponseWriter, r *http.Request, domain string) (*identity.Department, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid department id", requestID(r.Context()))
		return nil, false
	}
	dept, err := s.departments.GetDepartment(r.Context(), id)
	if err != nil {
		s.writeDepartmentError(w, r, err)
		return nil, false
	}
	if dept.Domain != domain {
		writeError(w, http.StatusNotFound, "DEPARTMENT_NOT_FOUND", "department not found", requestID(r.Context()))
		return nil, false
	}
	return dept, true
}

func (s *Server) findDepartmentByName(ctx context.Context, domain, name string, parentID *uint64) (*identity.Department, error) {
	depts, err := s.departments.ListDepartments(ctx, domain)
	if err != nil {
		return nil, err
	}
	for i := range depts {
		dept := depts[i]
		sameParent := (dept.ParentID == nil && parentID == nil) || (dept.ParentID != nil && parentID != nil && *dept.ParentID == *parentID)
		if dept.Name == name && sameParent {
			return &dept, nil
		}
	}
	return nil, identity.ErrDepartmentNotFound
}

func (s *Server) writeDepartmentError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, identity.ErrDepartmentNotFound):
		writeError(w, http.StatusNotFound, "DEPARTMENT_NOT_FOUND", "department not found", requestID(r.Context()))
	case errors.Is(err, identity.ErrDepartmentParentInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "parent department is invalid", requestID(r.Context()))
	case errors.Is(err, identity.ErrDepartmentNameExists):
		writeError(w, http.StatusConflict, "DEPARTMENT_NAME_EXISTS", "department name already exists under parent", requestID(r.Context()))
	case errors.Is(err, identity.ErrDepartmentCycle):
		writeError(w, http.StatusConflict, "DEPARTMENT_CYCLE", "moving department under its descendant is not allowed", requestID(r.Context()))
	case errors.Is(err, identity.ErrDepartmentHasChildren):
		writeError(w, http.StatusConflict, "DEPARTMENT_HAS_CHILDREN", "department has child departments", requestID(r.Context()))
	case errors.Is(err, identity.ErrDepartmentInUse):
		writeError(w, http.StatusConflict, "DEPARTMENT_IN_USE", "department is assigned to users", requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "DEPARTMENT_REVISION_CONFLICT", "department was modified by another request", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("department operation failed", "error", err, "request_id", requestID(r.Context()))
		writeError(w, http.StatusInternalServerError, "DEPARTMENT_STORE_ERROR", "department operation failed", requestID(r.Context()))
	}
}
