package httpapi

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	pagination "github.com/sjlit/opencc/internal/pagination"

	"github.com/sjlit/opencc/internal/queue"
)

type pageResponse struct {
	Items  any   `json:"items"`
	Total  int64 `json:"total"`
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
}

type optionItem struct {
	Value   any    `json:"value"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
}

type deviceOptionItem struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Enabled     bool   `json:"enabled"`
	Number      string `json:"number"`
	DisplayName string `json:"display_name,omitempty"`
}

type queueOptionItem struct {
	Value    string              `json:"value"`
	Label    string              `json:"label"`
	Enabled  bool                `json:"enabled"`
	Name     string              `json:"name"`
	Strategy string              `json:"strategy,omitempty"`
	Members  []queue.QueueMember `json:"members,omitempty"`
}

type flowOptionItem struct {
	Value   string `json:"value"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	FlowID  string `json:"flow_id"`
	Name    string `json:"name"`
}

type flowVersionOptionItem struct {
	Value   int    `json:"value"`
	Label   string `json:"label"`
	Enabled bool   `json:"enabled"`
	Version int    `json:"version"`
	Active  bool   `json:"active"`
}

type userOptionItem struct {
	Value        uint64                 `json:"value"`
	Label        string                 `json:"label"`
	Enabled      bool                   `json:"enabled"`
	ACDEnabled   bool                   `json:"acd_enabled"`
	RoleID       uint64                 `json:"role_id"`
	Role         roleRefResponse        `json:"role"`
	DepartmentID *uint64                `json:"department_id,omitempty"`
	Department   *departmentRefResponse `json:"department,omitempty"`
	Username     string                 `json:"username"`
	DisplayName  string                 `json:"display_name,omitempty"`
}

func parsePageQuery(r *http.Request) (int, int, error) {
	return parsePageValues(r.URL.Query().Get("limit"), r.URL.Query().Get("offset"), pagination.DefaultLimit)
}

func parseOptionPage(r *http.Request) (int, int, error) {
	return parsePageValues(r.URL.Query().Get("limit"), r.URL.Query().Get("offset"), 50)
}

func parsePageValues(rawLimit, rawOffset string, defaultLimit int) (int, int, error) {
	limit := defaultLimit
	offset := 0
	if raw := strings.TrimSpace(rawLimit); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value <= 0 {
			return 0, 0, fmt.Errorf("limit must be a positive integer")
		}
		if value > pagination.MaxLimit {
			value = pagination.MaxLimit
		}
		limit = value
	}
	if raw := strings.TrimSpace(rawOffset); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 0 {
			return 0, 0, fmt.Errorf("offset must be a non-negative integer")
		}
		offset = value
	}
	return limit, offset, nil
}

func writePage(w http.ResponseWriter, status int, items any, total int64, limit, offset int) {
	writeJSON(w, status, pageResponse{Items: items, Total: total, Limit: limit, Offset: offset})
}

func queryBool(r *http.Request, name string) (*bool, error) {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return nil, nil
	}
	switch strings.ToLower(raw) {
	case "true", "1":
		value := true
		return &value, nil
	case "false", "0":
		value := false
		return &value, nil
	default:
		return nil, fmt.Errorf("%s must be true or false", name)
	}
}

func queryString(r *http.Request, name string) string {
	return strings.TrimSpace(r.URL.Query().Get(name))
}

func writeOptions(w http.ResponseWriter, r *http.Request, limit, offset int, items any, total int64) {
	if items == nil {
		items = []any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"total":  total,
		"limit":  limit,
		"offset": offset,
	})
}
