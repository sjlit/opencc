package httpapi

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/auth"
	"github.com/sjlit/opencc/internal/reports"
	"github.com/sjlit/opencc/internal/store"
)

const (
	maxReportRange     = 366 * 24 * time.Hour
	maxTimelineRange   = 7 * 24 * time.Hour
	reportQueryTimeout = 30 * time.Second
)

func (s *Server) reportLocation(w http.ResponseWriter, r *http.Request) (*time.Location, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("tz"))
	if raw == "" && s.cfg != nil {
		raw = strings.TrimSpace(s.cfg.Reports.Timezone)
	}
	if raw == "" {
		return time.Local, true
	}
	loc, err := time.LoadLocation(raw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "tz: "+err.Error(), requestID(r.Context()))
		return nil, false
	}
	return loc, true
}

func parseReportRange(w http.ResponseWriter, r *http.Request, maxRange time.Duration) (time.Time, time.Time, bool) {
	rawFrom := strings.TrimSpace(r.URL.Query().Get("from"))
	rawTo := strings.TrimSpace(r.URL.Query().Get("to"))
	if rawFrom == "" || rawTo == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from and to are required", requestID(r.Context()))
		return time.Time{}, time.Time{}, false
	}
	fromEpoch, err := parseCDREpoch(rawFrom)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from: "+err.Error(), requestID(r.Context()))
		return time.Time{}, time.Time{}, false
	}
	toEpoch, err := parseCDREpoch(rawTo)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "to: "+err.Error(), requestID(r.Context()))
		return time.Time{}, time.Time{}, false
	}
	from, to := time.Unix(fromEpoch, 0), time.Unix(toEpoch, 0)
	if !from.Before(to) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "from must be before to", requestID(r.Context()))
		return time.Time{}, time.Time{}, false
	}
	if maxRange > 0 && to.Sub(from) > maxRange {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "range exceeds the maximum allowed window", requestID(r.Context()))
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

func reportInterval(w http.ResponseWriter, r *http.Request) (string, bool) {
	raw := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("interval")))
	if raw == "" {
		return "hour", true
	}
	if raw != "hour" && raw != "day" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "interval must be hour or day", requestID(r.Context()))
		return "", false
	}
	return raw, true
}

func parseOptionalUserID(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("user_id"))
	if raw == "" {
		return 0, true
	}
	id, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "user_id must be a positive integer", requestID(r.Context()))
		return 0, false
	}
	return id, true
}

func reportCSVRequested(r *http.Request) bool {
	return strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("format")), "csv")
}

// withReportContext bounds one report computation and limits concurrent
// expensive queries so a few large exports cannot exhaust memory/DB capacity.
func (s *Server) withReportContext(w http.ResponseWriter, r *http.Request) (context.Context, func(), bool) {
	ctx, cancel := context.WithTimeout(r.Context(), reportQueryTimeout)
	if s.reportSem != nil {
		select {
		case s.reportSem <- struct{}{}:
		case <-ctx.Done():
			cancel()
			writeError(w, http.StatusServiceUnavailable, "REPORT_BUSY", "too many concurrent report queries", requestID(r.Context()))
			return nil, nil, false
		}
	}
	release := func() {
		if s.reportSem != nil {
			<-s.reportSem
		}
		cancel()
	}
	return ctx, release, true
}

func (s *Server) reportUnavailable(w http.ResponseWriter, r *http.Request) bool {
	if s.reportService != nil {
		return false
	}
	writeError(w, http.StatusServiceUnavailable, "REPORT_UNAVAILABLE", "report service is not configured", requestID(r.Context()))
	return true
}

func (s *Server) handleReportCalls(w http.ResponseWriter, r *http.Request) {
	if s.reportUnavailable(w, r) {
		return
	}
	started := time.Now()
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	from, to, ok := parseReportRange(w, r, maxReportRange)
	if !ok {
		return
	}
	interval, ok := reportInterval(w, r)
	if !ok {
		return
	}
	loc, ok := s.reportLocation(w, r)
	if !ok {
		return
	}
	reportCtx, release, ok := s.withReportContext(w, r)
	if !ok {
		return
	}
	defer release()
	result, err := s.reportService.Calls(reportCtx, reports.Query{
		Domain:    domain,
		From:      from,
		To:        to,
		Interval:  interval,
		Timezone:  loc,
		Direction: strings.ToLower(strings.TrimSpace(r.URL.Query().Get("direction"))),
	})
	if err != nil {
		s.writeReportError(w, r, err)
		return
	}
	if reportCSVRequested(r) {
		cw := s.startReportCSV(w, "calls", time.Unix(from.Unix(), 0).In(loc))
		_ = cw.Write([]string{"bucket", "total", "answered", "unanswered", "system_answered", "total_bill_seconds", "total_agent_talk_seconds", "answered_bill_seconds", "answered_agent_talk_seconds", "avg_bill_seconds", "avg_agent_talk_seconds"})
		for _, row := range result.Series {
			_ = cw.Write([]string{
				row.Bucket, i64(row.Total), i64(row.Answered), i64(row.Unanswered), i64(row.SystemAnswered),
				i64(row.TotalBillSeconds), i64(row.TotalAgentTalkSeconds),
				i64(row.AnsweredBillSeconds), i64(row.AnsweredAgentTalkSeconds),
				f64(row.AvgBillSeconds), f64(row.AvgAgentTalkSeconds),
			})
		}
		sum := result.Summary
		_ = cw.Write([]string{
			"TOTAL", i64(sum.Total), i64(sum.Answered), i64(sum.Unanswered), i64(sum.SystemAnswered),
			i64(sum.TotalBillSeconds), i64(sum.TotalAgentTalkSeconds),
			i64(sum.AnsweredBillSeconds), i64(sum.AnsweredAgentTalkSeconds),
			f64(sum.AvgBillSeconds), f64(sum.AvgAgentTalkSeconds),
		})
		cw.Flush()
		s.finishReportCSV(w, r, started)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleReportQueues(w http.ResponseWriter, r *http.Request) {
	if s.reportUnavailable(w, r) {
		return
	}
	started := time.Now()
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	from, to, ok := parseReportRange(w, r, maxReportRange)
	if !ok {
		return
	}
	interval, ok := reportInterval(w, r)
	if !ok {
		return
	}
	loc, ok := s.reportLocation(w, r)
	if !ok {
		return
	}
	reportCtx, release, ok := s.withReportContext(w, r)
	if !ok {
		return
	}
	defer release()
	result, err := s.reportService.Queues(reportCtx, reports.Query{
		Domain:    domain,
		From:      from,
		To:        to,
		Interval:  interval,
		Timezone:  loc,
		QueueName: strings.TrimSpace(r.URL.Query().Get("queue_name")),
	})
	if err != nil {
		s.writeReportError(w, r, err)
		return
	}
	if reportCSVRequested(r) {
		cw := s.startReportCSV(w, "queues", from.In(loc))
		_ = cw.Write(queueCSVHeader("queue_name"))
		for _, row := range result.Queues {
			_ = cw.Write(queueCSVRow(row.QueueName, row.QueueStats))
		}
		_ = cw.Write(queueCSVRow("TOTAL", result.Summary))
		cw.Flush()
		s.finishReportCSV(w, r, started)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleReportAgents(w http.ResponseWriter, r *http.Request) {
	if s.reportUnavailable(w, r) {
		return
	}
	started := time.Now()
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	from, to, ok := parseReportRange(w, r, maxReportRange)
	if !ok {
		return
	}
	userID, ok := parseOptionalUserID(w, r)
	if !ok {
		return
	}
	loc, ok := s.reportLocation(w, r)
	if !ok {
		return
	}
	reportCtx, release, ok := s.withReportContext(w, r)
	if !ok {
		return
	}
	defer release()
	result, err := s.reportService.Agents(reportCtx, reports.Query{
		Domain:   domain,
		From:     from,
		To:       to,
		Timezone: loc,
		UserID:   userID,
	})
	if err != nil {
		s.writeReportError(w, r, err)
		return
	}
	if reportCSVRequested(r) {
		cw := s.startReportCSV(w, "agents", from.In(loc))
		_ = cw.Write(agentCSVHeader())
		for _, row := range result.Agents {
			_ = cw.Write(agentCSVRow(row))
		}
		_ = cw.Write(agentCSVRow(result.Summary))
		cw.Flush()
		s.finishReportCSV(w, r, started)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleReportAgentIntervals(w http.ResponseWriter, r *http.Request) {
	if s.reportUnavailable(w, r) {
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	userID, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("user_id")), 10, 64)
	if err != nil || userID == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "user_id must be a positive integer", requestID(r.Context()))
		return
	}
	if s.users != nil {
		user, err := s.users.GetUserByID(r.Context(), userID)
		if err != nil {
			if errors.Is(err, store.ErrUserNotFound) {
				writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
				return
			}
			s.writeReportError(w, r, err)
			return
		}
		if strings.ToLower(strings.TrimSpace(user.Domain)) != strings.ToLower(strings.TrimSpace(domain)) {
			writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
			return
		}
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	from, to, ok := parseReportRange(w, r, maxTimelineRange)
	if !ok {
		return
	}
	loc, ok := s.reportLocation(w, r)
	if !ok {
		return
	}
	reportCtx, release, ok := s.withReportContext(w, r)
	if !ok {
		return
	}
	defer release()
	result, err := s.reportService.Timeline(reportCtx, domain, userID, from, to, loc)
	if err != nil {
		s.writeReportError(w, r, err)
		return
	}
	total := int64(len(result.Intervals))
	items := make([]reports.TimelineInterval, 0)
	if offset < len(result.Intervals) {
		end := offset + limit
		if end > len(result.Intervals) {
			end = len(result.Intervals)
		}
		items = append(items, result.Intervals[offset:end]...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"user_id": result.UserID,
		"from":    result.From,
		"to":      result.To,
		"items":   items,
		"total":   total,
		"limit":   limit,
		"offset":  offset,
	})
}

func (s *Server) writeReportError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		writeError(w, http.StatusGatewayTimeout, "REPORT_TIMEOUT", "report query timed out", requestID(r.Context()))
		return
	}
	if errors.Is(err, context.Canceled) || r.Context().Err() != nil {
		return
	}
	s.logger.Error("report query failed", "path", r.URL.Path, "error", err, "request_id", requestID(r.Context()))
	writeError(w, http.StatusInternalServerError, "REPORT_ERROR", "report query failed", requestID(r.Context()))
}

func (s *Server) startReportCSV(w http.ResponseWriter, kind string, from time.Time) *csv.Writer {
	filename := fmt.Sprintf("%s-report-%s.csv", kind, from.Format("20060102"))
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	return csv.NewWriter(w)
}

func (s *Server) finishReportCSV(w http.ResponseWriter, r *http.Request, started time.Time) {
	_ = w
	principal, _ := auth.PrincipalFromContext(r.Context())
	s.enqueueExplicitAudit(r, principal, "GET", r.URL.Path+"?format=csv", http.StatusOK, time.Since(started))
}

func queueCSVHeader(prefix string) []string {
	return append([]string{prefix},
		"offered", "finished", "unfinished", "answered", "abandoned", "timeout", "overflow",
		"unavailable", "canceled", "node_restart", "interrupted", "other",
		"answered_within_target", "service_level_pct", "answer_rate_pct", "abandonment_rate_pct",
		"avg_wait_seconds", "avg_answered_wait_seconds", "max_wait_seconds")
}

func queueCSVRow(name string, st reports.QueueStats) []string {
	return []string{
		csvSafeCell(name), i64(st.Offered), i64(st.Finished), i64(st.Unfinished), i64(st.Answered), i64(st.Abandoned),
		i64(st.Timeout), i64(st.Overflow), i64(st.Unavailable), i64(st.Canceled), i64(st.NodeRestart),
		i64(st.Interrupted), i64(st.Other), i64(st.AnsweredWithinTarget), f64(st.ServiceLevelPct),
		f64(st.AnswerRatePct), f64(st.AbandonmentRatePct), f64(st.AvgWaitSeconds),
		f64(st.AvgAnsweredWaitSeconds), i64(st.MaxWaitSeconds),
	}
}

func agentCSVHeader() []string {
	return []string{
		"user_id", "username", "display_name", "logged_in_seconds", "idle_seconds", "unavailable_seconds",
		"paused_seconds", "ringing_seconds", "talking_seconds", "wrap_up_seconds", "occupancy_pct",
		"offered", "answered", "missed", "answered_calls", "talk_seconds",
	}
}

func agentCSVRow(row reports.AgentRow) []string {
	return []string{
		i64(int64(row.UserID)), csvSafeCell(row.Username), csvSafeCell(row.DisplayName),
		i64(row.LoggedInSeconds), i64(row.IdleSeconds), i64(row.UnavailableSeconds),
		i64(row.PausedSeconds), i64(row.RingingSeconds), i64(row.TalkingSeconds),
		i64(row.WrapUpSeconds), f64(row.OccupancyPct), i64(row.Offered), i64(row.Answered),
		i64(row.Missed), i64(row.AnsweredCalls), i64(row.TalkSeconds),
	}
}

func i64(v int64) string   { return strconv.FormatInt(v, 10) }
func f64(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// csvSafeCell neutralizes spreadsheet formula injection for free-text cells.
// Spreadsheet tools may ignore leading whitespace/tab/newline before parsing a
// formula, so inspect the first non-whitespace character as well.
// Numeric cells and the fixed headers are controlled by the server.
func csvSafeCell(value string) string {
	if value == "" {
		return value
	}
	switch value[0] {
	case '\t', '\r', '\n':
		return "'" + value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + value
		}
	}
	return value
}
