package telephony

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
)

var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrCallNotFound    = errors.New("call not found")
	ErrCallNotActive   = errors.New("call has no active legs")
	ErrNodeUnavailable = errors.New("esl node is not available")
	ErrNoActiveCall    = errors.New("extension has no active call")
)

var (
	endpointPattern    = regexp.MustCompile(`^[A-Za-z0-9_./:@+\-*#]+$`)
	targetPattern      = regexp.MustCompile(`^[A-Za-z0-9_+*#@.\-]+$`)
	contextPattern     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	legIDPattern       = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	varKeyPattern      = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	callerIDPattern    = regexp.MustCompile(`^[A-Za-z0-9_+.\-]+$`)
	hangupCauseRegex   = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	extensionPattern   = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	rolePattern        = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	userEndpointRegexp = regexp.MustCompile(`^user/([^@/]+)(?:@[^/]+)?$`)
)

type OriginateRequest struct {
	Node      string
	Endpoint  string
	Extension string
	Role      string
	CallerID  string
	Timeout   int
	Vars      map[string]string
}

type OriginateResult struct {
	Node   string
	CallID string
	JobID  string
}

type ExtensionResult struct {
	Extension string `json:"extension"`
	CallID    string `json:"call_id,omitempty"`
	Node      string `json:"node,omitempty"`
}

type TransferRequest struct {
	Target  string
	Context string
	Leg     string // a, b or both
}

// CallService is the write-side call control API. New commands should be added
// here only when they have a real caller.
type CallService interface {
	Originate(ctx context.Context, req OriginateRequest) (OriginateResult, error)
	Hangup(ctx context.Context, key CallKey, cause string) error
	Transfer(ctx context.Context, key CallKey, req TransferRequest) error
	Hold(ctx context.Context, key CallKey) error
	Unhold(ctx context.Context, key CallKey) error
	Mute(ctx context.Context, key CallKey) error
	Unmute(ctx context.Context, key CallKey) error
}

// ExtensionService is the extension-centric control surface. An extension has
// at most one active call, so a command does not need a call ID.
type ExtensionService interface {
	Extension(ctx context.Context, extension string) (ExtensionInfo, error)
	AnswerExtension(ctx context.Context, extension string) (ExtensionResult, error)
	HangupExtension(ctx context.Context, extension, cause string) (ExtensionResult, error)
	TransferExtension(ctx context.Context, extension string, req TransferRequest) (ExtensionResult, error)
	HoldExtension(ctx context.Context, extension string) (ExtensionResult, error)
	UnholdExtension(ctx context.Context, extension string) (ExtensionResult, error)
	MuteExtension(ctx context.Context, extension string) (ExtensionResult, error)
	UnmuteExtension(ctx context.Context, extension string) (ExtensionResult, error)
}

type Service struct {
	calls  *Manager
	nodes  *esl.NodeManager
	logger *slog.Logger
}

func NewService(calls *Manager, nodes *esl.NodeManager, logger *slog.Logger) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{calls: calls, nodes: nodes, logger: logger}
}

func (s *Service) Originate(ctx context.Context, req OriginateRequest) (OriginateResult, error) {
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" || len(endpoint) > 512 || !endpointPattern.MatchString(endpoint) {
		return OriginateResult{}, fmt.Errorf("%w: invalid endpoint", ErrInvalidArgument)
	}
	if req.Timeout < 0 || req.Timeout > 3600 {
		return OriginateResult{}, fmt.Errorf("%w: timeout must be between 0 and 3600", ErrInvalidArgument)
	}
	callerID := strings.TrimSpace(req.CallerID)
	if callerID != "" && (len(callerID) > 128 || !callerIDPattern.MatchString(callerID)) {
		return OriginateResult{}, fmt.Errorf("%w: invalid caller_id", ErrInvalidArgument)
	}
	if len(req.Vars) > 32 {
		return OriginateResult{}, fmt.Errorf("%w: too many vars", ErrInvalidArgument)
	}

	extension := strings.TrimSpace(req.Extension)
	if extension == "" {
		extension = extensionFromEndpoint(endpoint)
	}
	if extension != "" && !extensionPattern.MatchString(extension) {
		return OriginateResult{}, fmt.Errorf("%w: invalid extension", ErrInvalidArgument)
	}
	role := strings.TrimSpace(req.Role)
	if role != "" && !rolePattern.MatchString(role) {
		return OriginateResult{}, fmt.Errorf("%w: invalid role", ErrInvalidArgument)
	}

	callID := uuid.NewString()
	reserved := false
	if extension != "" && s.calls != nil {
		if err := s.calls.TryReserveExtension(extension, callID); err != nil {
			return OriginateResult{}, err
		}
		reserved = true
	}
	releaseReservation := func() {
		if reserved {
			s.calls.ReleaseExtensionReservation(extension, callID)
		}
	}

	vars := make(map[string]string, len(req.Vars)+6)
	for key, value := range req.Vars {
		if !varKeyPattern.MatchString(key) || len(key) > 64 {
			return OriginateResult{}, fmt.Errorf("%w: invalid var name %q", ErrInvalidArgument, key)
		}
		if len(value) > 256 || strings.ContainsAny(value, ",{}\r\n") {
			return OriginateResult{}, fmt.Errorf("%w: invalid value for var %q", ErrInvalidArgument, key)
		}
		vars[key] = value
	}
	node, err := s.node(req.Node)
	if err != nil {
		releaseReservation()
		return OriginateResult{}, err
	}
	vars["cc_call_id"] = callID
	vars["cc_primary"] = "true"
	addExportVars(vars, "cc_call_id")
	if extension != "" {
		vars["cc_extension"] = extension
		if role == "" {
			role = "callee"
		}
		vars["cc_role"] = role
	}
	if callerID != "" {
		vars["origination_caller_id_number"] = callerID
	}
	if req.Timeout > 0 {
		vars["originate_timeout"] = strconv.Itoa(req.Timeout)
	}

	keys := make([]string, 0, len(vars))
	for key := range vars {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var command strings.Builder
	command.WriteString("originate ")
	command.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			command.WriteByte(',')
		}
		command.WriteString(key)
		command.WriteByte('=')
		command.WriteString(vars[key])
	}
	command.WriteByte('}')
	command.WriteString(endpoint)
	command.WriteString(" &park()")

	s.logger.Debug("originate command", "node", node.Name(), "command", command.String())
	jobID, err := node.BGAPI(ctx, command.String())
	if err != nil {
		releaseReservation()
		return OriginateResult{}, fmt.Errorf("originate: %w", err)
	}
	s.logger.Info("originate submitted",
		"node", node.Name(), "call_id", callID, "endpoint", endpoint, "job_id", jobID)
	return OriginateResult{Node: node.Name(), CallID: callID, JobID: jobID}, nil
}

func (s *Service) Hangup(ctx context.Context, key CallKey, cause string) error {
	info, node, err := s.callAndNode(key)
	if err != nil {
		return err
	}
	cause = strings.TrimSpace(cause)
	if cause == "" {
		cause = "NORMAL_CLEARING"
	}
	if !hangupCauseRegex.MatchString(cause) {
		return fmt.Errorf("%w: invalid hangup cause", ErrInvalidArgument)
	}
	leg, err := activeLeg(info, "")
	if err != nil {
		return err
	}
	if err := node.Hangup(ctx, leg.ID, cause); err != nil {
		return fmt.Errorf("hangup leg %s: %w", leg.ID, err)
	}
	s.logger.Info("hangup requested", "call_id", key.ID, "node", key.Node, "leg", leg.ID, "cause", cause)
	return nil
}

func (s *Service) Transfer(ctx context.Context, key CallKey, req TransferRequest) error {
	target := strings.TrimSpace(req.Target)
	if target == "" || len(target) > 128 || !targetPattern.MatchString(target) {
		return fmt.Errorf("%w: invalid transfer target", ErrInvalidArgument)
	}
	contextName := strings.TrimSpace(req.Context)
	if contextName != "" && (len(contextName) > 64 || !contextPattern.MatchString(contextName)) {
		return fmt.Errorf("%w: invalid transfer context", ErrInvalidArgument)
	}
	legPreference := strings.ToLower(strings.TrimSpace(req.Leg))
	switch legPreference {
	case "", "a", "b", "both":
	default:
		return fmt.Errorf("%w: leg must be a, b or both", ErrInvalidArgument)
	}

	info, node, err := s.callAndNode(key)
	if err != nil {
		return err
	}
	leg, err := activeLeg(info, legPreference)
	if err != nil {
		return err
	}
	args := []string{"uuid_transfer", leg.ID}
	switch legPreference {
	case "b":
		args = append(args, "-bleg")
	case "both":
		args = append(args, "-both")
	}
	args = append(args, target)
	if contextName != "" {
		args = append(args, "XML", contextName)
	}
	if _, err := node.API(ctx, strings.Join(args, " ")); err != nil {
		return fmt.Errorf("transfer: %w", err)
	}
	s.logger.Info("transfer requested",
		"call_id", key.ID, "node", key.Node, "leg", leg.ID, "target", target, "context", contextName)
	return nil
}

func (s *Service) Hold(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "hold", func(leg *LegInfo) string {
		return "uuid_hold " + leg.ID
	})
}

func (s *Service) Unhold(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "unhold", func(leg *LegInfo) string {
		return "uuid_hold " + leg.ID + " off"
	})
}

func (s *Service) Mute(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "mute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.ID + " start read mute"
	})
}

func (s *Service) Unmute(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "unmute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.ID + " stop"
	})
}

func (s *Service) simpleControl(ctx context.Context, key CallKey, action string, command func(*LegInfo) string) error {
	info, node, err := s.callAndNode(key)
	if err != nil {
		return err
	}
	leg, err := activeLeg(info, "")
	if err != nil {
		return err
	}
	if _, err := node.API(ctx, command(leg)); err != nil {
		return fmt.Errorf("%s: %w", action, err)
	}
	switch action {
	case "hold":
		s.setHeld(key, leg.ID, true)
	case "unhold":
		s.setHeld(key, leg.ID, false)
	}
	s.logger.Info(action+" requested", "call_id", key.ID, "node", key.Node, "leg", leg.ID)
	return nil
}

func (s *Service) callAndNode(key CallKey) (CallInfo, *esl.Client, error) {
	if s.calls == nil || s.nodes == nil {
		return CallInfo{}, nil, ErrNodeUnavailable
	}
	call, ok := s.calls.Get(key)
	if !ok {
		return CallInfo{}, nil, ErrCallNotFound
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		return CallInfo{}, nil, ErrCallNotFound
	}
	node, err := s.node(key.Node)
	if err != nil {
		return CallInfo{}, nil, err
	}
	return info, node, nil
}

func (s *Service) node(name string) (*esl.Client, error) {
	if s.nodes == nil {
		return nil, ErrNodeUnavailable
	}
	name = strings.TrimSpace(name)
	if name != "" {
		node, ok := s.nodes.Get(name)
		if !ok || !node.Connected() {
			return nil, ErrNodeUnavailable
		}
		return node, nil
	}
	for _, stats := range s.nodes.Stats() {
		if !stats.Connected {
			continue
		}
		if node, ok := s.nodes.Get(stats.Name); ok {
			return node, nil
		}
	}
	return nil, ErrNodeUnavailable
}

func activeLeg(info CallInfo, preference string) (*LegInfo, error) {
	var primary, alternate *LegInfo
	for i := range info.LegDetails {
		leg := &info.LegDetails[i]
		if leg.State == string(LegEnded) {
			continue
		}
		if !legIDPattern.MatchString(leg.ID) {
			continue
		}
		if leg.Primary && primary == nil {
			primary = leg
		} else if alternate == nil {
			alternate = leg
		}
	}
	switch preference {
	case "b":
		if alternate != nil {
			return alternate, nil
		}
	case "", "a", "both":
		if primary != nil {
			return primary, nil
		}
		if alternate != nil {
			return alternate, nil
		}
	}
	return nil, ErrCallNotActive
}
