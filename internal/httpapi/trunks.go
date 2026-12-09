package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/sjlit/opencc/internal/store"
	"github.com/sjlit/opencc/internal/telephony"
)

var trunkResourceNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type trunkBody struct {
	Name             string  `json:"name"`
	Mode             string  `json:"mode"`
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
	Version          *uint64 `json:"version"`
}

type trunkResponse struct {
	Domain              string    `json:"domain"`
	Name                string    `json:"name"`
	Mode                string    `json:"mode"`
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
	Version             uint64    `json:"version"`
	CreatedAt           time.Time `json:"created_at"`
	UpdatedAt           time.Time `json:"updated_at"`
}

func (s *Server) handleTrunks(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := trunkDomain(w, r)
	if !ok {
		return
	}
	trunks, err := s.trunks.ListTrunks(r.Context(), domain)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	result := make([]trunkResponse, 0, len(trunks))
	for _, trunk := range trunks {
		result = append(result, trunkResponseFrom(trunk))
	}
	writeJSON(w, http.StatusOK, map[string]any{"trunks": result})
}

func (s *Server) handleTrunk(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := trunkDomain(w, r)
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
	domain, ok := trunkDomain(w, r)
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
	s.reloadSnapshot(r.Context())
	created, err := s.trunks.GetTrunk(r.Context(), trunk.Domain, trunk.Name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	if created.Mode == store.TrunkModePeer || created.Mode == store.TrunkModeRegister {
		s.requestGatewayReload(created.Profile)
	}
	writeJSON(w, http.StatusCreated, trunkResponseFrom(*created))
}

func (s *Server) handleTrunkUpdate(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := trunkDomain(w, r)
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
	if body.Version == nil {
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "version is required", requestID(r.Context()))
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
	s.reloadSnapshot(r.Context())
	updated, err := s.trunks.GetTrunk(r.Context(), domain, name)
	if err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	if existing.Mode == store.TrunkModePeer || existing.Mode == store.TrunkModeRegister ||
		updated.Mode == store.TrunkModePeer || updated.Mode == store.TrunkModeRegister {
		s.requestGatewayReload(updated.Profile)
		if existing.Profile != updated.Profile {
			s.requestGatewayReload(existing.Profile)
		}
		if existing.GatewayName != "" {
			s.requestKillGateway(existing.Profile, existing.GatewayName)
		}
	}
	writeJSON(w, http.StatusOK, trunkResponseFrom(*updated))
}

func (s *Server) handleTrunkDelete(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := trunkDomain(w, r)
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
	if err := s.trunks.DeleteTrunk(r.Context(), domain, name); err != nil {
		s.writeTrunkError(w, r, err)
		return
	}
	s.reloadSnapshot(r.Context())
	if existing.Mode == store.TrunkModePeer || existing.Mode == store.TrunkModeRegister {
		s.requestKillGateway(existing.Profile, existing.GatewayName)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "trunk_deleted",
		"domain": domain,
		"name":   name,
	})
}

func trunkDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "domain is required", requestID(r.Context()))
		return "", false
	}
	return domain, true
}

func trunkName(w http.ResponseWriter, r *http.Request) (string, bool) {
	name := strings.TrimSpace(r.PathValue("name"))
	if !trunkResourceNamePattern.MatchString(name) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid trunk name", requestID(r.Context()))
		return "", false
	}
	return name, true
}

func trunkFromBody(domain string, body trunkBody, existing *store.Trunk) (store.Trunk, error) {
	trunk := store.Trunk{
		Domain:           domain,
		Name:             strings.TrimSpace(body.Name),
		Mode:             store.TrunkMode(strings.TrimSpace(body.Mode)),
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
		if body.Version != nil {
			trunk.Version = *body.Version
		}
	}
	if err := store.NormalizeTrunk(&trunk); err != nil {
		return store.Trunk{}, err
	}
	return trunk, nil
}

func trunkResponseFrom(trunk store.Trunk) trunkResponse {
	return trunkResponse{
		Domain:              trunk.Domain,
		Name:                trunk.Name,
		Mode:                string(trunk.Mode),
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
		Version:             trunk.Version,
		CreatedAt:           trunk.CreatedAt,
		UpdatedAt:           trunk.UpdatedAt,
	}
}

func (s *Server) handleTrunkState(w http.ResponseWriter, r *http.Request) {
	if s.trunks == nil {
		writeTrunkUnavailable(w, r)
		return
	}
	domain, ok := trunkDomain(w, r)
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
		"domain":  trunk.Domain,
		"name":    trunk.Name,
		"mode":    string(trunk.Mode),
		"enabled": trunk.Enabled,
	}
	switch trunk.Mode {
	case store.TrunkModeRemoteRegister:
		result["register_user"] = trunk.RegisterUser
		if s.extensions != nil {
			info, err := s.extensions.Extension(r.Context(), domain, trunk.RegisterUser)
			if err != nil {
				result["error"] = err.Error()
			} else {
				result["registered"] = info.Registration.Registered
				result["registration"] = info.Registration
			}
		}
	case store.TrunkModeRegister:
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
	case errors.Is(err, store.ErrTrunkNotFound):
		writeError(w, http.StatusNotFound, "TRUNK_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrTrunkExists):
		writeError(w, http.StatusConflict, "TRUNK_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrTrunkInUse):
		writeError(w, http.StatusConflict, "TRUNK_IN_USE", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrTrunkInvalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrVersionConflict):
		writeError(w, http.StatusConflict, "CONFIG_VERSION_CONFLICT", "config version conflict", requestID(r.Context()))
	case errors.Is(err, store.ErrDirectoryUserExists):
		writeError(w, http.StatusConflict, "DIRECTORY_USER_EXISTS", "directory user already exists", requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("trunk store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "TRUNK_STORE_TIMEOUT", "trunk store timed out", requestID(r.Context()))
	default:
		s.logger.Error("trunk store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "TRUNK_STORE_ERROR", "trunk store error", requestID(r.Context()))
	}
}
