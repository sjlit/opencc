// Package flowservice owns flow definition validation, version publishing and
// the cross-store reference checks used by the flow administration API.
package flowservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	calendarmodel "github.com/sjlit/opencc/internal/calendar"
	callermodel "github.com/sjlit/opencc/internal/callerlist"
	"github.com/sjlit/opencc/internal/flow"
	"github.com/sjlit/opencc/internal/queue"
)

const configNotifyTimeout = 2 * time.Second

type Store interface {
	ListFlowsPage(ctx context.Context, filter flow.FlowListFilter) ([]flow.FlowSummary, int64, error)
	ListFlowVersionsPage(ctx context.Context, domain, flowID string, limit, offset int) ([]flow.FlowVersionInfo, int64, error)
	LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*flow.FlowVersion, error)
	CreateFlow(ctx context.Context, domain string, definition flow.FlowDef) (*flow.FlowVersion, error)
	CreateFlowVersion(ctx context.Context, domain, flowID string, definition flow.FlowDef) (*flow.FlowVersion, error)
	PublishFlowVersionChecked(ctx context.Context, domain, flowID string, version int, rollback bool) error
}

type QueueLookup interface {
	LoadQueue(ctx context.Context, domain, name string) (*queue.QueueDefinition, error)
}

type CalendarLookup interface {
	GetCalendar(ctx context.Context, domain, name string) (*calendarmodel.Calendar, error)
}

type CallerListLookup interface {
	GetCallerList(ctx context.Context, domain, name string) (*callermodel.CallerList, error)
}

// Language is the flow compiler and node catalog port. The IVR package
// provides the production implementation.
type Language interface {
	Compile(def *flow.FlowDef) flow.LintResult
	FlowVariables(def *flow.FlowDef) map[string]bool
	ExpressionListRefs(text string) []string
	Catalog() flow.KindCatalog
}

type ConfigNotifier interface {
	Notify()
}

type Options struct {
	Store       Store
	Queues      QueueLookup
	Calendars   CalendarLookup
	CallerLists CallerListLookup
	Language    Language
	Config      ConfigNotifier
}

type Service struct {
	store       Store
	queues      QueueLookup
	calendars   CalendarLookup
	callerLists CallerListLookup
	language    Language
	config      ConfigNotifier
}

func New(options Options) *Service {
	return &Service{
		store:       options.Store,
		queues:      options.Queues,
		calendars:   options.Calendars,
		callerLists: options.CallerLists,
		language:    options.Language,
		config:      options.Config,
	}
}

func (s *Service) ListFlowsPage(ctx context.Context, filter flow.FlowListFilter) ([]flow.FlowSummary, int64, error) {
	return s.store.ListFlowsPage(ctx, filter)
}

func (s *Service) ListFlowVersionsPage(ctx context.Context, domain, flowID string, limit, offset int) ([]flow.FlowVersionInfo, int64, error) {
	return s.store.ListFlowVersionsPage(ctx, domain, flowID, limit, offset)
}

func (s *Service) LoadFlowVersion(ctx context.Context, domain, flowID string, version int) (*flow.FlowVersion, error) {
	return s.store.LoadFlowVersion(ctx, domain, flowID, version)
}

func (s *Service) Catalog() flow.KindCatalog {
	if s == nil || s.language == nil {
		return flow.KindCatalog{}
	}
	return s.language.Catalog()
}

// CreateFlow validates and stores the first version of a flow.
func (s *Service) CreateFlow(ctx context.Context, domain, flowID string, def flow.FlowDef) (*flow.FlowVersion, flow.LintResult, error) {
	def, lint, err := s.prepareWrite(ctx, domain, flowID, def, true)
	if err != nil {
		return nil, lint, err
	}
	item, err := s.store.CreateFlow(ctx, domain, def)
	if err != nil {
		return nil, lint, err
	}
	s.notifyConfig(ctx)
	return item, lint, nil
}

// CreateFlowVersion validates and stores a new draft version. It does not
// change the active release and therefore does not notify config consumers.
func (s *Service) CreateFlowVersion(ctx context.Context, domain, flowID string, def flow.FlowDef) (*flow.FlowVersion, flow.LintResult, error) {
	def, lint, err := s.prepareWrite(ctx, domain, flowID, def, false)
	if err != nil {
		return nil, lint, err
	}
	item, err := s.store.CreateFlowVersion(ctx, domain, flowID, def)
	if err != nil {
		return nil, lint, err
	}
	return item, lint, nil
}

func (s *Service) Publish(ctx context.Context, domain, flowID string, version int, rollback bool) (*flow.FlowVersion, error) {
	if !flow.ValidID(flowID) {
		return nil, fmt.Errorf("%w: invalid flow_id", flow.ErrFlowInvalid)
	}
	if err := s.store.PublishFlowVersionChecked(ctx, domain, flowID, version, rollback); err != nil {
		return nil, err
	}
	s.notifyConfig(ctx)
	return s.store.LoadFlowVersion(ctx, domain, flowID, version)
}

// ValidateDefinition compiles a draft definition and checks store-backed
// references. It returns the full lint result without wrapping lint errors.
func (s *Service) ValidateDefinition(ctx context.Context, domain, flowID string, def flow.FlowDef) (flow.LintResult, error) {
	def = prepareDefinition(domain, flowID, def)
	lint, err := s.compile(ctx, domain, &def)
	if err != nil {
		return lint, err
	}
	if len(def.Name) > 128 {
		lint.Errors = append(lint.Errors, flow.Issue{Code: "NAME_TOO_LONG", Message: "name is too long"})
	}
	if lint.Errors == nil {
		lint.Errors = []flow.Issue{}
	}
	if lint.Warnings == nil {
		lint.Warnings = []flow.Issue{}
	}
	return lint, nil
}

// ValidateVersion audits a stored flow version.
func (s *Service) ValidateVersion(ctx context.Context, domain, flowID string, version int) (flow.LintResult, error) {
	item, err := s.store.LoadFlowVersion(ctx, domain, flowID, version)
	if err != nil {
		return flow.LintResult{}, err
	}
	return s.ValidateDefinition(ctx, domain, flowID, item.Definition)
}

func (s *Service) prepareWrite(
	ctx context.Context, domain, flowID string, def flow.FlowDef, requireName bool,
) (flow.FlowDef, flow.LintResult, error) {
	if !flow.ValidID(flowID) {
		return flow.FlowDef{}, flow.LintResult{}, fmt.Errorf("%w: invalid flow_id", flow.ErrFlowInvalid)
	}
	def = prepareDefinition(domain, flowID, def)
	name := strings.TrimSpace(def.Name)
	if requireName && name == "" {
		return def, flow.LintResult{}, fmt.Errorf("%w: name is required", flow.ErrFlowInvalid)
	}
	if len(name) > 128 {
		return def, flow.LintResult{}, fmt.Errorf("%w: name is too long", flow.ErrFlowInvalid)
	}
	if len(def.Nodes) == 0 {
		return def, flow.LintResult{}, fmt.Errorf("%w: nodes are required", flow.ErrFlowInvalid)
	}
	if len(def.Nodes) > flow.MaxFlowNodes {
		return def, flow.LintResult{}, fmt.Errorf("%w: too many nodes", flow.ErrFlowInvalid)
	}
	lint, err := s.compile(ctx, domain, &def)
	if err != nil {
		return def, lint, err
	}
	if !lint.Valid() {
		return def, lint, fmt.Errorf("%w: %v", flow.ErrFlowInvalid, &flow.ValidationError{Issues: lint.Errors})
	}
	return def, lint, nil
}

func prepareDefinition(domain, flowID string, def flow.FlowDef) flow.FlowDef {
	def.ID = flowID
	def.Domain = domain
	def.Name = strings.TrimSpace(def.Name)
	def.Start = strings.TrimSpace(def.Start)
	def.Fallback = strings.TrimSpace(def.Fallback)
	return def
}

func (s *Service) notifyConfig(ctx context.Context) {
	if s == nil || s.config == nil {
		return
	}
	if waiter, ok := s.config.(interface {
		NotifyAndWaitRouting(context.Context)
	}); ok {
		waitCtx, cancel := context.WithTimeout(ctx, configNotifyTimeout)
		waiter.NotifyAndWaitRouting(waitCtx)
		cancel()
		return
	}
	s.config.Notify()
}

type queueRef struct {
	nodeID string
	name   string
}

func queueRefs(def *flow.FlowDef) []queueRef {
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

func calendarRefs(def *flow.FlowDef) []calendarRef {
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

func (s *Service) callerListRefs(def *flow.FlowDef) []callerListRef {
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
		for _, name := range s.language.ExpressionListRefs(args.Expression) {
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

func subflowRefs(def *flow.FlowDef) []subflowRef {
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

// compile compiles a definition and adds the findings that need the store:
// referenced queues, calendars, caller lists and subflows must exist in the
// caller's domain.
func (s *Service) compile(ctx context.Context, domain string, def *flow.FlowDef) (flow.LintResult, error) {
	if s.language == nil {
		return flow.LintResult{}, errors.New("flow language is not configured")
	}
	lint := s.language.Compile(def)
	if s.queues != nil {
		for _, ref := range queueRefs(def) {
			if _, err := s.queues.LoadQueue(ctx, domain, ref.name); err != nil {
				if errors.Is(err, queue.ErrQueueNotFound) {
					lint.Errors = append(lint.Errors, flow.Issue{
						NodeID: ref.nodeID, Field: "queue_name", Code: "QUEUE_NOT_FOUND",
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
					lint.Errors = append(lint.Errors, flow.Issue{
						NodeID: ref.nodeID, Field: "calendar", Code: "CALENDAR_NOT_FOUND",
						Message: fmt.Sprintf("calendar %q not found", ref.name),
					})
					continue
				}
				return lint, err
			}
		}
	}
	if s.callerLists != nil {
		for _, ref := range s.callerListRefs(def) {
			if _, err := s.callerLists.GetCallerList(ctx, domain, ref.name); err != nil {
				if errors.Is(err, callermodel.ErrCallerListNotFound) {
					lint.Errors = append(lint.Errors, flow.Issue{
						NodeID: ref.nodeID, Field: "expression", Code: "CALLER_LIST_NOT_FOUND",
						Message: fmt.Sprintf("caller list %q not found", ref.name),
					})
					continue
				}
				return lint, err
			}
		}
	}
	if s.store != nil {
		for _, ref := range subflowRefs(def) {
			var child *flow.FlowDef
			switch {
			case ref.flowID == def.ID && ref.version == 0:
				item, err := s.store.LoadFlowVersion(ctx, domain, ref.flowID, 0)
				switch {
				case err == nil:
					child = &item.Definition
				case errors.Is(err, flow.ErrFlowNotFound) || errors.Is(err, flow.ErrFlowVersionNotFound):
					child = def
				default:
					return lint, err
				}
			default:
				item, err := s.store.LoadFlowVersion(ctx, domain, ref.flowID, ref.version)
				if err != nil {
					if errors.Is(err, flow.ErrFlowNotFound) || errors.Is(err, flow.ErrFlowVersionNotFound) {
						lint.Errors = append(lint.Errors, flow.Issue{
							NodeID: ref.nodeID, Field: "flow_id", Code: "SUBFLOW_NOT_FOUND",
							Message: fmt.Sprintf("subflow %q (version %d) not found", ref.flowID, ref.version),
						})
						continue
					}
					return lint, err
				}
				child = &item.Definition
			}
			childVars := s.language.FlowVariables(child)
			inputNames := make([]string, 0, len(ref.inputs))
			for name := range ref.inputs {
				inputNames = append(inputNames, name)
			}
			sort.Strings(inputNames)
			for _, name := range inputNames {
				if !childVars[name] {
					lint.Warnings = append(lint.Warnings, flow.Issue{
						NodeID: ref.nodeID, Field: "inputs", Code: "SUBFLOW_INPUT_UNKNOWN",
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
					lint.Errors = append(lint.Errors, flow.Issue{
						NodeID: ref.nodeID, Field: "outputs", Code: "SUBFLOW_OUTPUT_UNKNOWN",
						Message: fmt.Sprintf("subflow %q has no variable %q for output %q", ref.flowID, childName, caller),
					})
				}
			}
		}
	}
	return lint, nil
}
