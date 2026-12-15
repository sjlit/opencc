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
		`data="cc_call_id=${call_uuid}"`,
		`data="cc_primary_leg=true"`,
		`data="cc_leg_role=caller"`,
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
		`data="cc_direction=inbound"`,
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
				Number:         "15626585645",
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
		`<variable name="cc_device_number" value="15626585645"></variable>`,
	} {
		if !strings.Contains(text, fragment) {
			t.Fatalf("directory missing %q:\n%s", fragment, text)
		}
	}
}

func TestStaticProviderDynamicDirectoryNotFound(t *testing.T) {
	configured := NewProvider(nil, fakeDeviceProvider{
		devices: map[string]store.Device{
			"ssa.dialme.cn/1001": {Domain: "ssa.dialme.cn", Number: "1001", Password: "x", Enabled: true},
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
			"ssa.dialme.cn/1001": {Domain: "ssa.dialme.cn", Number: "1001", Password: "x", Enabled: false},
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
			{Domain: "ssa.dialme.cn", Number: "1001", Password: "a", Enabled: true},
			{Domain: "ssa.dialme.cn", Number: "1002", Password: "b", Enabled: false},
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

type fakeTrunkProvider struct {
	remote   map[string]store.Trunk
	list     []store.Trunk
	gateways []store.Trunk
	err      error
}

func (f fakeTrunkProvider) GetRemoteRegister(_ context.Context, domain, user string) (*store.Trunk, error) {
	if f.err != nil {
		return nil, f.err
	}
	trunk, ok := f.remote[domain+"/"+user]
	if !ok {
		return nil, store.ErrTrunkNotFound
	}
	return &trunk, nil
}

func (f fakeTrunkProvider) ListRemoteRegisters(context.Context, string) ([]store.Trunk, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f fakeTrunkProvider) CountRemoteRegisters(context.Context, string) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	return int64(len(f.list)), nil
}

func (f fakeTrunkProvider) ListGateways(context.Context) ([]store.Trunk, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.gateways, nil
}

type fakeOutboundProvider struct {
	route *store.OutboundRoute
	trunk *store.Trunk
	err   error
}

func (f fakeOutboundProvider) LookupOutbound(context.Context, string, string) (*store.OutboundRoute, *store.Trunk, error) {
	return f.route, f.trunk, f.err
}

func TestStaticProviderDirectoryIncludesRemoteRegisterTrunks(t *testing.T) {
	trunks := fakeTrunkProvider{
		list: []store.Trunk{{
			Domain:           "ssa.dialme.cn",
			Name:             "remote-a",
			TrunkMode:        store.TrunkModeRemoteRegister,
			RegisterUser:     "gw100",
			RegisterPassword: "pwd100",
			Enabled:          true,
		}},
		remote: map[string]store.Trunk{
			"ssa.dialme.cn/gw100": {
				Domain:           "ssa.dialme.cn",
				Name:             "remote-a",
				TrunkMode:        store.TrunkModeRemoteRegister,
				RegisterUser:     "gw100",
				RegisterPassword: "pwd100",
				Enabled:          true,
			},
		},
	}
	provider := NewFullProvider(nil, fakeDeviceProvider{}, trunks, nil)
	body, err := provider.Directory(context.Background(), "ssa.dialme.cn", "gw100")
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	if !strings.Contains(xml, `<user id="gw100">`) || !strings.Contains(xml, `name="password" value="pwd100"`) {
		t.Fatalf("remote-register trunk missing from directory: %s", xml)
	}
	if strings.Contains(xml, "cc_device_number") {
		t.Fatalf("remote-register trunk must not be attributed as a managed device: %s", xml)
	}
}

func TestStaticProviderOutboundDialplan(t *testing.T) {
	route := &store.OutboundRoute{
		Domain:       "ssa.dialme.cn",
		Name:         "nine",
		MatchPrefix:  "9",
		StripDigits:  1,
		Prepend:      "0",
		TrunkName:    "peer-a",
		CallerIDMode: "trunk",
		Enabled:      true,
	}
	trunk := &store.Trunk{
		Domain:      "ssa.dialme.cn",
		Name:        "peer-a",
		TrunkMode:   store.TrunkModePeer,
		GatewayName: "cc_peer-a",
		Enabled:     true,
	}
	provider := NewFullProvider(nil, nil, nil, fakeOutboundProvider{route: route, trunk: trunk})
	body, err := provider.Dialplan(context.Background(), map[string]string{
		"context":       OutboundDialplanContext,
		"domain":        "ssa.dialme.cn",
		"destination":   "90123",
		"caller_number": "1001",
	})
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	for _, fragment := range []string{
		`<context name="opencc_outbound">`,
		`data="cc_direction=outbound"`,
		`data="cc_outbound_route=nine"`,
		`data="cc_outbound_number=00123"`,
		`data="sofia/gateway/cc_peer-a/00123"`,
	} {
		if !strings.Contains(xml, fragment) {
			t.Fatalf("outbound dialplan missing %q:\n%s", fragment, xml)
		}
	}

	trunk.TrunkMode = store.TrunkModeRemoteRegister
	trunk.GatewayName = ""
	trunk.RegisterUser = "gw100"
	body, err = provider.Dialplan(context.Background(), map[string]string{
		"context":     OutboundDialplanContext,
		"domain":      "ssa.dialme.cn",
		"destination": "90123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `data="user/gw100@ssa.dialme.cn"`) {
		t.Fatalf("remote-register outbound endpoint missing:\n%s", body)
	}
	body, err = NewFullProvider(nil, nil, nil, fakeOutboundProvider{err: store.ErrOutboundRouteNotFound}).Dialplan(context.Background(), map[string]string{
		"context":     OutboundDialplanContext,
		"domain":      "ssa.dialme.cn",
		"destination": "0000",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `data="cc_direction=outbound"`) ||
		!strings.Contains(string(body), `data="UNALLOCATED_NUMBER"`) {
		t.Fatalf("unallocated outbound dialplan missing direction/hangup:\n%s", body)
	}
}

func TestStaticProviderConfigurationGateways(t *testing.T) {
	provider := NewFullProvider(nil, nil, fakeTrunkProvider{gateways: []store.Trunk{
		{
			Domain:      "ssa.dialme.cn",
			Name:        "peer-a",
			TrunkMode:   store.TrunkModePeer,
			GatewayName: "cc_peer-a",
			Proxy:       "192.0.2.10:5060",
			Enabled:     true,
		},
		{
			Domain:        "ssa.dialme.cn",
			Name:          "register-a",
			TrunkMode:     store.TrunkModeRegister,
			GatewayName:   "cc_register-a",
			Proxy:         "sip.example.com:5060",
			Username:      "user",
			Password:      "pass",
			FromDomain:    "example.com",
			ExpireSeconds: 600,
			RetrySeconds:  30,
			Enabled:       true,
		},
	}}, nil)
	body, err := provider.Configuration(context.Background(), "sofia.conf")
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	for _, fragment := range []string{
		`<configuration name="sofia.conf"`,
		`<gateway name="cc_peer-a">`,
		`<gateway name="cc_register-a">`,
		`<param name="register" value="true"/>`,
		`<param name="username" value="user"/>`,
	} {
		if !strings.Contains(xml, fragment) {
			t.Fatalf("configuration missing %q:\n%s", fragment, xml)
		}
	}
}

type fakeInboundRoutesWithActive struct {
	fakeInboundRoutes
	active int
}

func (f fakeInboundRoutesWithActive) ResolveFlowActive(context.Context, string, string) (int, bool) {
	return f.active, f.active > 0
}

func TestStaticProviderResolvesActiveFlowVersion(t *testing.T) {
	t.Run("route version zero resolves active", func(t *testing.T) {
		provider := NewStaticProvider(fakeInboundRoutesWithActive{
			fakeInboundRoutes: fakeInboundRoutes{flowID: "support", version: 0, found: true},
			active:            4,
		})
		body, err := provider.Dialplan(context.Background(), map[string]string{
			"context": DefaultDialplanContext, "domain": "ssa.dialme.cn", "destination": "9999",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `data="cc_flow_version=4"`) {
			t.Fatalf("dialplan did not pin active version: %s", body)
		}
	})
	t.Run("missing route resolves default active", func(t *testing.T) {
		provider := NewStaticProvider(fakeInboundRoutesWithActive{
			fakeInboundRoutes: fakeInboundRoutes{found: false},
			active:            3,
		})
		body, err := provider.Dialplan(context.Background(), map[string]string{
			"context": DefaultDialplanContext, "domain": "ssa.dialme.cn", "destination": "9999",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `data="cc_flow_id=default"`) ||
			!strings.Contains(string(body), `data="cc_flow_version=3"`) {
			t.Fatalf("dialplan did not resolve default active version: %s", body)
		}
	})
	t.Run("pinned route version wins", func(t *testing.T) {
		provider := NewStaticProvider(fakeInboundRoutesWithActive{
			fakeInboundRoutes: fakeInboundRoutes{flowID: "support", version: 2, found: true},
			active:            9,
		})
		body, err := provider.Dialplan(context.Background(), map[string]string{
			"context": DefaultDialplanContext, "domain": "ssa.dialme.cn", "destination": "9999",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `data="cc_flow_version=2"`) {
			t.Fatalf("pinned version was replaced: %s", body)
		}
	})
}
