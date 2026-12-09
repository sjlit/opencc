package fsxml

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/store"
)

func TestStaticProviderDialplanContexts(t *testing.T) {
	provider := NewStaticProvider()

	body, err := provider.Dialplan(context.Background(), map[string]string{
		"context": DefaultDialplanContext,
		"domain":  "A.Example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	for _, fragment := range []string{
		`<context name="opencc">`,
		`data="cc_call_uuid=${call_uuid}"`,
		`data="cc_call_id=${call_uuid}"`,
		`data="cc_domain=a.example.com"`,
		`data="cc_flow_id=default"`,
		`data="cc_flow_version=0"`,
		`application="answer"`,
		`application="park"`,
	} {
		if !strings.Contains(xml, fragment) {
			t.Fatalf("dialplan missing %q:\n%s", fragment, xml)
		}
	}

	body, err = provider.Dialplan(context.Background(), map[string]string{"context": "default"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `context name="opencc"`) {
		t.Fatalf("non-opencc context must return an empty document:\n%s", body)
	}
	if !strings.Contains(string(body), `document type="freeswitch/xml"`) {
		t.Fatalf("empty document missing root: %s", body)
	}
}

func TestStaticProviderDirectoryIsEmpty(t *testing.T) {
	body, err := NewStaticProvider().Directory(context.Background(), "example.com", "1000")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `section name="directory"`) {
		t.Fatalf("static provider must not serve directory: %s", body)
	}
}

type fakeInboundRoutes struct {
	flowID  string
	version int
	found   bool
	err     error
}

func (f fakeInboundRoutes) LookupInbound(context.Context, string, string) (string, int, bool, error) {
	return f.flowID, f.version, f.found, f.err
}

func TestStaticProviderInboundRoute(t *testing.T) {
	provider := NewStaticProvider(fakeInboundRoutes{flowID: "support", version: 2, found: true})
	body, err := provider.Dialplan(context.Background(), map[string]string{
		"context":     DefaultDialplanContext,
		"domain":      "ssa.dialme.cn",
		"destination": "9999",
	})
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	for _, fragment := range []string{
		`data="cc_domain=ssa.dialme.cn"`,
		`data="cc_flow_id=support"`,
		`data="cc_flow_version=2"`,
	} {
		if !strings.Contains(xml, fragment) {
			t.Fatalf("dialplan missing %q:\n%s", fragment, xml)
		}
	}
}

func TestStaticProviderFallsBackToDefaultFlow(t *testing.T) {
	provider := NewStaticProvider(fakeInboundRoutes{found: false})
	body, err := provider.Dialplan(context.Background(), map[string]string{
		"context":     DefaultDialplanContext,
		"domain":      "ssa.dialme.cn",
		"destination": "9999",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `data="cc_flow_id=default"`) ||
		!strings.Contains(string(body), `data="cc_flow_version=0"`) {
		t.Fatalf("unexpected fallback dialplan: %s", body)
	}
}

type fakeDeviceProvider struct {
	devices map[string]store.Device
	list    []store.Device
	err     error
}

func (f fakeDeviceProvider) GetDevice(_ context.Context, domain, extension string) (*store.Device, error) {
	if f.err != nil {
		return nil, f.err
	}
	device, ok := f.devices[domain+"/"+extension]
	if !ok {
		return nil, store.ErrDeviceNotFound
	}
	return &device, nil
}

func (f fakeDeviceProvider) ListDevices(context.Context, string) ([]store.Device, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f fakeDeviceProvider) CountDevices(_ context.Context, domain string) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	var count int64
	for key := range f.devices {
		if strings.HasPrefix(key, domain+"/") {
			count++
		}
	}
	for _, device := range f.list {
		if device.Domain == domain {
			count++
		}
	}
	return count, nil
}

func TestStaticProviderDynamicDirectory(t *testing.T) {
	provider := NewProvider(nil, fakeDeviceProvider{
		devices: map[string]store.Device{
			"ssa.dialme.cn/15626585645": {
				Domain:         "ssa.dialme.cn",
				Extension:      "15626585645",
				DisplayName:    `pjsua <A> & co`,
				Password:       "Pwd#15626585645",
				CallTimeout:    45,
				UserContext:    "default",
				CallerIDName:   `pjsua <A> & co`,
				CallerIDNumber: "15626585645",
				Enabled:        true,
			},
		},
	})
	body, err := provider.Directory(context.Background(), "ssa.dialme.cn", "15626585645")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, fragment := range []string{
		`<section name="directory">`,
		`<domain name="ssa.dialme.cn" alias="true">`,
		`<user id="15626585645">`,
		`<param name="password" value="Pwd#15626585645"></param>`,
		`<param name="vm-password" value="Pwd#15626585645"></param>`,
		`<variable name="user_context" value="default"></variable>`,
		`<variable name="effective_caller_id_name" value="pjsua &lt;A&gt; &amp; co"></variable>`,
		`<variable name="ring_timeout" value="45"></variable>`,
	} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("directory missing %q:\n%s", fragment, text)
		}
	}
}

func TestStaticProviderDynamicDirectoryNotFound(t *testing.T) {
	configured := NewProvider(nil, fakeDeviceProvider{
		devices: map[string]store.Device{
			"ssa.dialme.cn/1001": {Domain: "ssa.dialme.cn", Extension: "1001", Password: "x", Enabled: true},
		},
	})
	body, err := configured.Directory(context.Background(), "ssa.dialme.cn", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `section name="result"`) ||
		!strings.Contains(string(body), `status="user not found"`) {
		t.Fatalf("unexpected not-found directory: %s", body)
	}

	disabled := NewProvider(nil, fakeDeviceProvider{
		devices: map[string]store.Device{
			"ssa.dialme.cn/1001": {Domain: "ssa.dialme.cn", Extension: "1001", Password: "x", Enabled: false},
		},
	})
	body, err = disabled.Directory(context.Background(), "ssa.dialme.cn", "1001")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `status="user not found"`) {
		t.Fatalf("disabled device should be not found: %s", body)
	}
}

func TestStaticProviderDynamicDirectoryEmptyFallsBack(t *testing.T) {
	provider := NewProvider(nil, fakeDeviceProvider{})
	for _, user := range []string{"missing", ""} {
		body, err := provider.Directory(context.Background(), "ssa.dialme.cn", user)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(body), `section name="directory"`) {
			t.Fatalf("empty devices must fall back to static directory: %s", body)
		}
		if !strings.Contains(string(body), `document type="freeswitch/xml"`) {
			t.Fatalf("fallback document missing root: %s", body)
		}
	}
}

func TestStaticProviderDynamicDirectoryListsEnabled(t *testing.T) {
	provider := NewProvider(nil, fakeDeviceProvider{
		list: []store.Device{
			{Domain: "ssa.dialme.cn", Extension: "1001", Password: "a", Enabled: true},
			{Domain: "ssa.dialme.cn", Extension: "1002", Password: "b", Enabled: false},
		},
	})
	body, err := provider.Directory(context.Background(), "ssa.dialme.cn", "")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	if !strings.Contains(text, `<user id="1001">`) {
		t.Fatalf("enabled device missing: %s", text)
	}
	if strings.Contains(text, `<user id="1002">`) {
		t.Fatalf("disabled device should be omitted: %s", text)
	}
}

func TestStaticProviderDynamicDirectoryError(t *testing.T) {
	sentinel := errors.New("db down")
	provider := NewProvider(nil, fakeDeviceProvider{err: sentinel})
	if _, err := provider.Directory(context.Background(), "ssa.dialme.cn", "1001"); !errors.Is(err, sentinel) {
		t.Fatalf("expected provider error, got %v", err)
	}
}
