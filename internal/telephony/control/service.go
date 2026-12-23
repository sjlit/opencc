package control

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/sjlit/opencc/internal/esl"
	"github.com/sjlit/opencc/internal/telephony/types"
)

var (
	endpointPattern     = types.EndpointPattern
	targetPattern       = types.TargetPattern
	contextPattern      = types.ContextPattern
	legIDPattern        = types.LegIDPattern
	varKeyPattern       = types.VarKeyPattern
	callerIDPattern     = types.CallerIDPattern
	hangupCauseRegex    = types.HangupCausePattern
	deviceNumberPattern = types.DeviceNumberPattern
	rolePattern         = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
	domainPattern       = types.DomainPattern
	userEndpointRegexp  = regexp.MustCompile(`^user/([^/@]+)(?:@([^/]+))?$`)
)

type OriginateRequest struct {
	Domain         string
	Node           string
	Endpoint       string
	DeviceNumber   string
	UserID         uint64
	LegRole        string
	CallerIDNumber string
	Timeout        int
	Vars           map[string]string
}

type OriginateResult struct {
	Domain string
	Node   string
	CallID string
	JobID  string
}

type DeviceResult struct {
	DeviceNumber string `json:"device_number"`
	UserID       uint64 `json:"user_id,omitempty"`
	Domain       string `json:"domain,omitempty"`
	CallID       string `json:"call_id,omitempty"`
	Node         string `json:"node,omitempty"`
	ConnectID    string `json:"connect_id,omitempty"`
}

type TransferRequest struct {
	Target       string
	TargetDomain string
	Context      string
	TransferMode string // device (default) or dialplan
	Leg          string // a, b or both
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

// DeviceService is the device-centric control surface. A device has at most
// one active call inside one domain, so a command does not need a call ID.
type DeviceService interface {
	Device(ctx context.Context, domain, number string) (DeviceInfo, error)
	Agents(ctx context.Context, domain string) ([]AgentView, error)
	AgentLogin(ctx context.Context, domain string, userID uint64, deviceNumber string) (AgentView, error)
	AgentLogout(ctx context.Context, domain string, userID uint64) (AgentView, error)
	AgentPause(ctx context.Context, domain string, userID uint64, reason string) (AgentView, error)
	AgentResume(ctx context.Context, domain string, userID uint64) (AgentView, error)
	AnswerDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	HangupDevice(ctx context.Context, domain, number, cause string) (DeviceResult, error)
	TransferDevice(ctx context.Context, domain, number string, req TransferRequest) (DeviceResult, error)
	HoldDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	UnholdDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	MuteDevice(ctx context.Context, domain, number string) (DeviceResult, error)
	UnmuteDevice(ctx context.Context, domain, number string) (DeviceResult, error)
}

// UserLookup resolves an external originate user_id inside the active domain.
// The callback is optional so unit tests and single-purpose embedders do not
// need a user store.
type UserLookup func(ctx context.Context, id uint64) (domain string, enabled, found bool, err error)

type ServiceOptions struct {
	Domains    *DomainRouter
	Connect    *ConnectManager
	UserLookup UserLookup
}

type Service struct {
	calls      *Manager
	nodes      *esl.NodeManager
	logger     *slog.Logger
	domains    *DomainRouter
	connect    *ConnectManager
	userLookup UserLookup
}

func NewService(calls *Manager, nodes *esl.NodeManager, logger *slog.Logger, opts ...ServiceOptions) *Service {
	if logger == nil {
		logger = slog.Default()
	}
	domains := NewDomainRouter(DefaultDomain, nil, nil)
	connect := (*ConnectManager)(nil)
	var userLookup UserLookup
	if len(opts) > 0 {
		if opts[0].Domains != nil {
			domains = opts[0].Domains
		}
		connect = opts[0].Connect
		userLookup = opts[0].UserLookup
	}
	return &Service{calls: calls, nodes: nodes, logger: logger, domains: domains, connect: connect, userLookup: userLookup}
}

func (s *Service) defaultDomain() string {
	if s.domains == nil {
		return DefaultDomain
	}
	return s.domains.DefaultDomain()
}

func (s *Service) normalizeDomain(domain string) (string, error) {
	domain = NormalizeDomain(domain)
	if domain == "" {
		domain = s.defaultDomain()
	}
	if !domainPattern.MatchString(domain) {
		return "", fmt.Errorf("%w: invalid domain", ErrInvalidArgument)
	}
	if s.domains != nil {
		if _, ok := s.domains.Nodes(domain); !ok {
			return "", fmt.Errorf("%w: %s", ErrDomainNotConfigured, domain)
		}
	}
	return domain, nil
}

// IsReservedVar reports whether key belongs to the service-owned metadata
// namespace. cc_var_* is the user flow export namespace and remains allowed.
func IsReservedVar(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return strings.HasPrefix(lower, "cc_") && !strings.HasPrefix(lower, "cc_var_")
}

func (s *Service) Originate(ctx context.Context, req OriginateRequest) (OriginateResult, error) {
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" || len(endpoint) > 512 || !endpointPattern.MatchString(endpoint) {
		return OriginateResult{}, fmt.Errorf("%w: invalid endpoint", ErrInvalidArgument)
	}
	epDomain := endpointDomain(endpoint)
	domain := NormalizeDomain(req.Domain)
	if domain == "" {
		if epDomain != "" {
			domain = epDomain
		} else {
			domain = s.defaultDomain()
		}
	}
	if !domainPattern.MatchString(domain) {
		return OriginateResult{}, fmt.Errorf("%w: invalid domain", ErrInvalidArgument)
	}
	if req.Timeout < 0 || req.Timeout > 3600 {
		return OriginateResult{}, fmt.Errorf("%w: timeout must be between 0 and 3600", ErrInvalidArgument)
	}
	if req.UserID != 0 && s.userLookup != nil {
		userDomain, enabled, found, err := s.userLookup(ctx, req.UserID)
		if err != nil {
			return OriginateResult{}, fmt.Errorf("lookup user %d: %w", req.UserID, err)
		}
		if !found || !enabled || NormalizeDomain(userDomain) != domain {
			return OriginateResult{}, fmt.Errorf("%w: user_id is not an enabled user in the domain", ErrInvalidArgument)
		}
	}
	callerID := strings.TrimSpace(req.CallerIDNumber)
	if callerID != "" && (len(callerID) > 128 || !callerIDPattern.MatchString(callerID)) {
		return OriginateResult{}, fmt.Errorf("%w: invalid caller_id", ErrInvalidArgument)
	}
	if len(req.Vars) > 32 {
		return OriginateResult{}, fmt.Errorf("%w: too many vars", ErrInvalidArgument)
	}

	deviceNumber := strings.TrimSpace(req.DeviceNumber)
	if deviceNumber == "" {
		deviceNumber = deviceNumberFromEndpoint(endpoint)
	}
	if deviceNumber != "" && !deviceNumberPattern.MatchString(deviceNumber) {
		return OriginateResult{}, fmt.Errorf("%w: invalid device number", ErrInvalidArgument)
	}
	if epDomain != "" && epDomain != domain {
		return OriginateResult{}, fmt.Errorf("%w: endpoint domain %q does not match request domain %q",
			ErrInvalidArgument, epDomain, domain)
	}
	legRole := strings.TrimSpace(req.LegRole)
	if legRole != "" && !rolePattern.MatchString(legRole) {
		return OriginateResult{}, fmt.Errorf("%w: invalid leg_role", ErrInvalidArgument)
	}

	vars := make(map[string]string, len(req.Vars)+6)
	for key, value := range req.Vars {
		if !varKeyPattern.MatchString(key) || len(key) > 64 {
			return OriginateResult{}, fmt.Errorf("%w: invalid var name %q", ErrInvalidArgument, key)
		}
		if IsReservedVar(key) {
			return OriginateResult{}, fmt.Errorf("%w: reserved var name %q", ErrInvalidArgument, key)
		}
		if len(value) > 256 || strings.ContainsAny(value, ",{}\r\n") {
			return OriginateResult{}, fmt.Errorf("%w: invalid value for var %q", ErrInvalidArgument, key)
		}
		vars[key] = value
	}
	node, err := s.node(domain, req.Node)
	if err != nil {
		return OriginateResult{}, err
	}

	callID := uuid.NewString()
	reserved := false
	if deviceNumber != "" && s.calls != nil {
		if err := s.calls.TryReserveDevice(domain, deviceNumber, callID, node.Name()); err != nil {
			return OriginateResult{}, err
		}
		reserved = true
	}
	releaseReservation := func() {
		if reserved {
			s.calls.ReleaseDeviceReservation(domain, deviceNumber, callID)
		}
	}

	vars["cc_call_id"] = callID
	vars["cc_domain"] = domain
	vars["cc_primary_leg"] = "true"
	// Keep the FreeSWITCH channel UUID equal to the opencc call key so the CDR
	// janitor can verify liveness with "show channels".
	vars["origination_uuid"] = callID
	addExportVars(vars, "cc_call_id", "cc_domain")
	if deviceNumber != "" {
		vars["cc_device_number"] = deviceNumber
		if legRole == "" {
			if req.UserID != 0 {
				legRole = "agent"
			} else {
				legRole = "callee"
			}
		}
		vars["cc_leg_role"] = legRole
	}
	if req.UserID != 0 {
		vars["cc_user_id"] = strconv.FormatUint(req.UserID, 10)
	}
	if req.CallerIDNumber != "" {
		vars["origination_caller_id_number"] = req.CallerIDNumber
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
		"domain", domain, "node", node.Name(), "call_id", callID, "endpoint", endpoint, "job_id", jobID)
	return OriginateResult{Domain: domain, Node: node.Name(), CallID: callID, JobID: jobID}, nil
}

func (s *Service) Hangup(ctx context.Context, key CallKey, cause string) error {
	call, node, err := s.callAndNode(key)
	if err != nil {
		return err
	}
	return call.Command(ctx, func(ctx context.Context, info CallInfo) error {
		cause = strings.TrimSpace(cause)
		if cause == "" {
			cause = "NORMAL_CLEARING"
		}
		if !hangupCauseRegex.MatchString(cause) {
			return fmt.Errorf("%w: invalid hangup cause", ErrInvalidArgument)
		}
		if err := hangupAll(ctx, node, info, cause); err != nil {
			return err
		}
		s.logger.Info("hangup requested", "call_id", key.ID, "node", key.Node, "cause", cause)
		return nil
	})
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
	mode := strings.ToLower(strings.TrimSpace(req.TransferMode))
	switch mode {
	case "", "dialplan":
		mode = "dialplan"
	case "device":
	default:
		return fmt.Errorf("%w: mode must be device or dialplan", ErrInvalidArgument)
	}

	call, node, err := s.callAndNode(key)
	if err != nil {
		return err
	}
	return call.Command(ctx, func(ctx context.Context, info CallInfo) error {
		targetDomain := NormalizeDomain(req.TargetDomain)
		if targetDomain == "" {
			targetDomain = NormalizeDomain(info.Domain)
		}
		if targetDomain == "" {
			targetDomain = s.defaultDomain()
		}
		if !domainPattern.MatchString(targetDomain) {
			return fmt.Errorf("%w: invalid target domain", ErrInvalidArgument)
		}
		if err := s.checkTransferDomain(targetDomain, node.Name()); err != nil {
			return err
		}
		leg, err := activeLeg(info, legPreference)
		if err != nil {
			return err
		}
		if mode == "device" {
			if s.connect == nil {
				return ErrConnectUnavailable
			}
			if !deviceNumberPattern.MatchString(target) {
				return fmt.Errorf("%w: invalid target device number", ErrInvalidArgument)
			}
			callerID := strings.TrimSpace(info.Caller)
			if !callerIDPattern.MatchString(callerID) {
				callerID = ""
			}
			result, err := s.connect.Connect(ctx, ConnectRequest{
				CallKey:            key,
				SourceLegID:        leg.LegID,
				TargetDomain:       targetDomain,
				TargetDeviceNumber: target,
				CallerIDNumber:     callerID,
				LegRole:            "callee",
			})
			if err != nil {
				return err
			}
			s.logger.Info("transfer connect requested",
				"call_id", key.ID, "node", key.Node, "leg_id", leg.LegID, "target", target,
				"target_domain", targetDomain, "connect_id", result.ConnectID)
			return nil
		}

		currentDomain := NormalizeDomain(leg.Domain)
		if currentDomain == "" {
			currentDomain = NormalizeDomain(info.Domain)
		}
		if targetDomain != currentDomain {
			if _, err := node.API(ctx, "uuid_setvar "+leg.LegID+" cc_transfer_domain "+targetDomain); err != nil {
				return fmt.Errorf("set transfer domain: %w", err)
			}
		}
		args := []string{"uuid_transfer", leg.LegID}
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
			"call_id", key.ID, "node", key.Node, "leg_id", leg.LegID, "target", target,
			"target_domain", targetDomain, "context", contextName)
		return nil
	})
}

func (s *Service) Hold(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "hold", func(leg *LegInfo) string {
		return "uuid_hold " + leg.LegID
	})
}

func (s *Service) Unhold(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "unhold", func(leg *LegInfo) string {
		return "uuid_hold off " + leg.LegID
	})
}

func (s *Service) Mute(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "mute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.LegID + " start read mute"
	})
}

func (s *Service) Unmute(ctx context.Context, key CallKey) error {
	return s.simpleControl(ctx, key, "unmute", func(leg *LegInfo) string {
		return "uuid_audio " + leg.LegID + " stop"
	})
}

func (s *Service) simpleControl(ctx context.Context, key CallKey, action string, command func(*LegInfo) string) error {
	call, node, err := s.callAndNode(key)
	if err != nil {
		return err
	}
	return call.Command(ctx, func(ctx context.Context, info CallInfo) error {
		leg, err := activeLeg(info, "")
		if err != nil {
			return err
		}
		if _, err := node.API(ctx, command(leg)); err != nil {
			return fmt.Errorf("%s: %w", action, err)
		}
		switch action {
		case "hold":
			if err := call.SetHeldLocked(leg.LegID, true); err != nil {
				s.logger.Debug("set held event failed", "call_id", key.ID, "leg_id", leg.LegID, "error", err)
			}
		case "unhold":
			if err := call.SetHeldLocked(leg.LegID, false); err != nil {
				s.logger.Debug("set held event failed", "call_id", key.ID, "leg_id", leg.LegID, "error", err)
			}
		}
		s.logger.Info(action+" requested", "call_id", key.ID, "node", key.Node, "leg_id", leg.LegID)
		return nil
	})
}

func (s *Service) callAndNode(key CallKey) (*Call, *esl.Client, error) {
	if s.calls == nil || s.nodes == nil {
		return nil, nil, ErrNodeUnavailable
	}
	call, ok := s.calls.Get(key)
	if !ok {
		return nil, nil, ErrCallNotFound
	}
	info := call.Snapshot()
	if info.State == StateEnded.String() {
		return nil, nil, ErrCallNotFound
	}
	node, err := s.node(info.Domain, key.Node)
	if err != nil {
		return nil, nil, err
	}
	return call, node, nil
}

// checkTransferDomain rejects a transfer whose target domain is not served by
// the node that currently owns the call. Cross-node handoff is intentionally
// not implemented yet.
func (s *Service) checkTransferDomain(domain, node string) error {
	if s.domains == nil {
		return nil
	}
	if _, ok := s.domains.Nodes(domain); !ok {
		return fmt.Errorf("%w: %s", ErrDomainNotConfigured, domain)
	}
	if !s.domains.Allowed(domain, node) {
		return fmt.Errorf("%w: target domain %s is not served by node %s", ErrCrossNodeTransfer, domain, node)
	}
	return nil
}

func (s *Service) node(domain, name string) (*esl.Client, error) {
	if s.nodes == nil {
		return nil, ErrNodeUnavailable
	}
	if s.domains == nil {
		s.domains = NewDomainRouter(DefaultDomain, nil, nil)
	}
	name = strings.TrimSpace(name)
	if name != "" {
		if !s.domains.Allowed(domain, name) {
			if _, ok := s.domains.Nodes(domain); !ok {
				return nil, fmt.Errorf("%w: %s", ErrDomainNotConfigured, domain)
			}
			return nil, fmt.Errorf("%w: domain %s is not served by node %s", ErrNodeUnavailable, domain, name)
		}
		node, ok := s.nodes.Get(name)
		if !ok || !node.Connected() || (s.calls != nil && !s.calls.NodeReady(name)) {
			return nil, ErrNodeUnavailable
		}
		return node, nil
	}

	allowed, ok := s.domains.Nodes(domain)
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrDomainNotConfigured, domain)
	}
	allowedSet := make(map[string]struct{}, len(allowed))
	for _, node := range allowed {
		allowedSet[node] = struct{}{}
	}
	var selected *esl.Client
	for _, stats := range s.nodes.Stats() {
		if !stats.Connected {
			continue
		}
		if len(allowedSet) > 0 {
			if _, ok := allowedSet[stats.Name]; !ok {
				continue
			}
		}
		if s.calls != nil && !s.calls.NodeReady(stats.Name) {
			continue
		}
		node, ok := s.nodes.Get(stats.Name)
		if !ok {
			continue
		}
		if selected != nil {
			return nil, ErrNodeAmbiguous
		}
		selected = node
	}
	if selected == nil {
		return nil, ErrNodeUnavailable
	}
	return selected, nil
}

func activeLeg(info CallInfo, preference string) (*LegInfo, error) {
	var primary, alternate *LegInfo
	for i := range info.Legs {
		leg := &info.Legs[i]
		if leg.State == string(LegEnded) {
			continue
		}
		if !legIDPattern.MatchString(leg.LegID) {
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
