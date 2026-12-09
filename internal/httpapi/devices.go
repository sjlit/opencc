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

var (
	deviceExtensionPattern = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	deviceContextPattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

type deviceBody struct {
	Extension      string  `json:"extension"`
	DisplayName    string  `json:"display_name"`
	Password       string  `json:"password"`
	CallTimeout    int     `json:"call_timeout"`
	Contact        string  `json:"contact"`
	UserContext    string  `json:"user_context"`
	CallerIDName   string  `json:"caller_id_name"`
	CallerIDNumber string  `json:"caller_id_number"`
	Enabled        *bool   `json:"enabled"`
	Version        *uint64 `json:"version"`
}

type deviceResponse struct {
	Domain         string    `json:"domain"`
	Extension      string    `json:"extension"`
	DisplayName    string    `json:"display_name"`
	CallTimeout    int       `json:"call_timeout"`
	Contact        string    `json:"contact,omitempty"`
	UserContext    string    `json:"user_context"`
	CallerIDName   string    `json:"caller_id_name,omitempty"`
	CallerIDNumber string    `json:"caller_id_number,omitempty"`
	Enabled        bool      `json:"enabled"`
	PasswordSet    bool      `json:"password_set"`
	Version        uint64    `json:"version"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
		return
	}
	domain, ok := deviceDomain(w, r)
	if !ok {
		return
	}
	devices, err := s.devices.ListDevices(r.Context(), domain)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	result := make([]deviceResponse, 0, len(devices))
	for _, device := range devices {
		result = append(result, deviceResponseFrom(device))
	}
	writeJSON(w, http.StatusOK, map[string]any{"devices": result})
}

func (s *Server) handleDevice(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
		return
	}
	domain, ok := deviceDomain(w, r)
	if !ok {
		return
	}
	extension, ok := deviceExtension(w, r)
	if !ok {
		return
	}
	device, err := s.devices.GetDevice(r.Context(), domain, extension)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceResponseFrom(*device))
}

func (s *Server) handleDeviceCreate(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
		return
	}
	domain, ok := deviceDomain(w, r)
	if !ok {
		return
	}
	var body deviceBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	device, err := deviceFromBody(domain, body, nil)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	if err := s.devices.CreateDevice(r.Context(), device); err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	s.reloadSnapshot(r.Context())
	created, err := s.devices.GetDevice(r.Context(), device.Domain, device.Extension)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, deviceResponseFrom(*created))
}

func (s *Server) handleDeviceUpdate(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
		return
	}
	domain, ok := deviceDomain(w, r)
	if !ok {
		return
	}
	extension, ok := deviceExtension(w, r)
	if !ok {
		return
	}
	existing, err := s.devices.GetDevice(r.Context(), domain, extension)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	var body deviceBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Extension != "" && strings.TrimSpace(body.Extension) != extension {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "extension does not match path", requestID(r.Context()))
		return
	}
	if body.Version == nil {
		writeError(w, http.StatusBadRequest, "VERSION_REQUIRED", "version is required", requestID(r.Context()))
		return
	}
	device, err := deviceFromBody(domain, body, existing)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	device.Extension = extension
	if err := s.devices.UpdateDevice(r.Context(), device); err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	s.reloadSnapshot(r.Context())
	updated, err := s.devices.GetDevice(r.Context(), domain, extension)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, deviceResponseFrom(*updated))
}

func (s *Server) handleDeviceDelete(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
		return
	}
	domain, ok := deviceDomain(w, r)
	if !ok {
		return
	}
	extension, ok := deviceExtension(w, r)
	if !ok {
		return
	}
	if err := s.devices.DeleteDevice(r.Context(), domain, extension); err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	s.reloadSnapshot(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "device_deleted",
		"domain":    domain,
		"extension": extension,
	})
}

func deviceDomain(w http.ResponseWriter, r *http.Request) (string, bool) {
	domain := telephony.NormalizeDomain(r.PathValue("domain"))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "domain is required", requestID(r.Context()))
		return "", false
	}
	return domain, true
}

func deviceExtension(w http.ResponseWriter, r *http.Request) (string, bool) {
	extension := strings.TrimSpace(r.PathValue("extension"))
	if !deviceExtensionPattern.MatchString(extension) {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "invalid extension", requestID(r.Context()))
		return "", false
	}
	return extension, true
}

func deviceFromBody(domain string, body deviceBody, existing *store.Device) (store.Device, error) {
	extension := strings.TrimSpace(body.Extension)
	if extension == "" && existing != nil {
		extension = existing.Extension
	}
	if !deviceExtensionPattern.MatchString(extension) {
		return store.Device{}, &deviceError{message: "invalid extension"}
	}
	password := body.Password
	if password == "" && existing != nil {
		password = existing.Password
	}
	if password == "" {
		return store.Device{}, &deviceError{message: "password is required"}
	}
	if len(password) > 128 || strings.ContainsAny(password, "\r\n") {
		return store.Device{}, &deviceError{message: "invalid password"}
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = extension
	}
	if len(displayName) > 128 || strings.ContainsAny(displayName, "\r\n") {
		return store.Device{}, &deviceError{message: "invalid display_name"}
	}
	contact := strings.TrimSpace(body.Contact)
	if len(contact) > 255 || strings.ContainsAny(contact, "\r\n") {
		return store.Device{}, &deviceError{message: "invalid contact"}
	}
	userContext := strings.TrimSpace(body.UserContext)
	if userContext == "" {
		userContext = "default"
	}
	if !deviceContextPattern.MatchString(userContext) {
		return store.Device{}, &deviceError{message: "invalid user_context"}
	}
	callerIDName := strings.TrimSpace(body.CallerIDName)
	if len(callerIDName) > 128 || strings.ContainsAny(callerIDName, "\r\n") {
		return store.Device{}, &deviceError{message: "invalid caller_id_name"}
	}
	callerIDNumber := strings.TrimSpace(body.CallerIDNumber)
	if len(callerIDNumber) > 64 || strings.ContainsAny(callerIDNumber, "\r\n") {
		return store.Device{}, &deviceError{message: "invalid caller_id_number"}
	}
	callTimeout := body.CallTimeout
	if callTimeout == 0 {
		callTimeout = 30
	}
	if callTimeout < 0 || callTimeout > 3600 {
		return store.Device{}, &deviceError{message: "call_timeout must be between 1 and 3600"}
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	} else if existing != nil {
		enabled = existing.Enabled
	}
	var version uint64
	if body.Version != nil {
		version = *body.Version
	}
	return store.Device{
		Domain:         domain,
		Extension:      extension,
		DisplayName:    displayName,
		Password:       password,
		CallTimeout:    callTimeout,
		Contact:        contact,
		UserContext:    userContext,
		CallerIDName:   callerIDName,
		CallerIDNumber: callerIDNumber,
		Enabled:        enabled,
		Version:        version,
	}, nil
}

func deviceResponseFrom(device store.Device) deviceResponse {
	return deviceResponse{
		Domain:         device.Domain,
		Extension:      device.Extension,
		DisplayName:    device.DisplayName,
		CallTimeout:    device.CallTimeout,
		Contact:        device.Contact,
		UserContext:    device.UserContext,
		CallerIDName:   device.CallerIDName,
		CallerIDNumber: device.CallerIDNumber,
		Enabled:        device.Enabled,
		PasswordSet:    device.Password != "",
		Version:        device.Version,
		CreatedAt:      device.CreatedAt,
		UpdatedAt:      device.UpdatedAt,
	}
}

type deviceError struct {
	message string
}

func (e *deviceError) Error() string { return e.message }

func writeDeviceUnavailable(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusServiceUnavailable, "DEVICE_STORE_UNAVAILABLE", "device store is not configured", requestID(r.Context()))
}

func (s *Server) writeDeviceError(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *deviceError
	switch {
	case errors.As(err, &invalid):
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", invalid.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrDeviceNotFound):
		writeError(w, http.StatusNotFound, "DEVICE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrDeviceExists):
		writeError(w, http.StatusConflict, "DEVICE_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, store.ErrVersionConflict):
		writeError(w, http.StatusConflict, "CONFIG_VERSION_CONFLICT", "config version conflict", requestID(r.Context()))
	case errors.Is(err, store.ErrDirectoryUserExists):
		writeError(w, http.StatusConflict, "DIRECTORY_USER_EXISTS", "directory user already exists", requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("device store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "DEVICE_STORE_TIMEOUT", "device store timed out", requestID(r.Context()))
	default:
		s.logger.Error("device store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "DEVICE_STORE_ERROR", "device store error", requestID(r.Context()))
	}
}
