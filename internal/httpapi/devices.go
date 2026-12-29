package httpapi

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	telregistry "github.com/sjlit/opencc/internal/telephony/registry"

	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/routing"
	"github.com/sjlit/opencc/internal/tenant"
)

var (
	deviceNumberPattern  = regexp.MustCompile(`^[A-Za-z0-9_+*#.\-]{1,64}$`)
	deviceContextPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

type deviceBody struct {
	Number         string  `json:"number"`
	DisplayName    string  `json:"display_name"`
	Password       string  `json:"password"`
	CallTimeout    int     `json:"call_timeout"`
	UserContext    string  `json:"user_context"`
	CallerIDName   string  `json:"caller_id_name"`
	CallerIDNumber string  `json:"caller_id_number"`
	Enabled        *bool   `json:"enabled"`
	Revision       *uint64 `json:"revision"`
}

type deviceResponse struct {
	Domain         string                    `json:"domain"`
	Number         string                    `json:"number"`
	DisplayName    string                    `json:"display_name"`
	CallTimeout    int                       `json:"call_timeout"`
	UserContext    string                    `json:"user_context"`
	CallerIDName   string                    `json:"caller_id_name,omitempty"`
	CallerIDNumber string                    `json:"caller_id_number,omitempty"`
	Enabled        bool                      `json:"enabled"`
	PasswordSet    bool                      `json:"password_set"`
	Revision       uint64                    `json:"revision"`
	CreatedAt      time.Time                 `json:"created_at"`
	UpdatedAt      time.Time                 `json:"updated_at"`
	State          string                    `json:"state,omitempty"`
	Registration   *telregistry.Registration `json:"registration,omitempty"`
	CurrentUser    *telregistry.DeviceUser   `json:"current_user,omitempty"`
	CurrentCall    *telregistry.DeviceCall   `json:"current_call,omitempty"`
}

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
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
	devices, total, err := s.devices.ListDevicesPage(r.Context(), routing.DeviceListFilter{
		Domain: domain, Query: queryString(r, "q"), Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	result := make([]deviceResponse, 0, len(devices))
	for _, device := range devices {
		result = append(result, deviceResponseFrom(device))
	}
	writePage(w, http.StatusOK, result, total, limit, offset)
}

func (s *Server) handleDeviceOptions(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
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
	devices, total, err := s.devices.ListDevicesPage(r.Context(), routing.DeviceListFilter{
		Domain: domain, Query: queryString(r, "q"), Enabled: enabled, Limit: limit, Offset: offset,
	})
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	items := make([]deviceOptionItem, 0, len(devices))
	for _, device := range devices {
		label := device.Number
		if device.DisplayName != "" {
			label = device.DisplayName + " (" + device.Number + ")"
		}
		items = append(items, deviceOptionItem{
			Value: device.Number, Label: label, Enabled: device.Enabled,
			Number: device.Number, DisplayName: device.DisplayName,
		})
	}
	writeOptions(w, r, limit, offset, items, total)
}

func (s *Server) handleDevice(w http.ResponseWriter, r *http.Request) {
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	number, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	if s.devices == nil {
		if s.deviceControl == nil {
			writeDeviceUnavailable(w, r)
			return
		}
		info, err := s.deviceControl.Device(r.Context(), domain, number)
		if err != nil {
			s.writeDeviceControlError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, info)
		return
	}
	device, err := s.devices.GetDevice(r.Context(), domain, number)
	if err != nil {
		if errors.Is(err, routing.ErrDeviceNotFound) && s.deviceControl != nil {
			info, runtimeErr := s.deviceControl.Device(r.Context(), domain, number)
			if runtimeErr == nil {
				writeJSON(w, http.StatusOK, info)
				return
			}
		}
		s.writeDeviceError(w, r, err)
		return
	}
	resp := deviceResponseFrom(*device)
	if s.deviceControl != nil {
		if info, err := s.deviceControl.Device(r.Context(), domain, number); err == nil {
			resp.State = info.State
			if info.Registration.Registered {
				registration := info.Registration
				resp.Registration = &registration
			}
			resp.CurrentUser = info.CurrentUser
			resp.CurrentCall = info.Call
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleDeviceCreate(w http.ResponseWriter, r *http.Request) {
	if s.devices == nil {
		writeDeviceUnavailable(w, r)
		return
	}
	domain, ok := s.requestDomain(w, r)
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
	s.notifyConfig(r.Context())
	created, err := s.devices.GetDevice(r.Context(), device.Domain, device.Number)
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
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	number, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	existing, err := s.devices.GetDevice(r.Context(), domain, number)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	var body deviceBody
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", err.Error(), requestID(r.Context()))
		return
	}
	if body.Number != "" && strings.TrimSpace(body.Number) != number {
		writeError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "number does not match path", requestID(r.Context()))
		return
	}
	if body.Revision == nil {
		writeError(w, http.StatusBadRequest, "REVISION_REQUIRED", "revision is required", requestID(r.Context()))
		return
	}
	if body.Enabled != nil && !*body.Enabled && s.deviceControl != nil {
		if info, err := s.deviceControl.Device(r.Context(), domain, number); err == nil && (info.CurrentUser != nil || info.Call != nil) {
			writeError(w, http.StatusConflict, "DEVICE_BUSY", "device is logged in or has an active call", requestID(r.Context()))
			return
		}
	}
	device, err := deviceFromBody(domain, body, existing)
	if err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	device.Number = number
	if err := s.devices.UpdateDevice(r.Context(), device); err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	updated, err := s.devices.GetDevice(r.Context(), domain, number)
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
	domain, ok := s.requestDomain(w, r)
	if !ok {
		return
	}
	number, ok := s.deviceNumberPath(w, r)
	if !ok {
		return
	}
	if s.deviceControl != nil {
		if info, err := s.deviceControl.Device(r.Context(), domain, number); err == nil && (info.CurrentUser != nil || info.Call != nil) {
			writeError(w, http.StatusConflict, "DEVICE_BUSY", "device is logged in or has an active call", requestID(r.Context()))
			return
		}
	}
	if s.users != nil {
		users, err := s.users.ListUsers(r.Context(), domain)
		if err != nil {
			s.writeUserError(w, r, err)
			return
		}
		for _, user := range users {
			if user.PrimaryDeviceNumber == number {
				writeError(w, http.StatusConflict, "DEVICE_IS_PRIMARY", "device is a user's primary device", requestID(r.Context()))
				return
			}
		}
	}
	if err := s.devices.DeleteDevice(r.Context(), domain, number); err != nil {
		s.writeDeviceError(w, r, err)
		return
	}
	s.notifyConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"result": "device_deleted",
		"domain": domain,
		"number": number,
	})
}

func deviceFromBody(domain string, body deviceBody, existing *routing.Device) (routing.Device, error) {
	number := strings.TrimSpace(body.Number)
	if number == "" && existing != nil {
		number = existing.Number
	}
	if !deviceNumberPattern.MatchString(number) {
		return routing.Device{}, &deviceError{message: "invalid number"}
	}
	password := body.Password
	if password == "" && existing != nil {
		password = existing.Password
	}
	if password == "" {
		return routing.Device{}, &deviceError{message: "password is required"}
	}
	if len(password) > 128 || strings.ContainsAny(password, "\r\n") {
		return routing.Device{}, &deviceError{message: "invalid password"}
	}
	displayName := strings.TrimSpace(body.DisplayName)
	if displayName == "" {
		displayName = number
	}
	if len(displayName) > 128 || strings.ContainsAny(displayName, "\r\n") {
		return routing.Device{}, &deviceError{message: "invalid display_name"}
	}
	userContext := strings.TrimSpace(body.UserContext)
	if userContext == "" {
		userContext = "default"
	}
	if !deviceContextPattern.MatchString(userContext) {
		return routing.Device{}, &deviceError{message: "invalid user_context"}
	}
	callerIDName := strings.TrimSpace(body.CallerIDName)
	if len(callerIDName) > 128 || strings.ContainsAny(callerIDName, "\r\n") {
		return routing.Device{}, &deviceError{message: "invalid caller_id_name"}
	}
	callerIDNumber := strings.TrimSpace(body.CallerIDNumber)
	if len(callerIDNumber) > 64 || strings.ContainsAny(callerIDNumber, "\r\n") {
		return routing.Device{}, &deviceError{message: "invalid caller_id_number"}
	}
	callTimeout := body.CallTimeout
	if callTimeout == 0 {
		callTimeout = 30
	}
	if callTimeout < 0 || callTimeout > 3600 {
		return routing.Device{}, &deviceError{message: "call_timeout must be between 1 and 3600"}
	}
	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	} else if existing != nil {
		enabled = existing.Enabled
	}
	var revision uint64
	if body.Revision != nil {
		revision = *body.Revision
	}
	return routing.Device{
		Domain:         domain,
		Number:         number,
		DisplayName:    displayName,
		Password:       password,
		CallTimeout:    callTimeout,
		UserContext:    userContext,
		CallerIDName:   callerIDName,
		CallerIDNumber: callerIDNumber,
		Enabled:        enabled,
		Revision:       revision,
	}, nil
}

func deviceResponseFrom(device routing.Device) deviceResponse {
	return deviceResponse{
		Domain:         device.Domain,
		Number:         device.Number,
		DisplayName:    device.DisplayName,
		CallTimeout:    device.CallTimeout,
		UserContext:    device.UserContext,
		CallerIDName:   device.CallerIDName,
		CallerIDNumber: device.CallerIDNumber,
		Enabled:        device.Enabled,
		PasswordSet:    device.Password != "",
		Revision:       device.Revision,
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
	case errors.Is(err, routing.ErrDeviceNotFound):
		writeError(w, http.StatusNotFound, "DEVICE_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrDeviceExists):
		writeError(w, http.StatusConflict, "DEVICE_EXISTS", err.Error(), requestID(r.Context()))
	case errors.Is(err, routing.ErrDeviceInUse):
		writeError(w, http.StatusConflict, "DEVICE_IN_USE", err.Error(), requestID(r.Context()))
	case errors.Is(err, tenant.ErrNotFound):
		writeError(w, http.StatusNotFound, "DOMAIN_NOT_FOUND", err.Error(), requestID(r.Context()))
	case errors.Is(err, configstate.ErrRevisionConflict):
		writeError(w, http.StatusConflict, "CONFIG_REVISION_CONFLICT", "config revision conflict", requestID(r.Context()))
	case errors.Is(err, routing.ErrDirectoryUserExists):
		writeError(w, http.StatusConflict, "DIRECTORY_USER_EXISTS", "directory user already exists", requestID(r.Context()))
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.logger.Error("device store timeout", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusGatewayTimeout, "DEVICE_STORE_TIMEOUT", "device store timed out", requestID(r.Context()))
	default:
		s.logger.Error("device store error", "request_id", requestID(r.Context()), "error", err)
		writeError(w, http.StatusInternalServerError, "DEVICE_STORE_ERROR", "device store error", requestID(r.Context()))
	}
}
