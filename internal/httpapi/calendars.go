package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	calendarmodel "github.com/sjlit/opencc/internal/calendar"
	"net/http"
	"strings"

	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/timebase"
)

// CalendarStore is the configuration surface for route calendars.
type CalendarStore interface {
	ListCalendars(ctx context.Context, domain string, enabledOnly bool) ([]calendarmodel.Calendar, error)
	GetCalendar(ctx context.Context, domain, name string) (*calendarmodel.Calendar, error)
	CreateCalendar(ctx context.Context, calendar calendarmodel.Calendar) (*calendarmodel.Calendar, error)
	UpdateCalendar(ctx context.Context, calendar calendarmodel.Calendar) error
	DeleteCalendar(ctx context.Context, domain, name string) error
}

type calendarBody struct {
	Name        string          `json:"name"`
	DisplayName string          `json:"display_name"`
	Rules       json.RawMessage `json:"rules"`
	Enabled     *bool           `json:"enabled"`
	Revision    uint64          `json:"revision"`
}

type calendarResponse struct {
	ID          uint64          `json:"id"`
	Domain      string          `json:"domain"`
	Name        string          `json:"name"`
	DisplayName string          `json:"display_name"`
	Rules       json.RawMessage `json:"rules"`
	Enabled     bool            `json:"enabled"`
	Revision    uint64          `json:"revision"`
	CreatedAt   string          `json:"created_at,omitempty"`
	UpdatedAt   string          `json:"updated_at,omitempty"`
}

func calendarResponseFrom(calendar calendarmodel.Calendar) calendarResponse {
	rules := json.RawMessage(strings.TrimSpace(calendar.Rules))
	if len(rules) == 0 {
		rules = json.RawMessage("{}")
	}
	return calendarResponse{
		ID: calendar.ID, Domain: calendar.Domain, Name: calendar.Name,
		DisplayName: calendar.DisplayName, Rules: rules, Enabled: calendar.Enabled,
		Revision:  calendar.Revision,
		CreatedAt: timebase.Format(calendar.CreatedAt), UpdatedAt: timebase.Format(calendar.UpdatedAt),
	}
}

func rulesString(raw json.RawMessage) string {
	value := strings.TrimSpace(string(raw))
	if value == "" || value == "null" {
		return "{}"
	}
	// Accept either an object or a JSON string carrying the object.
	if strings.HasPrefix(value, "\"") {
		var decoded string
		if err := json.Unmarshal(raw, &decoded); err == nil {
			value = strings.TrimSpace(decoded)
			if value == "" {
				return "{}"
			}
		}
	}
	return value
}

func (s *Server) handleCalendars(w http.ResponseWriter, r *http.Request) {
	if s.calendars == nil {
		writeError(w, http.StatusServiceUnavailable, "CALENDAR_STORE_UNAVAILABLE", "calendar store is not configured", requestID(r.Context()))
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
	items, err := s.calendars.ListCalendars(r.Context(), domain, enabledOnly != nil && *enabledOnly)
	if err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	result := make([]calendarResponse, 0, len(items))
	for _, item := range items {
		result = append(result, calendarResponseFrom(item))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": result, "total": len(result)})
}

func (s *Server) handleCalendar(w http.ResponseWriter, r *http.Request) {
	if s.calendars == nil {
		writeError(w, http.StatusServiceUnavailable, "CALENDAR_STORE_UNAVAILABLE", "calendar store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	calendar, err := s.calendars.GetCalendar(r.Context(), domain, name)
	if err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, calendarResponseFrom(*calendar))
}

func (s *Server) handleCalendarCreate(w http.ResponseWriter, r *http.Request) {
	if s.calendars == nil {
		writeError(w, http.StatusServiceUnavailable, "CALENDAR_STORE_UNAVAILABLE", "calendar store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body calendarBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	created, err := s.calendars.CreateCalendar(r.Context(), calendarmodel.Calendar{
		Domain: domain, Name: body.Name, DisplayName: body.DisplayName,
		Rules: rulesString(body.Rules), Enabled: enabled,
	})
	if err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusCreated, calendarResponseFrom(*created))
}

func (s *Server) handleCalendarUpdate(w http.ResponseWriter, r *http.Request) {
	if s.calendars == nil {
		writeError(w, http.StatusServiceUnavailable, "CALENDAR_STORE_UNAVAILABLE", "calendar store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	existing, err := s.calendars.GetCalendar(r.Context(), domain, name)
	if err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	var body calendarBody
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
	if err := s.calendars.UpdateCalendar(r.Context(), calendarmodel.Calendar{
		Domain: domain, Name: existing.Name, DisplayName: body.DisplayName,
		Rules: rulesString(body.Rules), Enabled: enabled, Revision: body.Revision,
	}); err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	updated, err := s.calendars.GetCalendar(r.Context(), domain, existing.Name)
	if err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, calendarResponseFrom(*updated))
}

func (s *Server) handleCalendarDelete(w http.ResponseWriter, r *http.Request) {
	if s.calendars == nil {
		writeError(w, http.StatusServiceUnavailable, "CALENDAR_STORE_UNAVAILABLE", "calendar store is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PathValue("name"))
	if err := s.calendars.DeleteCalendar(r.Context(), domain, name); err != nil {
		s.writeCalendarError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"result": "calendar_deleted", "name": name})
}

func (s *Server) writeCalendarError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, calendarmodel.ErrCalendarNotFound):
		writeError(w, http.StatusNotFound, "CALENDAR_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, calendarmodel.ErrCalendarExists):
		writeError(w, http.StatusConflict, "CALENDAR_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, calendarmodel.ErrCalendarInvalid):
		writeError(w, http.StatusBadRequest, "CALENDAR_INVALID", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config revision conflict", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("calendar operation failed", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "CALENDAR_ERROR", "calendar operation failed", requestID(r.Context()))
	}
}
