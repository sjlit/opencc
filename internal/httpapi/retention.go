package httpapi

import (
	"net/http"

	"github.com/sjlit/opencc/internal/retention"
)

func (s *Server) handleRetentionStatus(w http.ResponseWriter, r *http.Request) {
	targets := []retention.Status{}
	if s.retention != nil {
		targets = s.retention.Status()
	}
	writeJSON(w, http.StatusOK, map[string]any{"targets": targets})
}
