package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
	"github.com/sjlit/opencc/internal/configstate"
	"github.com/sjlit/opencc/internal/routing"
)

type fakeDeviceStore struct {
	mutex   sync.Mutex
	devices map[string]routing.Device
	err     error
}

func newFakeDeviceStore() *fakeDeviceStore {
	return &fakeDeviceStore{devices: make(map[string]routing.Device)}
}

func deviceKey(domain, extension string) string { return domain + "/" + extension }

func (f *fakeDeviceStore) GetDevice(_ context.Context, domain, extension string) (*routing.Device, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	device, ok := f.devices[deviceKey(domain, extension)]
	if !ok {
		return nil, routing.ErrDeviceNotFound
	}
	return &device, nil
}

func (f *fakeDeviceStore) ListDevices(_ context.Context, domain string) ([]routing.Device, error) {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	result := make([]routing.Device, 0)
	for _, device := range f.devices {
		if device.Domain == domain {
			result = append(result, device)
		}
	}
	return result, nil
}

func (f *fakeDeviceStore) CreateDevice(_ context.Context, device routing.Device) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.err != nil {
		return f.err
	}
	key := deviceKey(device.Domain, device.Number)
	if _, ok := f.devices[key]; ok {
		return routing.ErrDeviceExists
	}
	now := time.Now()
	device.Revision = 1
	device.CreatedAt = now
	device.UpdatedAt = now
	f.devices[key] = device
	return nil
}

func (f *fakeDeviceStore) UpdateDevice(_ context.Context, device routing.Device) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.err != nil {
		return f.err
	}
	key := deviceKey(device.Domain, device.Number)
	existing, ok := f.devices[key]
	if !ok {
		return routing.ErrDeviceNotFound
	}
	if device.Revision > 0 && device.Revision != existing.Revision {
		return configstate.ErrRevisionConflict
	}
	device.Revision = existing.Revision + 1
	device.CreatedAt = existing.CreatedAt
	device.UpdatedAt = time.Now()
	f.devices[key] = device
	return nil
}

func (f *fakeDeviceStore) DeleteDevice(_ context.Context, domain, extension string) error {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	if f.err != nil {
		return f.err
	}
	key := deviceKey(domain, extension)
	if _, ok := f.devices[key]; !ok {
		return routing.ErrDeviceNotFound
	}
	delete(f.devices, key)
	return nil
}

func newDeviceTestServer(devices DeviceStore) *Server {
	cfg := config.Default()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(Deps{Config: cfg, Logger: logger, Devices: devices})
}

func deviceRequest(method, path, body string) *http.Request {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req = authorizeTestRequest(req, testDomainAlt)
	req.Header.Set("Content-Type", "application/json")
	return req
}

func TestDeviceCRUD(t *testing.T) {
	devices := newFakeDeviceStore()
	s := newDeviceTestServer(devices)

	body := `{
		"number":"15626585645",
		"display_name":"pjsua A",
		"password":"Pwd#15626585645",
		"call_timeout":45,
		"user_context":"default",
		"enabled":true
	}`
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodPost, "/api/v1/devices", body))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status %d: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "Pwd#") || !strings.Contains(rec.Body.String(), `"password_set":true`) {
		t.Fatalf("password must be masked: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodGet, "/api/v1/devices", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"number":"15626585645"`) {
		t.Fatalf("list status %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodGet, "/api/v1/devices/15626585645", ""))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"call_timeout":45`) {
		t.Fatalf("get status %d: %s", rec.Code, rec.Body.String())
	}

	update := `{"display_name":"pjsua A2","call_timeout":60,"enabled":true,"revision":1}`
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodPut, "/api/v1/devices/15626585645", update))
	if rec.Code != http.StatusOK {
		t.Fatalf("update status %d: %s", rec.Code, rec.Body.String())
	}
	stored := devices.devices[deviceKey("test.local", "15626585645")]
	if stored.DisplayName != "pjsua A2" || stored.CallTimeout != 60 || stored.Password != "Pwd#15626585645" {
		t.Fatalf("unexpected stored device: %+v", stored)
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodPost, "/api/v1/devices", body))
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "DEVICE_EXISTS") {
		t.Fatalf("duplicate status %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodDelete, "/api/v1/devices/15626585645", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("delete status %d: %s", rec.Code, rec.Body.String())
	}
	if _, ok := devices.devices[deviceKey("test.local", "15626585645")]; ok {
		t.Fatal("device was not deleted")
	}
}

func TestDeviceAPIErrors(t *testing.T) {
	devices := newFakeDeviceStore()
	s := newDeviceTestServer(devices)

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodGet, "/api/v1/devices/missing", ""))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "DEVICE_NOT_FOUND") {
		t.Fatalf("unexpected missing device response %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodPost, "/api/v1/devices", `{"number":"bad name","password":"x"}`))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "INVALID_ARGUMENT") {
		t.Fatalf("unexpected invalid device response %d: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, deviceRequest(http.MethodPost, "/api/v1/devices", `{"number":"1001"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing password status %d: %s", rec.Code, rec.Body.String())
	}
}

func (f *fakeDeviceStore) ListDevicesPage(_ context.Context, filter routing.DeviceListFilter) ([]routing.Device, int64, error) {
	devices, err := f.ListDevices(context.Background(), filter.Domain)
	if err != nil {
		return nil, 0, err
	}
	result := make([]routing.Device, 0, len(devices))
	for _, device := range devices {
		if filter.Enabled != nil && device.Enabled != *filter.Enabled {
			continue
		}
		result = append(result, device)
	}
	items, total := fakePage(result, filter.Limit, filter.Offset)
	return items, total, nil
}
