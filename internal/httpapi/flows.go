package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	calendarmodel "github.com/sjlit/opencc/internal/calendar"
	callermodel "github.com/sjlit/opencc/internal/callerlist"
	flowmodel "github.com/sjlit/opencc/internal/flow"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/ivr"
	"github.com/sjlit/opencc/internal/queue"
)

var flowIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)

type flowBody struct {
	FlowID    string            `json:"flow_id"`
	Name      string            `json:"name"`
	Start     string            `json:"start"`
	Fallback  string            `json:"fallback"`
	Variables []ivr.VariableDef `json:"variables,omitempty"`
	Exports   []ivr.ExportDef   `json:"exports,omitempty"`
	Nodes     []ivr.NodeDef     `json:"nodes"`
	Layout    *ivr.FlowLayout   `json:"layout,omitempty"`
}

type flowPublishBody struct {
	Version int `json:"version"`
}

type flowResponse struct {
	Domain     string      `json:"domain"`
	FlowID     string      `json:"flow_id"`
	Name       string      `json:"name"`
	Version    int         `json:"version"`
	Active     bool        `json:"active"`
	Definition ivr.FlowDef `json:"definition"`
	Warnings   []ivr.Issue `json:"warnings,omitempty"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
}

type flowSummaryResponse struct {
	FlowID        string    `json:"flow_id"`
	Name          string    `json:"name"`
	LatestVersion int       `json:"latest_version"`
	ActiveVersion int       `json:"active_version"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type flowVersionResponse struct {
	Domain    string    `json:"domain"`
	FlowID    string    `json:"flow_id"`
	Name      string    `json:"name"`
	Version   int       `json:"version"`
	Active    bool      `json:"active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// handleFlowKinds exposes the registered node kinds, their outcomes and
// argument fields. It is static registry data and needs no store.
func (s *Server) handleFlowKinds(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, ivr.Catalog())
}

func (s *Server) handleFlows(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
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
	flows, total, err := s.flows.ListFlowsPage(r.Context(), flowmodel.FlowListFilter{
		Domain: domain, Query: queryString(r, "q"), Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	result := make([]flowSummaryResponse, 0, len(flows))
	for _, item := range flows {
		result = append(result, flowSummaryResponse{
			FlowID:        item.FlowID,
			Name:          item.Name,
			LatestVersion: item.LatestVersion,
			ActiveVersion: item.ActiveVersion,
			UpdatedAt:     item.UpdatedAt,
		})
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleFlowOptions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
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
	flows, total, err := s.flows.ListFlowsPage(r.Context(), flowmodel.FlowListFilter{
		Domain: domain, Query: queryString(r, "q"), Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	items := make([]flowOptionItem, 0, len(flows))
	for _, item := range flows {
		label := item.Name
		if label == "" {
			label = item.FlowID
		}
		items = append(items, flowOptionItem{
			Value: item.FlowID, Label: label + " (" + item.FlowID + ")", Enabled: true,
			FlowID: item.FlowID, Name: item.Name,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleFlow(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	version, ok := flowVersionQuery(w, r)
	if !ok {
		return
	}
	item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

type queueRef struct {
	nodeID string
	name   string
}

// queueRefs lists the queue nodes whose queue can be checked. A missing or
// malformed name is already a compile error; a templated name is only known
// while the flow runs.
func queueRefs(def *ivr.FlowDef) []queueRef {
	var refs []queueRef
	for _, node := range def.Nodes {
		if node.Runnable != "queue" || len(node.Arguments) == 0 {
			continue
		}
		var args struct {
			QueueName string `json:"queue_name"`
		}
		if json.Unmarshal(node.Arguments, &args) != nil {
			continue
		}
		name := strings.TrimSpace(args.QueueName)
		// A templated or malformed name is a compile error or only known at
		// runtime; it cannot be looked up here.
		if name == "" || strings.Contains(name, "${") || !queue.ValidQueueName(name) {
			continue
		}
		refs = append(refs, queueRef{nodeID: node.ID, name: name})
	}
	return refs
}

type calendarRef struct {
	nodeID string
	name   string
}

// calendarRefs lists schedule nodes whose calendar name is static and can be
// checked against the store. Templates and malformed names are left to Compile.
func calendarRefs(def *ivr.FlowDef) []calendarRef {
	var refs []calendarRef
	for _, node := range def.Nodes {
		if node.Runnable != "schedule" || len(node.Arguments) == 0 {
			continue
		}
		var args struct {
			Calendar string `json:"calendar"`
		}
		if json.Unmarshal(node.Arguments, &args) != nil {
			continue
		}
		name := strings.TrimSpace(args.Calendar)
		if name == "" || strings.Contains(name, "${") || !queue.ValidQueueName(name) {
			continue
		}
		refs = append(refs, calendarRef{nodeID: node.ID, name: name})
	}
	return refs
}

type callerListRef struct {
	nodeID string
	name   string
}

// callerListRefs lists static in_list("name") references in expression nodes.
func callerListRefs(def *ivr.FlowDef) []callerListRef {
	var refs []callerListRef
	seen := map[string]bool{}
	for _, node := range def.Nodes {
		if node.Runnable != "expression" || len(node.Arguments) == 0 {
			continue
		}
		var args struct {
			Expression string `json:"expression"`
		}
		if json.Unmarshal(node.Arguments, &args) != nil || args.Expression == "" {
			continue
		}
		for _, name := range ivr.ExpressionListRefs(args.Expression) {
			name = strings.TrimSpace(name)
			if name == "" || !queue.ValidQueueName(name) {
				continue
			}
			key := node.ID + "\x00" + name
			if seen[key] {
				continue
			}
			seen[key] = true
			refs = append(refs, callerListRef{nodeID: node.ID, name: name})
		}
	}
	return refs
}

type subflowRef struct {
	nodeID  string
	flowID  string
	version int
	inputs  map[string]string
	outputs map[string]string
}

// subflowRefs lists subflow nodes whose target contract can be checked
// against the store. Malformed arguments are left to Compile.
func subflowRefs(def *ivr.FlowDef) []subflowRef {
	var refs []subflowRef
	for _, node := range def.Nodes {
		if node.Runnable != "subflow" || len(node.Arguments) == 0 {
			continue
		}
		var args struct {
			FlowID  string            `json:"flow_id"`
			Version int               `json:"version"`
			Inputs  map[string]string `json:"inputs"`
			Outputs map[string]string `json:"outputs"`
		}
		if json.Unmarshal(node.Arguments, &args) != nil || strings.TrimSpace(args.FlowID) == "" {
			continue
		}
		refs = append(refs, subflowRef{
			nodeID: node.ID, flowID: strings.TrimSpace(args.FlowID), version: args.Version,
			inputs: args.Inputs, outputs: args.Outputs,
		})
	}
	return refs
}

// compileFlow compiles a definition, then adds the findings that need the
// store: referenced queues and subflows must exist in the caller's domain.
func (s *Server) compileFlow(ctx context.Context, domain string, def *ivr.FlowDef) (ivr.LintResult, error) {
	_, lint := ivr.Compile(def)
	if s.queues != nil {
		for _, ref := range queueRefs(def) {
			if _, err := s.queues.LoadQueue(ctx, domain, ref.name); err != nil {
				if errors.Is(err, queue.ErrQueueNotFound) {
					lint.Errors = append(lint.Errors, ivr.Issue{
						NodeID:  ref.nodeID,
						Field:   "queue_name",
						Code:    "QUEUE_NOT_FOUND",
						Message: fmt.Sprintf("queue %q not found", ref.name),
					})
					continue
				}
				return lint, err
			}
		}
	}
	if s.calendars != nil {
		for _, ref := range calendarRefs(def) {
			if _, err := s.calendars.GetCalendar(ctx, domain, ref.name); err != nil {
				if errors.Is(err, calendarmodel.ErrCalendarNotFound) {
					lint.Errors = append(lint.Errors, ivr.Issue{
						NodeID:  ref.nodeID,
						Field:   "calendar",
						Code:    "CALENDAR_NOT_FOUND",
						Message: fmt.Sprintf("calendar %q not found", ref.name),
					})
					continue
				}
				return lint, err
			}
		}
	}
	if s.callerLists != nil {
		for _, ref := range callerListRefs(def) {
			if _, err := s.callerLists.GetCallerList(ctx, domain, ref.name); err != nil {
				if errors.Is(err, callermodel.ErrCallerListNotFound) {
					lint.Errors = append(lint.Errors, ivr.Issue{
						NodeID:  ref.nodeID,
						Field:   "expression",
						Code:    "CALLER_LIST_NOT_FOUND",
						Message: fmt.Sprintf("caller list %q not found", ref.name),
					})
					continue
				}
				return lint, err
			}
		}
	}
	if s.flows != nil {
		for _, ref := range subflowRefs(def) {
			var child *ivr.FlowDef
			switch {
			case ref.flowID == def.ID && ref.version == 0:
				// A self reference with version 0 uses the currently active
				// stored version when one exists; fall back to the draft for
				// a flow that is about to be created.
				item, err := s.flows.LoadFlowVersion(ctx, domain, ref.flowID, 0)
				switch {
				case err == nil:
					child = &item.Definition
				case errors.Is(err, ivr.ErrFlowNotFound) || errors.Is(err, flowmodel.ErrFlowVersionNotFound):
					child = def
				default:
					return lint, err
				}
			default:
				item, err := s.flows.LoadFlowVersion(ctx, domain, ref.flowID, ref.version)
				if err != nil {
					if errors.Is(err, ivr.ErrFlowNotFound) || errors.Is(err, flowmodel.ErrFlowVersionNotFound) {
						lint.Errors = append(lint.Errors, ivr.Issue{
							NodeID:  ref.nodeID,
							Field:   "flow_id",
							Code:    "SUBFLOW_NOT_FOUND",
							Message: fmt.Sprintf("subflow %q (version %d) not found", ref.flowID, ref.version),
						})
						continue
					}
					return lint, err
				}
				child = &item.Definition
			}
			childVars := ivr.FlowVariables(child)
			inputNames := make([]string, 0, len(ref.inputs))
			for name := range ref.inputs {
				inputNames = append(inputNames, name)
			}
			sort.Strings(inputNames)
			for _, name := range inputNames {
				if !childVars[name] {
					lint.Warnings = append(lint.Warnings, ivr.Issue{
						NodeID:  ref.nodeID,
						Field:   "inputs",
						Code:    "SUBFLOW_INPUT_UNKNOWN",
						Message: fmt.Sprintf("subflow %q has no variable %q for input", ref.flowID, name),
					})
				}
			}
			outputNames := make([]string, 0, len(ref.outputs))
			for caller := range ref.outputs {
				outputNames = append(outputNames, caller)
			}
			sort.Strings(outputNames)
			for _, caller := range outputNames {
				childName := ref.outputs[caller]
				if !childVars[childName] {
					lint.Errors = append(lint.Errors, ivr.Issue{
						NodeID:  ref.nodeID,
						Field:   "outputs",
						Code:    "SUBFLOW_OUTPUT_UNKNOWN",
						Message: fmt.Sprintf("subflow %q has no variable %q for output %q", ref.flowID, childName, caller),
					})
				}
			}
		}
	}
	return lint, nil
}

func (s *Server) handleFlowCreate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body flowBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	flowID := strings.TrimSpace(body.FlowID)
	if flowID == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "flow_id is required", requestID(r.Context()))
		return
	}
	flow, lint, err := s.flowFromBody(r.Context(), domain, flowID, body, true)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	item, err := s.flows.CreateFlow(r.Context(), domain, flow)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusCreated, flowResponseWithWarnings(*item, lint.Warnings))
}

func (s *Server) handleFlowVersions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	limit, offset, err := parsePageQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	items, total, err := s.flows.ListFlowVersionsPage(r.Context(), domain, flowID, limit, offset)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	result := make([]flowVersionResponse, 0, len(items))
	for _, item := range items {
		result = append(result, flowVersionResponse{
			Domain:    item.Domain,
			FlowID:    item.FlowID,
			Name:      item.Name,
			Version:   item.Version,
			Active:    item.Active,
			CreatedAt: item.CreatedAt,
			UpdatedAt: item.UpdatedAt,
		})
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleFlowVersionOptions(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	limit, offset, err := parseOptionPage(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	items, total, err := s.flows.ListFlowVersionsPage(r.Context(), domain, flowID, limit, offset)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	options := make([]flowVersionOptionItem, 0, len(items))
	for _, item := range items {
		label := "v" + strconv.Itoa(item.Version)
		if item.Active {
			label += "（当前发布）"
		}
		options = append(options, flowVersionOptionItem{
			Value: item.Version, Label: label, Enabled: true,
			Version: item.Version, Active: item.Active,
		})
	}
	writeOptions(w, r, limit, offset, options, total)
}

func (s *Server) handleFlowVersion(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	version, ok := flowVersionPath(w, r)
	if !ok {
		return
	}
	item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

func (s *Server) handleFlowVersionCreate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var body flowBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.FlowID != "" && strings.TrimSpace(body.FlowID) != flowID {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "flow_id does not match path", requestID(r.Context()))
		return
	}
	flow, lint, err := s.flowFromBody(r.Context(), domain, flowID, body, false)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	item, err := s.flows.CreateFlowVersion(r.Context(), domain, flowID, flow)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, flowResponseWithWarnings(*item, lint.Warnings))
}

func (s *Server) handleFlowPublish(w http.ResponseWriter, r *http.Request) {
	s.handleFlowRelease(w, r, false)
}

func (s *Server) handleFlowRollback(w http.ResponseWriter, r *http.Request) {
	s.handleFlowRelease(w, r, true)
}

func (s *Server) handleFlowRelease(w http.ResponseWriter, r *http.Request, rollback bool) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var body flowPublishBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Version <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "version is required", requestID(r.Context()))
		return
	}
	if err := s.flows.PublishFlowVersionChecked(r.Context(), domain, flowID, body.Version, rollback); err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, body.Version)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, flowResponseFrom(*item))
}

type flowValidateResponse struct {
	FlowID   string      `json:"flow_id"`
	Valid    bool        `json:"valid"`
	Errors   []ivr.Issue `json:"errors"`
	Warnings []ivr.Issue `json:"warnings"`
}

// handleFlowValidate is a dry-run for a new version. With a JSON body it
// validates the submitted definition; without a body it audits the stored
// version (?version=N or the active release version).
func (s *Server) handleFlowValidate(w http.ResponseWriter, r *http.Request) {
	if s.flows == nil {
		writeFlowUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	flowID := r.PathValue("flow_id")
	if !flowIDPattern.MatchString(flowID) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid flow_id", requestID(r.Context()))
		return
	}
	var def ivr.FlowDef
	if r.ContentLength == 0 {
		version, ok := flowVersionQuery(w, r)
		if !ok {
			return
		}
		item, err := s.flows.LoadFlowVersion(r.Context(), domain, flowID, version)
		if err != nil {
			s.writeFlowError(w, r, err)
			return
		}
		def = item.Definition
	} else {
		var body flowBody
		if err := decodeJSONBody(w, r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
			return
		}
		if body.FlowID != "" && strings.TrimSpace(body.FlowID) != flowID {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "flow_id does not match path", requestID(r.Context()))
			return
		}
		def = ivr.FlowDef{
			ID:        flowID,
			Domain:    domain,
			Name:      strings.TrimSpace(body.Name),
			Start:     strings.TrimSpace(body.Start),
			Fallback:  strings.TrimSpace(body.Fallback),
			Variables: body.Variables,
			Exports:   body.Exports,
			Nodes:     body.Nodes,
			Layout:    body.Layout,
		}
	}
	result, err := s.compileFlow(r.Context(), domain, &def)
	if err != nil {
		s.writeFlowError(w, r, err)
		return
	}
	if len(def.Name) > 128 {
		result.Errors = append(result.Errors, ivr.Issue{Code: "NAME_TOO_LONG", Message: "name is too long"})
	}
	if result.Errors == nil {
		result.Errors = []ivr.Issue{}
	}
	if result.Warnings == nil {
		result.Warnings = []ivr.Issue{}
	}
	writeJSON(w, http.StatusOK, flowValidateResponse{
		FlowID:   flowID,
		Valid:    result.Valid(),
		Errors:   result.Errors,
		Warnings: result.Warnings,
	})
}

func flowVersionQuery(w http.ResponseWriter, r *http.Request) (int, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("version"))
	if raw == "" {
		return 0, true
	}
	version, err := strconv.Atoi(raw)
	if err != nil || version <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid version", requestID(r.Context()))
		return 0, false
	}
	return version, true
}

func flowVersionPath(w http.ResponseWriter, r *http.Request) (int, bool) {
	version, err := strconv.Atoi(strings.TrimSpace(r.PathValue("version")))
	if err != nil || version <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid version", requestID(r.Context()))
		return 0, false
	}
	return version, true
}

func (s *Server) flowFromBody(ctx context.Context, domain, flowID string, body flowBody, requireName bool) (ivr.FlowDef, ivr.LintResult, error) {
	if !flowIDPattern.MatchString(flowID) {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: invalid flow_id", flowmodel.ErrFlowInvalid)
	}
	name := strings.TrimSpace(body.Name)
	if requireName && name == "" {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: name is required", flowmodel.ErrFlowInvalid)
	}
	if len(name) > 128 {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: name is too long", flowmodel.ErrFlowInvalid)
	}
	if len(body.Nodes) == 0 {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: nodes are required", flowmodel.ErrFlowInvalid)
	}
	if len(body.Nodes) > ivr.MaxFlowNodes {
		return ivr.FlowDef{}, ivr.LintResult{}, fmt.Errorf("%w: too many nodes", flowmodel.ErrFlowInvalid)
	}
	def := ivr.FlowDef{
		ID:        flowID,
		Domain:    domain,
		Name:      name,
		Start:     strings.TrimSpace(body.Start),
		Fallback:  strings.TrimSpace(body.Fallback),
		Variables: body.Variables,
		Exports:   body.Exports,
		Nodes:     body.Nodes,
		Layout:    body.Layout,
	}
	lint, err := s.compileFlow(ctx, domain, &def)
	if err != nil {
		return def, lint, err
	}
	if !lint.Valid() {
		return def, lint, fmt.Errorf("%w: %v", flowmodel.ErrFlowInvalid, &ivr.ValidationError{Issues: lint.Errors})
	}
	return def, lint, nil
}

func flowResponseFrom(item flowmodel.FlowVersion) flowResponse {
	return flowResponse{
		Domain:     item.Domain,
		FlowID:     item.FlowID,
		Name:       item.Name,
		Version:    item.Version,
		Active:     item.Active,
		Definition: item.Definition,
		CreatedAt:  item.CreatedAt,
		UpdatedAt:  item.UpdatedAt,
	}
}

func flowResponseWithWarnings(item flowmodel.FlowVersion, warnings []ivr.Issue) flowResponse {
	response := flowResponseFrom(item)
	response.Warnings = warnings
	return response
}

func writeFlowUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "FLOW_STORE_UNAVAILABLE", "flow store is not configured", requestID(r.Context()))
}

func (s *Server) writeFlowError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ivr.ErrFlowNotFound):
		writeError(w, http.StatusNotFound, "FLOW_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowVersionNotFound):
		writeError(w, http.StatusNotFound, "FLOW_VERSION_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowVersionActionMismatch):
		writeError(w, http.StatusConflict, "FLOW_VERSION_ACTION_MISMATCH", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowExists):
		writeError(w, http.StatusConflict, "FLOW_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, flowmodel.ErrFlowInvalid):
		writeError(w, http.StatusBadRequest, "FLOW_INVALID", err.Error(), requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("flow store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "FLOW_STORE_TIMEOUT", "flow store timed out", requestID(r.Context()))
	default:
		s.logger.Error("flow store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "FLOW_STORE_ERROR", "flow store error", requestID(r.Context()))
	}
}
