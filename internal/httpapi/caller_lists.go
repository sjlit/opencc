package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	callermodel "github.com/sjlit/opencc/internal/callerlist"
	"io"
	"net/http"
	"strings"

	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/timebase"
)

// CallerListStore is the configuration surface for named number lists.
type CallerListStore interface {
	ListCallerLists(ctx context.Context, domain string, enabledOnly bool) ([]callermodel.CallerList, error)
	GetCallerList(ctx context.Context, domain, name string) (*callermodel.CallerList, error)
	CreateCallerList(ctx context.Context, list callermodel.CallerList) (*callermodel.CallerList, error)
	CreateCallerListWithEntries(ctx context.Context, list callermodel.CallerList, entries []callermodel.CallerEntry) (*callermodel.CallerList, error)
	UpdateCallerList(ctx context.Context, list callermodel.CallerList) error
	DeleteCallerList(ctx context.Context, domain, name string) error
	ListCallerEntries(ctx context.Context, domain, name, query string, limit, offset int) ([]callermodel.CallerEntry, int64, error)
	AllCallerEntries(ctx context.Context, domain, name string) ([]callermodel.CallerEntry, error)
	ReplaceCallerEntries(ctx context.Context, domain, name string, entries []callermodel.CallerEntry) error
	AddCallerEntries(ctx context.Context, domain, name string, entries []callermodel.CallerEntry) (int, int, error)
	DeleteCallerEntry(ctx context.Context, domain, name, number string) error
}

type callerEntryBody struct {
	Number string `json:"number"`
	Note   string `json:"note"`
}

type callerListBody struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Description string            `json:"description"`
	Enabled     *bool             `json:"enabled"`
	Revision    uint64            `json:"revision"`
	Entries     []callerEntryBody `json:"entries"`
}

type callerListResponse struct {
	ID          uint64 `json:"id"`
	Domain      string `json:"domain"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Revision    uint64 `json:"revision"`
	EntryCount  int64  `json:"entry_count"`
	CreatedAt   string `json:"created_at,omitempty"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

type callerEntryResponse struct {
	Number string `json:"number"`
	Note   string `json:"note,omitempty"`
}

func callerListResponseFrom(list callermodel.CallerList) callerListResponse {
	return callerListResponse{
		ID: list.ID, Domain: list.Domain, Name: list.Name, Kind: list.Kind,
		Description: list.Description, Enabled: list.Enabled, Revision: list.Revision,
		EntryCount: list.EntryCount,
		CreatedAt:  timebase.Format(list.CreatedAt), UpdatedAt: timebase.Format(list.UpdatedAt),
	}
}

func callerEntriesFromBody(items []callerEntryBody) []callermodel.CallerEntry {
	result := make([]callermodel.CallerEntry, 0, len(items))
	for _, item := range items {
		result = append(result, callermodel.CallerEntry{Number: item.Number, Note: item.Note})
	}
	return result
}

func (s *Server) handleCallerLists(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	enabledOnly, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	lists, err := s.callerLists.ListCallerLists(r.Context(), domain, enabledOnly != nil && *enabledOnly)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	items := make([]callerListResponse, 0, len(lists))
	for _, list := range lists {
		items = append(items, callerListResponseFrom(list))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) handleCallerList(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	list, err := s.callerLists.GetCallerList(r.Context(), domain, strings.TrimSpace(r.PathValue("name")))
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, callerListResponseFrom(*list))
}

func (s *Server) handleCallerListCreate(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body callerListBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	created, err := s.callerLists.CreateCallerListWithEntries(r.Context(), callermodel.CallerList{
		Domain: domain, Name: body.Name, Kind: body.Kind, Description: body.Description, Enabled: enabled,
	}, callerEntriesFromBody(body.Entries))
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusCreated, callerListResponseFrom(*created))
}

func (s *Server) handleCallerListUpdate(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	existing, err := s.callerLists.GetCallerList(r.Context(), domain, name)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	var body callerListBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Revision == 0 {
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "revision is required", requestID(r.Context()))
		return
	}
	enabled := existing.Enabled
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	if err := s.callerLists.UpdateCallerList(r.Context(), callermodel.CallerList{
		Domain: domain, Name: existing.Name, Kind: body.Kind, Description: body.Description,
		Enabled: enabled, Revision: body.Revision,
	}); err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	updated, err := s.callerLists.GetCallerList(r.Context(), domain, existing.Name)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, callerListResponseFrom(*updated))
}

func (s *Server) handleCallerListDelete(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if err := s.callerLists.DeleteCallerList(r.Context(), domain, name); err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"result": "caller_list_deleted", "name": name})
}

func (s *Server) handleCallerListEntries(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	entries, total, err := s.callerLists.ListCallerEntries(r.Context(), domain, name, queryString(r, "q"), limit, offset)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	items := make([]callerEntryResponse, 0, len(entries))
	for _, entry := range entries {
		items = append(items, callerEntryResponse{Number: entry.Number, Note: entry.Note})
	}
	writePage(w, http.StatusOK, items, total, limit, offset)
}

func (s *Server) handleCallerListEntriesReplace(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	var body struct {
		Entries []callerEntryBody `json:"entries"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if err := s.callerLists.ReplaceCallerEntries(r.Context(), domain, name, callerEntriesFromBody(body.Entries)); err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	list, err := s.callerLists.GetCallerList(r.Context(), domain, name)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, callerListResponseFrom(*list))
}

func (s *Server) handleCallerListEntriesAdd(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	var body callerListBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	entries := callerEntriesFromBody(body.Entries)
	added, updated, err := s.callerLists.AddCallerEntries(r.Context(), domain, name, entries)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	list, err := s.callerLists.GetCallerList(r.Context(), domain, name)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "entries_added", "added": added, "updated": updated,
		"list": callerListResponseFrom(*list),
	})
}

func (s *Server) handleCallerListEntryDelete(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	number := strings.TrimSpace(r.PathValue("number"))
	if err := s.callerLists.DeleteCallerEntry(r.Context(), domain, name, number); err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"result": "entry_deleted", "number": number})
}

func (s *Server) handleCallerListImport(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	if mode == "" {
		mode = "replace"
	}
	if mode != "replace" && mode != "append" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "mode must be replace or append", requestID(r.Context()))
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "failed to read import body", requestID(r.Context()))
		return
	}
	text := string(raw)
	contentType := strings.ToLower(r.Header.Get("Content-Type"))
	if strings.HasPrefix(contentType, "application/json") {
		var body struct {
			CSV string `json:"csv"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON body", requestID(r.Context()))
			return
		}
		text = body.CSV
	}
	entries, err := callermodel.ParseEntriesCSV(text)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	added, updated := 0, 0
	if mode == "append" {
		added, updated, err = s.callerLists.AddCallerEntries(r.Context(), domain, name, entries)
	} else {
		err = s.callerLists.ReplaceCallerEntries(r.Context(), domain, name, entries)
		if err == nil {
			added = len(entries)
		}
	}
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	list, err := s.callerLists.GetCallerList(r.Context(), domain, name)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "entries_imported", "mode": mode, "count": len(entries),
		"added": added, "updated": updated, "list": callerListResponseFrom(*list),
	})
}

func (s *Server) handleCallerListExport(w http.ResponseWriter, r *http.Request) {
	if s.callerLists == nil {
		writeError(w, http.StatusServiceUnavailable, "CALLER_LIST_STORE_UNAVAILABLE", "caller list store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	entries, err := s.callerLists.AllCallerEntries(r.Context(), domain, name)
	if err != nil {
		s.writeCallerListError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name+".csv"))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(callermodel.EntriesCSV(entries)))
}

func (s *Server) writeCallerListError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, callermodel.ErrCallerListNotFound):
		writeError(w, http.StatusNotFound, "CALLER_LIST_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, callermodel.ErrCallerEntryNotFound):
		writeError(w, http.StatusNotFound, "CALLER_ENTRY_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, callermodel.ErrCallerListExists):
		writeError(w, http.StatusConflict, "CALLER_LIST_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, callermodel.ErrCallerListInvalid):
		writeError(w, http.StatusBadRequest, "CALLER_LIST_INVALID", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config revision conflict", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("caller list operation failed", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "CALLER_LIST_ERROR", "caller list operation failed", requestID(r.Context()))
	}
}
