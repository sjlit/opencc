package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/configstate"
	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/routing"
)

var trunkResourceNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type trunkBody struct {
	Name             string  `json:"name"`
	TrunkMode        string  `json:"trunk_mode"`
	Profile          string  `json:"profile"`
	GatewayName      string  `json:"gateway_name"`
	Proxy            string  `json:"proxy"`
	Transport        string  `json:"transport"`
	Username         string  `json:"username"`
	Password         string  `json:"password"`
	FromDomain       string  `json:"from_domain"`
	FromUser         string  `json:"from_user"`
	RegisterUser     string  `json:"register_user"`
	RegisterPassword string  `json:"register_password"`
	CallerIDName     string  `json:"caller_id_name"`
	CallerIDNumber   string  `json:"caller_id_number"`
	ExpireSeconds    int     `json:"expire_seconds"`
	RetrySeconds     int     `json:"retry_seconds"`
	CodecPrefs       string  `json:"codec_prefs"`
	Enabled          *bool   `json:"enabled"`
	Revision         *uint64 `json:"revision"`
}

type trunkResponse struct {
	Domain              string    `json:"domain"`
	Name                string    `json:"name"`
	TrunkMode           string    `json:"trunk_mode"`
	Profile             string    `json:"profile"`
	GatewayName         string    `json:"gateway_name,omitempty"`
	Proxy               string    `json:"proxy,omitempty"`
	Transport           string    `json:"transport"`
	Username            string    `json:"username,omitempty"`
	PasswordSet         bool      `json:"password_set"`
	FromDomain          string    `json:"from_domain,omitempty"`
	FromUser            string    `json:"from_user,omitempty"`
	RegisterUser        string    `json:"register_user,omitempty"`
	RegisterPasswordSet bool      `json:"register_password_set"`
	CallerIDName        string    `json:"caller_id_name,omitempty"`
	CallerIDNumber      string    `json:"caller_id_number,omitempty"`
	ExpireSeconds       int       `json:"expire_seconds"`
	RetrySeconds        int       `json:"retry_seconds"`
	CodecPrefs          string    `json:"codec_prefs,omitempty"`
	Enabled             bool      `json:"enabled"`
	Revision            uint64    `json:"revision"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func (s *Server) handleTrunks(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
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
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	trunks, total, err := s.trunks.ListTrunksPage(r.Context(), routing.TrunkListFilter{
		Domain: domain, Query: queryString(r, "q"), TrunkMode: queryString(r, "trunk_mode"),
		Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	result := make([]trunkResponse, 0, len(trunks))
	for _, trunk := range trunks {
		result = append(result, trunkResponseFrom(trunk))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleTrunkOptions(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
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
	enabled, err := queryBool(r, "enabled")
	if err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	trunks, total, err := s.trunks.ListTrunksPage(r.Context(), routing.TrunkListFilter{
		Domain: domain, Query: queryString(r, "q"), Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	items := make([]optionItem, 0, len(trunks))
	for _, trunk := range trunks {
		items = append(items, optionItem{Value: trunk.Name, Label: trunk.Name, Enabled: trunk.Enabled})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleTrunk(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := trunkName(w, r)
	if !ok {
		return
	}
	trunk, err := s.trunks.GetTrunk(r.Context(), domain, name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, trunkResponseFrom(*trunk))
}

func (s *Server) handleTrunkCreate(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	var body trunkBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	trunk, err := trunkFromBody(domain, body, nil)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	if err := s.trunks.CreateTrunk(r.Context(), trunk); err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	created, err := s.trunks.GetTrunk(r.Context(), trunk.Domain, trunk.Name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, trunkResponseFrom(*created))
}

func (s *Server) handleTrunkUpdate(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := trunkName(w, r)
	if !ok {
		return
	}
	existing, err := s.trunks.GetTrunk(r.Context(), domain, name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	var body trunkBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Name != "" && strings.TrimSpace(body.Name) != name {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "name does not match path", requestID(r.Context()))
		return
	}
	if body.Revision == nil {
		writeError(w, http.StatusBadRequest, "REVISION_REQUIRED", "version is required", requestID(r.Context()))
		return
	}
	trunk, err := trunkFromBody(domain, body, existing)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	trunk.Name = name
	if err := s.trunks.UpdateTrunk(r.Context(), trunk); err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	updated, err := s.trunks.GetTrunk(r.Context(), domain, name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, trunkResponseFrom(*updated))
}

func (s *Server) handleTrunkDelete(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := trunkName(w, r)
	if !ok {
		return
	}
	if err := s.trunks.DeleteTrunk(r.Context(), domain, name); err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "trunk_deleted",
		"domain": domain,
		"name":   name,
	})
}

func trunkName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := strings.TrimSpace(r.PathValue("name"))
	if !trunkResourceNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid trunk name", requestID(r.Context()))
		return "", false
	}
	return name, true
}

func trunkFromBody(domain string, body trunkBody, existing *routing.Trunk) (routing.Trunk, error) {
	trunk := routing.Trunk{
		Domain:           domain,
		Name:             strings.TrimSpace(body.Name),
		TrunkMode:        routing.TrunkMode(strings.TrimSpace(body.TrunkMode)),
		Profile:          body.Profile,
		GatewayName:      body.GatewayName,
		Proxy:            body.Proxy,
		Transport:        body.Transport,
		Username:         body.Username,
		Password:         body.Password,
		FromDomain:       body.FromDomain,
		FromUser:         body.FromUser,
		RegisterUser:     body.RegisterUser,
		RegisterPassword: body.RegisterPassword,
		CallerIDName:     body.CallerIDName,
		CallerIDNumber:   body.CallerIDNumber,
		ExpireSeconds:    body.ExpireSeconds,
		RetrySeconds:     body.RetrySeconds,
		CodecPrefs:       body.CodecPrefs,
		Enabled:          true,
	}
	if body.Enabled != nil {
		trunk.Enabled = *body.Enabled
	} else if existing != nil {
		trunk.Enabled = existing.Enabled
	}
	if existing != nil {
		trunk.Name = existing.Name
		if trunk.Password == "" {
			trunk.Password = existing.Password
		}
		if trunk.RegisterPassword == "" {
			trunk.RegisterPassword = existing.RegisterPassword
		}
		if body.Revision != nil {
			trunk.Revision = *body.Revision
		}
	}
	if err := routing.NormalizeTrunk(&trunk); err != nil {
		return routing.Trunk{}, err
	}
	return trunk, nil
}

func trunkResponseFrom(trunk routing.Trunk) trunkResponse {
	return trunkResponse{
		Domain:              trunk.Domain,
		Name:                trunk.Name,
		TrunkMode:           string(trunk.TrunkMode),
		Profile:             trunk.Profile,
		GatewayName:         trunk.GatewayName,
		Proxy:               trunk.Proxy,
		Transport:           trunk.Transport,
		Username:            trunk.Username,
		PasswordSet:         trunk.Password != "",
		FromDomain:          trunk.FromDomain,
		FromUser:            trunk.FromUser,
		RegisterUser:        trunk.RegisterUser,
		RegisterPasswordSet: trunk.RegisterPassword != "",
		CallerIDName:        trunk.CallerIDName,
		CallerIDNumber:      trunk.CallerIDNumber,
		ExpireSeconds:       trunk.ExpireSeconds,
		RetrySeconds:        trunk.RetrySeconds,
		CodecPrefs:          trunk.CodecPrefs,
		Enabled:             trunk.Enabled,
		Revision:            trunk.Revision,
		CreatedAt:           trunk.CreatedAt,
		UpdatedAt:           trunk.UpdatedAt,
	}
}

func (s *Server) handleTrunkState(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	name, ok := trunkName(w, r)
	if !ok {
		return
	}
	trunk, err := s.trunks.GetTrunk(r.Context(), domain, name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	result := map[string]any{
		"domain":     trunk.Domain,
		"name":       trunk.Name,
		"trunk_mode": string(trunk.TrunkMode),
		"enabled":    trunk.Enabled,
	}
	switch trunk.TrunkMode {
	case routing.TrunkModeRemoteRegister:
		result["register_user"] = trunk.RegisterUser
		if s.deviceControl != nil {
			info, err := s.deviceControl.Device(r.Context(), domain, trunk.RegisterUser)
			if err != nil {
				result["error"] = err.Error()
			} else {
				result["registered"] = info.Registration.Registered
				result["registration"] = info.Registration
			}
		}
	case routing.TrunkModeRegister:
		result["gateway_name"] = trunk.GatewayName
		if s.nodes != nil {
			for _, stats := range s.nodes.Stats() {
				if !stats.Connected {
					continue
				}
				client, ok := s.nodes.Get(stats.Name)
				if !ok {
					continue
				}
				ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
				body, err := client.API(ctx, "sofia status gateway "+trunk.GatewayName)
				cancel()
				if err != nil {
					result["error"] = err.Error()
				} else {
					result["node"] = stats.Name
					result["gateway_status"] = strings.TrimSpace(body)
				}
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, result)
}

func writeTrunkUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "TRUNK_STORE_UNAVAILABLE",
		"trunk store is not configured", requestID(r.Context()))
}

func (s *Server) writeTrunkError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, routing.ErrTrunkNotFound):
		writeError(w, http.StatusNotFound, "TRUNK_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrTrunkExists):
		writeError(w, http.StatusConflict, "TRUNK_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrTrunkInUse):
		writeError(w, http.StatusConflict, "TRUNK_IN_USE", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrTrunkInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config version conflict", requestID(r.Context()))
	case errors.Is(err, routing.ErrDirectoryUserExists):
		writeError(w, http.StatusConflict, "DIRECTORY_USER_EXISTS", "directory user already exists", requestID(r.Context()))
	case errors.Is(err, tenantdomain.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("trunk store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "TRUNK_STORE_TIMEOUT", "trunk store timed out", requestID(r.Context()))
	default:
		s.logger.Error("trunk store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "TRUNK_STORE_ERROR", "trunk store error", requestID(r.Context()))
	}
}
