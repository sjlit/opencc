package fsxml

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

type fakeProvider struct{}

func (fakeProvider) Directory(_ context.Context, domain, user string) ([]byte, error) {
	return []byte(`<document type="freeswitch/xml"><section name="directory"><domain name="` + domain + `"><user id="` + user + `"/></domain></section></document>`), nil
}

func (fakeProvider) Dialplan(_ context.Context, params map[string]string) ([]byte, error) {
	return []byte(`<document type="freeswitch/xml"><section name="dialplan"><context name="` +
		params["context"] + `" data-domain="` + params["domain"] + `" data-destination="` + params["destination"] + `"/></section></document>`), nil
}

func postForm(t *testing.T, h *Handler, values url.Values, remote string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/fs/xml", strings.NewReader(values.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if remote != "" {
		req.RemoteAddr = remote
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDirectory(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: true, AllowAll: true})
	rec := postForm(t, h, url.Values{
		"section": {"directory"},
		"domain":  {"example.com"},
		"user":    {"1000"},
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `name="example.com"`) {
		t.Fatalf("unexpected body %s", rec.Body.String())
	}
}

func TestDialplanDomainFromChannelVariable(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: true, AllowAll: true})
	rec := postForm(t, h, url.Values{
		"section":              {"dialplan"},
		"Hunt-Context":         {DefaultDialplanContext},
		"variable_domain_name": {"ssa.dialme.cn"},
		"variable_sip_to_host": {"ssa.dialme.cn"},
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `data-domain="ssa.dialme.cn"`) {
		t.Fatalf("domain not propagated: %s", rec.Body.String())
	}
}

func TestDialplanTransferDomainWins(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: true, AllowAll: true})
	rec := postForm(t, h, url.Values{
		"section":                     {"dialplan"},
		"Hunt-Context":                {DefaultDialplanContext},
		"variable_cc_transfer_domain": {"b.example.com"},
		"variable_domain_name":        {"a.example.com"},
	}, "")
	if !strings.Contains(rec.Body.String(), `data-domain="b.example.com"`) {
		t.Fatalf("transfer domain not preferred: %s", rec.Body.String())
	}
}

func TestDialplanDestinationFromCaller(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: true, AllowAll: true})
	rec := postForm(t, h, url.Values{
		"section":                   {"dialplan"},
		"Hunt-Context":              {DefaultDialplanContext},
		"Caller-Destination-Number": {"9999"},
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), `data-destination="9999"`) {
		t.Fatalf("destination not propagated: %s", rec.Body.String())
	}
}

func TestEnabledWithoutAllowListDenies(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: true})
	rec := postForm(t, h, url.Values{"section": {"directory"}}, "127.0.0.1:1234")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}

func TestDisabled(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: false})
	rec := postForm(t, h, url.Values{"section": {"directory"}}, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}

func TestNoProvider(t *testing.T) {
	h := New(testLogger(), nil, Options{Enabled: true, AllowAll: true})
	rec := postForm(t, h, url.Values{"section": {"directory"}, "domain": {"example.com"}}, "")
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unexpected status %d", rec.Code)
	}
}

func TestAllowedCIDR(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{
		Enabled:      true,
		AllowedCIDRs: []string{"192.168.9.0/24"},
	})
	rec := postForm(t, h, url.Values{"section": {"directory"}}, "192.168.6.76:1234")
	if rec.Code != http.StatusForbidden {
		t.Fatalf("unexpected status %d", rec.Code)
	}
	rec = postForm(t, h, url.Values{"section": {"directory"}}, "192.168.9.199:1234")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
}

func TestUnknownSection(t *testing.T) {
	h := New(testLogger(), fakeProvider{}, Options{Enabled: true, AllowAll: true})
	rec := postForm(t, h, url.Values{"section": {"unknown"}}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `document type="freeswitch/xml"`) {
		t.Fatalf("unexpected body %s", rec.Body.String())
	}
}

func TestDialplanGateHangsUpManagedContextsWhileRecovering(t *testing.T) {
	gateOpen := false
	h := New(testLogger(), fakeProvider{}, Options{
		Enabled:      true,
		AllowAll:     true,
		DialplanGate: func() bool { return gateOpen },
	})
	rec := postForm(t, h, url.Values{
		"section":      {"dialplan"},
		"Hunt-Context": {DefaultDialplanContext},
		"destination":  {"9999"},
	}, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `application="hangup"`) || !strings.Contains(body, DefaultDialplanContext) {
		t.Fatalf("expected recovery hangup dialplan, got %s", body)
	}
	if strings.Contains(body, "data-domain") {
		t.Fatalf("provider must not be called while gated: %s", body)
	}

	// Non-managed contexts still fall through to the provider.
	rec = postForm(t, h, url.Values{
		"section":      {"dialplan"},
		"Hunt-Context": {"public"},
	}, "")
	if !strings.Contains(rec.Body.String(), `data-domain=`) {
		t.Fatalf("non-managed context was unexpectedly gated: %s", rec.Body.String())
	}

	gateOpen = true
	rec = postForm(t, h, url.Values{
		"section":      {"dialplan"},
		"Hunt-Context": {DefaultDialplanContext},
	}, "")
	if !strings.Contains(rec.Body.String(), `data-domain=`) {
		t.Fatalf("provider was not called after gate opened: %s", rec.Body.String())
	}

	// Directory lookups remain available while gated (registration sync).
	rec = postForm(t, h, url.Values{
		"section": {"directory"},
		"domain":  {"example.com"},
		"user":    {"1000"},
	}, "")
	if !strings.Contains(rec.Body.String(), `name="example.com"`) {
		t.Fatalf("directory lookup was gated: %s", rec.Body.String())
	}
}
