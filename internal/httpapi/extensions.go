package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	telapi "github.com/sjlit/opencc/internal/telephony/api"
	teldomain "github.com/sjlit/opencc/internal/telephony/domain"
	telregistry "github.com/sjlit/opencc/internal/telephony/registry"
	teltypes "github.com/sjlit/opencc/internal/telephony/types"

	"github.com/sjlit/opencc/internal/identity"
	"github.com/sjlit/opencc/internal/routing"
)

type deviceActionResponse struct {
	Result       string `json:"result"`
	DeviceNumber string `json:"device_number"`
	UserID       uint64 `json:"user_id,omitempty"`
	Domain       string `json:"domain,omitempty"`
	CallID       string `json:"call_id,omitempty"`
	Node         string `json:"node,omitempty"`
	ConnectID    string `json:"connect_id,omitempty"`
}

type userAgentBody struct {
	DeviceNumber string `json:"device_number"`
}

type userAgentAction struct {
	UserID uint64 `json:"user_id"`
}

type agentResponse struct {
	UserID              uint64                         `json:"user_id"`
	Username            string                         `json:"username"`
	DisplayName         string                         `json:"display_name,omitempty"`
	Domain              string                         `json:"domain"`
	ACDState            telregistry.AcdState           `json:"acd_state"`
	CurrentDeviceNumber string                         `json:"current_device_number,omitempty"`
	Registered          bool                           `json:"registered"`
	Registrar           string                         `json:"registrar,omitempty"`
	PauseReason         string                         `json:"pause_reason,omitempty"`
	StateSince          time.Time                      `json:"state_since"`
	WrapUpUntil         *time.Time                     `json:"wrap_up_until,omitempty"`
	NextEligibleAt      *time.Time                     `json:"next_eligible_at,omitempty"`
	LastAssignedAt      *time.Time                     `json:"last_assigned_at,omitempty"`
	LastCallEndedAt     *time.Time                     `json:"last_call_ended_at,omitempty"`
	Assignment          *telregistry.AcdAssignmentInfo `json:"assignment,omitempty"`
	Stats               telregistry.AcdStats           `json:"stats"`
	Queues              []string                       `json:"queues,omitempty"`
	WrapUpCallID        string                         `json:"wrap_up_call_id,omitempty"`
	WrapUpQueueName     string                         `json:"wrap_up_queue_name,omitempty"`
	LastCallID          string                         `json:"last_call_id,omitempty"`
	LastCallNode        string                         `json:"last_call_node,omitempty"`
	LastQueueName       string                         `json:"last_queue_name,omitempty"`
}

func (s *Server) handleAgents(w http.ResponseWriter, r *http.Request) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	agents, err := s.deviceControl.Agents(r.Context(), domain)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	userNames := map[uint64]identity.User{}
	if s.users != nil {
		if users, err := s.users.ListUsers(r.Context(), domain); err == nil {
			for _, user := range users {
				userNames[user.ID] = user
			}
		}
	}
	queueNames := map[uint64][]string{}
	if s.queues != nil {
		if queues, err := s.queues.ListQueues(r.Context(), domain); err == nil {
			for _, queue := range queues {
				for _, member := range queue.Members {
					queueNames[member.UserID] = append(queueNames[member.UserID], queue.Name)
				}
			}
		}
	}
	result := make([]agentResponse, 0, len(agents))
	for _, agent := range agents {
		user := userNames[agent.UserID]
		result = append(result, agentResponse{
			UserID:              agent.UserID,
			Username:            user.Username,
			DisplayName:         user.DisplayName,
			Domain:              agent.Domain,
			ACDState:            agent.ACDState,
			CurrentDeviceNumber: agent.CurrentDeviceNumber,
			Registered:          agent.Registered,
			Registrar:           agent.Registrar,
			PauseReason:         agent.PauseReason,
			StateSince:          agent.StateSince,
			WrapUpUntil:         agent.WrapUpUntil,
			NextEligibleAt:      agent.NextEligibleAt,
			LastAssignedAt:      agent.LastAssignedAt,
			LastCallEndedAt:     agent.LastCallEndedAt,
			Assignment:          agent.Assignment,
			Stats:               agent.Stats,
			Queues:              queueNames[agent.UserID],
			WrapUpCallID:        agent.WrapUpCallID,
			WrapUpQueueName:     agent.WrapUpQueueName,
			LastCallID:          agent.LastCallID,
			LastCallNode:        agent.LastCallNode,
			LastQueueName:       agent.LastQueueName,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": result})
}

func (s *Server) handleUserAgentLogin(w http.ResponseWriter, r *http.Request) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	userID, ok := s.userIDFromPath(w, r)
	if !ok {
		return
	}
	user, ok := s.loadDomainUser(w, r, domain)
	if !ok {
		return
	}
	if !user.ACDEnabled || !user.Enabled {
		writeError(w, http.StatusConflict, "AGENT_DISABLED", "user is not enabled for ACD", requestID(r.Context()))
		return
	}
	var body userAgentBody
	if r.ContentLength > 0 {
		if err := decodeJSONBody(w, r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
			return
		}
	}
	deviceNumber := strings.TrimSpace(body.DeviceNumber)
	if deviceNumber == "" {
		deviceNumber = strings.TrimSpace(user.PrimaryDeviceNumber)
	}
	if deviceNumber == "" {
		writeError(w, http.StatusBadRequest, "DEVICE_REQUIRED", "device_number is required", requestID(r.Context()))
		return
	}
	if !s.validateDeviceNumber(w, r, domain, deviceNumber) {
		return
	}
	info, err := s.deviceControl.AgentLogin(r.Context(), domain, userID, deviceNumber)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "agent_logged_in", "agent": info})
}

func (s *Server) handleDeviceAgentLogin(w http.ResponseWriter, r *http.Request) {
	if s.deviceControl == nil || s.users == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	deviceNumber, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	var body userAgentAction
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.UserID == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "user_id is required", requestID(r.Context()))
		return
	}
	user, err := s.users.GetUserByID(r.Context(), body.UserID)
	if err != nil {
		if errors.Is(err, identity.ErrUserNotFound) {
			writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
			return
		}
		s.writeUserError(w, r, err)
		return
	}
	if user.Domain != domain || !user.Enabled || !user.ACDEnabled {
		writeError(w, http.StatusConflict, "AGENT_DISABLED", "user is not enabled for ACD", requestID(r.Context()))
		return
	}
	if !s.validateDeviceNumber(w, r, domain, deviceNumber) {
		return
	}
	info, err := s.deviceControl.AgentLogin(r.Context(), domain, body.UserID, deviceNumber)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "agent_logged_in", "agent": info})
}

func (s *Server) handleDeviceAgentLogout(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAgentAction(w, r, "agent_logged_out", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentLogout(ctx, domain, userID)
	})
}

func (s *Server) handleDeviceAgentPause(w http.ResponseWriter, r *http.Request) {
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	s.handleDeviceAgentAction(w, r, "agent_paused", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentPause(ctx, domain, userID, reason)
	})
}

func (s *Server) handleDeviceAgentResume(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAgentAction(w, r, "agent_resumed", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentResume(ctx, domain, userID)
	})
}

func (s *Server) handleDeviceAgentAction(w http.ResponseWriter, r *http.Request, result string, action func(context.Context, string, uint64) (telregistry.AgentView, error)) {
	if s.deviceControl == nil || s.agents == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	number, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	user, ok := s.agents.UserByDevice(domain, number)
	if !ok {
		writeError(w, http.StatusConflict, "AGENT_NOT_LOGGED_IN", "device has no logged-in user", requestID(r.Context()))
		return
	}
	info, err := action(r.Context(), domain, user.UserID)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "agent": info})
}

func (s *Server) handleUserAgentLogout(w http.ResponseWriter, r *http.Request) {
	s.handleUserAgentAction(w, r, "agent_logged_out", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentLogout(ctx, domain, userID)
	})
}

func (s *Server) handleUserAgentPause(w http.ResponseWriter, r *http.Request) {
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	s.handleUserAgentAction(w, r, "agent_paused", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentPause(ctx, domain, userID, reason)
	})
}

func (s *Server) handleUserAgentResume(w http.ResponseWriter, r *http.Request) {
	s.handleUserAgentAction(w, r, "agent_resumed", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentResume(ctx, domain, userID)
	})
}

func (s *Server) handleUserAgentAction(w http.ResponseWriter, r *http.Request, result string, action func(context.Context, string, uint64) (telregistry.AgentView, error)) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	userID, ok := s.userIDFromPath(w, r)
	if !ok {
		return
	}
	info, err := action(r.Context(), domain, userID)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "agent": info})
}

func (s *Server) handleDeviceAnswer(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.AnswerDevice(ctx, domain, number)
	}, "answer_requested")
}

func (s *Server) handleDeviceHangup(w http.ResponseWriter, r *http.Request) {
	cause := strings.TrimSpace(r.URL.Query().Get("cause"))
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.HangupDevice(ctx, domain, number, cause)
	}, "hangup_requested")
}

func (s *Server) handleDeviceTransfer(w http.ResponseWriter, r *http.Request) {
	var req transferRequestBody
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	number, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(req.SourceLegID) != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "source_leg_id is not allowed for device transfer", requestID(r.Context()))
		return
	}
	targetDomain, ok := s.targetDomain(w, r, req.TargetDomain)
	if !ok {
		return
	}
	result, err := s.deviceControl.TransferDevice(r.Context(), domain, number, telapi.TransferRequest{
		Target:       req.Target,
		TargetDomain: targetDomain,
		Context:      req.Context,
		TransferMode: req.TransferMode,
	})
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceActionResponse{
		Result:       "transfer_requested",
		DeviceNumber: result.DeviceNumber,
		UserID:       result.UserID,
		Domain:       result.Domain,
		CallID:       result.CallID,
		Node:         result.Node,
		ConnectID:    result.ConnectID,
	})
}

func (s *Server) handleDeviceHold(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.HoldDevice(ctx, domain, number)
	}, "hold_requested")
}

func (s *Server) handleDeviceUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.UnholdDevice(ctx, domain, number)
	}, "unhold_requested")
}

func (s *Server) handleDeviceMute(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.MuteDevice(ctx, domain, number)
	}, "mute_requested")
}

func (s *Server) handleDeviceUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.UnmuteDevice(ctx, domain, number)
	}, "unmute_requested")
}

func (s *Server) handleDeviceDTMF(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeDTMFRequest(w, r)
	if !ok {
		return
	}
	s.handleDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.SendDTMFDevice(ctx, domain, number, req)
	}, "dtmf_sent")
}

func (s *Server) handleDeviceAction(w http.ResponseWriter, r *http.Request, action func(context.Context, string, string) (telapi.DeviceResult, error), result string) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	number, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	info, err := action(r.Context(), domain, number)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceActionResponse{
		Result:       result,
		DeviceNumber: info.DeviceNumber,
		UserID:       info.UserID,
		Domain:       info.Domain,
		CallID:       info.CallID,
		Node:         info.Node,
		ConnectID:    info.ConnectID,
	})
}

func (s *Server) handleOwnDevice(w http.ResponseWriter, r *http.Request) {
	domain, number, ok := s.ownDevice(w, r)
	if !ok {
		return
	}
	info, err := s.deviceControl.Device(r.Context(), domain, number)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Server) handleOwnDeviceAnswer(w http.ResponseWriter, r *http.Request) {
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.AnswerDevice(ctx, domain, number)
	}, "answer_requested")
}

func (s *Server) handleOwnDeviceHangup(w http.ResponseWriter, r *http.Request) {
	cause := strings.TrimSpace(r.URL.Query().Get("cause"))
	// scope=leg drops only the agent's own leg, e.g. to reject an ACD offer
	// and let the caller return to the queue; the default ends the whole call.
	switch strings.TrimSpace(r.URL.Query().Get("scope")) {
	case "", "call":
		s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
			return s.deviceControl.HangupDevice(ctx, domain, number, cause)
		}, "hangup_requested")
	case "leg":
		s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
			return s.deviceControl.HangupDeviceLeg(ctx, domain, number, cause)
		}, "hangup_requested")
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "scope must be call or leg", requestID(r.Context()))
	}
}

func (s *Server) handleOwnDeviceTransfer(w http.ResponseWriter, r *http.Request) {
	var req transferRequestBody
	if err := decodeJSONBody(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	domain, number, ok := s.ownDevice(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(req.SourceLegID) != "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "source_leg_id is not allowed for device transfer", requestID(r.Context()))
		return
	}
	targetDomain, ok := s.targetDomain(w, r, req.TargetDomain)
	if !ok {
		return
	}
	result, err := s.deviceControl.TransferDevice(r.Context(), domain, number, telapi.TransferRequest{
		Target:       req.Target,
		TargetDomain: targetDomain,
		Context:      req.Context,
		TransferMode: req.TransferMode,
	})
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceActionResponse{
		Result:       "transfer_requested",
		DeviceNumber: result.DeviceNumber,
		UserID:       result.UserID,
		Domain:       result.Domain,
		CallID:       result.CallID,
		Node:         result.Node,
		ConnectID:    result.ConnectID,
	})
}

func (s *Server) handleOwnDeviceRelease(w http.ResponseWriter, r *http.Request) {
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.ReleaseDevice(ctx, domain, number)
	}, "release_requested")
}

func (s *Server) handleOwnDeviceHold(w http.ResponseWriter, r *http.Request) {
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.HoldDevice(ctx, domain, number)
	}, "hold_requested")
}

func (s *Server) handleOwnDeviceUnhold(w http.ResponseWriter, r *http.Request) {
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.UnholdDevice(ctx, domain, number)
	}, "unhold_requested")
}

func (s *Server) handleOwnDeviceMute(w http.ResponseWriter, r *http.Request) {
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.MuteDevice(ctx, domain, number)
	}, "mute_requested")
}

// handleOwnDeviceDTMF sends DTMF from the agent's own leg, i.e. towards the
// other party of the call.
func (s *Server) handleOwnDeviceDTMF(w http.ResponseWriter, r *http.Request) {
	req, ok := s.decodeDTMFRequest(w, r)
	if !ok {
		return
	}
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.SendDTMFDevice(ctx, domain, number, req)
	}, "dtmf_sent")
}

func (s *Server) decodeDTMFRequest(w http.ResponseWriter, r *http.Request) (telapi.DTMFRequest, bool) {
	var body dtmfRequestBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return telapi.DTMFRequest{}, false
	}
	return body.request(), true
}

func (s *Server) handleOwnDeviceUnmute(w http.ResponseWriter, r *http.Request) {
	s.handleOwnDeviceAction(w, r, func(ctx context.Context, domain, number string) (telapi.DeviceResult, error) {
		return s.deviceControl.UnmuteDevice(ctx, domain, number)
	}, "unmute_requested")
}

func (s *Server) handleOwnDeviceAction(w http.ResponseWriter, r *http.Request, action func(context.Context, string, string) (telapi.DeviceResult, error), result string) {
	domain, number, ok := s.ownDevice(w, r)
	if !ok {
		return
	}
	info, err := action(r.Context(), domain, number)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceActionResponse{
		Result:       result,
		DeviceNumber: info.DeviceNumber,
		UserID:       info.UserID,
		Domain:       info.Domain,
		CallID:       info.CallID,
		Node:         info.Node,
		ConnectID:    info.ConnectID,
	})
}

func (s *Server) handleOwnAgentLogin(w http.ResponseWriter, r *http.Request) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain := teldomain.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	var body userAgentBody
	if r.ContentLength > 0 {
		if err := decodeJSONBody(w, r, &body); err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
			return
		}
	}
	if s.users != nil {
		user, err := s.users.GetUserByID(r.Context(), principal.UserID)
		if err != nil {
			if errors.Is(err, identity.ErrUserNotFound) {
				writeError(w, http.StatusNotFound, "USER_NOT_FOUND", "user not found", requestID(r.Context()))
				return
			}
			s.writeUserError(w, r, err)
			return
		}
		if !user.Enabled || !user.ACDEnabled {
			writeError(w, http.StatusConflict, "AGENT_DISABLED", "user is not enabled for ACD", requestID(r.Context()))
			return
		}
	}
	deviceNumber := strings.TrimSpace(body.DeviceNumber)
	if deviceNumber == "" {
		if s.agents != nil {
			if current, found := s.agents.DeviceByUser(domain, principal.UserID); found {
				deviceNumber = current
			}
		}
	}
	if deviceNumber == "" {
		deviceNumber = strings.TrimSpace(principal.PrimaryDeviceNumber)
	}
	if deviceNumber == "" {
		writeError(w, http.StatusBadRequest, "DEVICE_REQUIRED", "device_number is required", requestID(r.Context()))
		return
	}
	if !s.validateDeviceNumber(w, r, domain, deviceNumber) {
		return
	}
	info, err := s.deviceControl.AgentLogin(r.Context(), domain, principal.UserID, deviceNumber)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": "agent_logged_in", "agent": info})
}

func (s *Server) handleOwnAgentLogout(w http.ResponseWriter, r *http.Request) {
	s.handleOwnAgentAction(w, r, "agent_logged_out", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentLogout(ctx, domain, userID)
	})
}

func (s *Server) handleOwnAgentPause(w http.ResponseWriter, r *http.Request) {
	reason := strings.TrimSpace(r.URL.Query().Get("reason"))
	s.handleOwnAgentAction(w, r, "agent_paused", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentPause(ctx, domain, userID, reason)
	})
}

func (s *Server) handleOwnAgentResume(w http.ResponseWriter, r *http.Request) {
	s.handleOwnAgentAction(w, r, "agent_resumed", func(ctx context.Context, domain string, userID uint64) (telregistry.AgentView, error) {
		return s.deviceControl.AgentResume(ctx, domain, userID)
	})
}

func (s *Server) handleOwnAgentAction(w http.ResponseWriter, r *http.Request, result string, action func(context.Context, string, uint64) (telregistry.AgentView, error)) {
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return
	}
	domain := teldomain.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return
	}
	info, err := action(r.Context(), domain, principal.UserID)
	if err != nil {
		s.writeDeviceControlError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result, "agent": info})
}

func (s *Server) ownDevice(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	if s.deviceControl == nil {
		writeError(w, http.StatusServiceUnavailable, "DEVICE_CONTROL_UNAVAILABLE", "device control is not configured", requestID(r.Context()))
		return "", "", false
	}
	principal, ok := s.requestPrincipal(w, r)
	if !ok {
		return "", "", false
	}
	domain := teldomain.NormalizeDomain(principal.Domain)
	if domain == "" {
		writeError(w, http.StatusForbidden, "FORBIDDEN", "login account has no domain", requestID(r.Context()))
		return "", "", false
	}
	number := ""
	if s.agents != nil {
		if current, found := s.agents.DeviceByUser(domain, principal.UserID); found {
			number = current
		}
	}
	if number == "" {
		number = strings.TrimSpace(principal.PrimaryDeviceNumber)
	}
	if number == "" {
		writeError(w, http.StatusBadRequest, "DEVICE_REQUIRED", "login account has no current or primary device", requestID(r.Context()))
		return "", "", false
	}
	return domain, number, true
}

func (s *Server) deviceNumberPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	number := strings.TrimSpace(r.PathValue("number"))
	if number == "" {
		number = strings.TrimSpace(r.PathValue("ext"))
	}
	if number == "" || !deviceNumberPattern.MatchString(number) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid device number", requestID(r.Context()))
		return "", false
	}
	return number, true
}

func (s *Server) userIDFromPath(w http.ResponseWriter, r *http.Request) (uint64, bool) {
	id, err := strconv.ParseUint(strings.TrimSpace(r.PathValue("id")), 10, 64)
	if err != nil || id == 0 {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid user id", requestID(r.Context()))
		return 0, false
	}
	return id, true
}

func (s *Server) validateDeviceNumber(w http.ResponseWriter, r *http.Request, domain, number string) bool {
	if s.devices == nil {
		return true
	}
	device, err := s.devices.GetDevice(r.Context(), domain, number)
	if err != nil {
		if errors.Is(err, routing.ErrDeviceNotFound) {
			writeError(w, http.StatusNotFound, "DEVICE_NOT_FOUND", "device not found", requestID(r.Context()))
			return false
		}
		s.writeDeviceControlError(w, r, err)
		return false
	}
	if !device.Enabled {
		writeError(w, http.StatusConflict, "DEVICE_DISABLED", "device is disabled", requestID(r.Context()))
		return false
	}
	return true
}

func (s *Server) writeDeviceControlError(w http.ResponseWriter, r *http.Request, err error) {
	if writeCommonControlError(w, r, err) {
		return
	}
	switch {
	case errors.Is(err, teltypes.ErrNoActiveCall):
		writeError(w, http.StatusConflict, "DEVICE_IDLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrDeviceInUse):
		writeError(w, http.StatusConflict, "DEVICE_IN_USE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrUserBusy):
		writeError(w, http.StatusConflict, "USER_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentNotFound):
		writeError(w, http.StatusNotFound, "AGENT_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentNotLoggedIn):
		writeError(w, http.StatusConflict, "AGENT_NOT_LOGGED_IN", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentPaused):
		writeError(w, http.StatusConflict, "AGENT_PAUSED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentBusy):
		writeError(w, http.StatusConflict, "AGENT_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentCooldown), errors.Is(err, telregistry.ErrAgentWrapUp):
		writeError(w, http.StatusConflict, "AGENT_NOT_AVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentNotRegistered):
		writeError(w, http.StatusConflict, "AGENT_NOT_REGISTERED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentDeviceMissing):
		writeError(w, http.StatusConflict, "DEVICE_REQUIRED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telregistry.ErrAgentNodeMismatch):
		writeError(w, http.StatusConflict, "AGENT_NODE_MISMATCH", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrConsultUnavailable):
		writeError(w, http.StatusServiceUnavailable, "CONSULT_UNAVAILABLE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrConsultAlreadyActive):
		writeError(w, http.StatusConflict, "CONSULT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrConsultNotActive):
		writeError(w, http.StatusConflict, "CONSULT_NOT_ACTIVE", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrConsultNotAnswered):
		writeError(w, http.StatusConflict, "CONSULT_NOT_ANSWERED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrConsultBusy):
		writeError(w, http.StatusConflict, "CONSULT_BUSY", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrConsultFailed):
		writeError(w, http.StatusBadGateway, "CONSULT_FAILED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrReleaseUnsupported):
		writeError(w, http.StatusConflict, "RELEASE_UNSUPPORTED", err.Error(), requestID(r.Context()))
	case errors.Is(err, telapi.ErrReleaseLimit):
		writeError(w, http.StatusConflict, "RELEASE_LIMIT", err.Error(), requestID(r.Context()))
	default:
		s.logger.Error("device control failed", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "INTERNAL", "internal server error", requestID(r.Context()))
	}
}
