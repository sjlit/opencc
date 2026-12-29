package httpapi

import (
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	teldomain "github.com/sjlit/opencc/internal/telephony/domain"
	telregistry "github.com/sjlit/opencc/internal/telephony/registry"
	teltypes "github.com/sjlit/opencc/internal/telephony/types"

	"github.com/sjlit/opencc/internal/metrics"
)

const maxEdgeRegistrationTTL = 24 * time.Hour

// edgeRegistrationBody is the payload sent by the SIP edge (for example
// Kamailio) after a successful REGISTER or unregister. Everything except the
// event, domain and deviceNumber is informational.
type edgeRegistrationBody struct {
	Event            string     `json:"event"`
	Domain           string     `json:"domain"`
	DeviceNumber     string     `json:"device_number"`
	Contact          string     `json:"contact"`
	ReceivedFrom     string     `json:"received_from"`
	UserAgent        string     `json:"user_agent"`
	Profile          string     `json:"profile"`
	Registrar        string     `json:"registrar"`
	ContactID        string     `json:"sip_contact_id"`
	ExpiresInSeconds int        `json:"expires_in_seconds"`
	RegisteredAt     *time.Time `json:"registered_at"`
	SIPCallID        string     `json:"sip_call_id"`
	CSeq             int        `json:"sip_cseq"`
}

func (s *Server) handleEdgeRegistration(w http.ResponseWriter, r *http.Request) {
	if s.registrations == nil {
		writeError(w, http.StatusServiceUnavailable, "REGISTRY_UNAVAILABLE",
			"registration registry is not configured", requestID(r.Context()))
		return
	}
	var body edgeRegistrationBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}

	event := strings.ToLower(strings.TrimSpace(body.Event))
	switch event {
	case "register", "unregister", "expire":
	case "":
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "event is required", requestID(r.Context()))
		return
	default:
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "event must be register, unregister or expire", requestID(r.Context()))
		return
	}

	domain := teldomain.NormalizeDomain(body.Domain)
	if !teltypes.DomainPattern.MatchString(domain) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid domain", requestID(r.Context()))
		return
	}
	if s.domainExists != nil {
		exists, err := s.domainExists(r.Context(), domain)
		if err != nil {
			s.logger.Error("edge registration domain check failed", "domain", domain, "error", err, "request_id", requestID(r.Context()))
			writeError(w, http.StatusInternalServerError, "REGISTRY_ERROR", "domain check failed", requestID(r.Context()))
			return
		}
		if !exists {
			writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", "domain not found", requestID(r.Context()))
			return
		}
	}
	deviceNumber := strings.TrimSpace(body.DeviceNumber)
	if !teltypes.DeviceNumberPattern.MatchString(deviceNumber) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid device_number", requestID(r.Context()))
		return
	}
	if len(body.Contact) > 512 || strings.ContainsAny(body.Contact, "\r\n") {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid contact", requestID(r.Context()))
		return
	}
	if len(body.UserAgent) > 255 || strings.ContainsAny(body.UserAgent, "\r\n") {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid user_agent", requestID(r.Context()))
		return
	}
	if len(body.Profile) > 64 || strings.ContainsAny(body.Profile, "\r\n") {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid profile", requestID(r.Context()))
		return
	}

	now := time.Now()
	identity := telregistry.RegistrationEventIdentity{
		ContactID: strings.TrimSpace(body.ContactID),
		SIPCallID: strings.TrimSpace(body.SIPCallID),
		CSeq:      body.CSeq,
	}
	remove := event == "unregister" || event == "expire" || body.ExpiresInSeconds <= 0
	if remove {
		applied, err := s.registrations.ClearRegistrationFromSource(
			r.Context(), domain, deviceNumber, telregistry.RegistrationSourceEdge,
			strings.TrimSpace(body.Registrar), identity,
		)
		if err != nil {
			writeEdgeRegistrationStoreError(w, r, err)
			return
		}
		metrics.Counter("edge_registration_events_total", map[string]string{
			"event":  event,
			"result": "accepted",
		}).Add(1)
		s.logger.Debug("edge registration removed",
			"domain", domain, "deviceNumber", deviceNumber, "registrar", body.Registrar, "applied", applied)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	if body.ExpiresInSeconds > int(maxEdgeRegistrationTTL/time.Second) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "expires is too large", requestID(r.Context()))
		return
	}
	registrar := strings.TrimSpace(body.Registrar)
	if registrar == "" {
		registrar = "edge"
	}
	if len(registrar) > 64 || strings.ContainsAny(registrar, "\r\n") {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid registrar", requestID(r.Context()))
		return
	}

	networkIP, networkPort := parseEdgeReceived(body.ReceivedFrom)
	registeredAt := now
	if body.RegisteredAt != nil && !body.RegisteredAt.IsZero() {
		registeredAt = *body.RegisteredAt
	}
	expiresAt := now.Add(time.Duration(body.ExpiresInSeconds) * time.Second)
	applied, err := s.registrations.ApplyRegistration(r.Context(), domain, deviceNumber, telregistry.Registration{
		Source:       telregistry.RegistrationSourceEdge,
		Scope:        registrar,
		Contact:      strings.TrimSpace(body.Contact),
		UserAgent:    strings.TrimSpace(body.UserAgent),
		Profile:      strings.TrimSpace(body.Profile),
		Registrar:    registrar,
		NetworkIP:    networkIP,
		NetworkPort:  networkPort,
		RegisteredAt: &registeredAt,
		ExpiresAt:    &expiresAt,
		ContactID:    identity.ContactID,
		SIPCallID:    identity.SIPCallID,
		CSeq:         identity.CSeq,
	})
	if err != nil {
		writeEdgeRegistrationStoreError(w, r, err)
		return
	}
	metrics.Counter("edge_registration_events_total", map[string]string{
		"event":  event,
		"result": "accepted",
	}).Add(1)
	s.logger.Debug("edge registration accepted",
		"domain", domain,
		"deviceNumber", deviceNumber,
		"registrar", registrar,
		"expires_at", expiresAt,
		"applied", applied,
	)
	w.WriteHeader(http.StatusNoContent)
}

func writeEdgeRegistrationStoreError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, telregistry.ErrRegistrationSourceNotAllowed) {
		writeError(w, http.StatusConflict, "REGISTRATION_SOURCE_MISMATCH",
			"registration push is not enabled for this instance", requestID(r.Context()))
		return
	}
	writeError(w, http.StatusServiceUnavailable, "REGISTRATION_STORE_UNAVAILABLE",
		"registration state store is unavailable", requestID(r.Context()))
}

// edgeAuth protects the internal registration push endpoint. It uses the
// direct TCP peer instead of X-Forwarded-For because the edge is the only
// trusted writer of registration state.
func (s *Server) edgeAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.edgeToken == "" && len(s.edgeAllowedCIDRs) == 0 {
			writeError(w, http.StatusForbidden, "EDGE_PUSH_DISABLED",
				"edge registration push is not configured", requestID(r.Context()))
			return
		}
		if s.edgeToken != "" {
			token := strings.TrimSpace(r.Header.Get("X-OpenCC-Edge-Token"))
			if token == "" {
				auth := strings.TrimSpace(r.Header.Get("Authorization"))
				if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
					token = strings.TrimSpace(auth[len("bearer "):])
				}
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(s.edgeToken)) != 1 {
				writeError(w, http.StatusUnauthorized, "UNAUTHORIZED",
					"invalid edge token", requestID(r.Context()))
				return
			}
		}
		if len(s.edgeAllowedCIDRs) > 0 {
			peer := remoteHost(r.RemoteAddr)
			if peer == "" || !ipInNetworks(peer, s.edgeAllowedCIDRs) {
				writeError(w, http.StatusForbidden, "FORBIDDEN",
					"source address is not allowed", requestID(r.Context()))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func parseEdgeReceived(raw string) (string, int) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", 0
	}
	host, portText, err := net.SplitHostPort(raw)
	if err != nil {
		return "", 0
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0
	}
	return strings.TrimSpace(host), port
}
