package fsxml

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/sjlit/opencc/internal/routing"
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
		"domain":      "test.local",
		"destination": "9999",
	})
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	for _, fragment := range []string{
		`data="cc_domain=test.local"`,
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
		"domain":      "test.local",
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
	devices map[string]routing.Device
	list    []routing.Device
	err     error
}

func (f fakeDeviceProvider) GetDevice(_ context.Context, domain, extension string) (*routing.Device, error) {
	if f.err != nil {
		return nil, f.err
	}
	device, ok := f.devices[domain+"/"+extension]
	if !ok {
		return nil, routing.ErrDeviceNotFound
	}
	return &device, nil
}

func (f fakeDeviceProvider) ListDevices(context.Context, string) ([]routing.Device, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func TestStaticProviderDynamicDirectory(t *testing.T) {
	provider := NewProvider(nil, fakeDeviceProvider{
		devices: map[string]routing.Device{
			"test.local/15626585645": {
				Domain:         "test.local",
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
	body, err := provider.Directory(context.Background(), "test.local", "15626585645")
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, fragment := range []string{
		`<section name="directory">`,
		`<domain name="test.local" alias="true">`,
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
		devices: map[string]routing.Device{
			"test.local/1001": {Domain: "test.local", Number: "1001", Password: "x", Enabled: true},
		},
	})
	body, err := configured.Directory(context.Background(), "test.local", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `section name="result"`) ||
		!strings.Contains(string(body), `status="user not found"`) {
		t.Fatalf("unexpected not-found directory: %s", body)
	}

	disabled := NewProvider(nil, fakeDeviceProvider{
		devices: map[string]routing.Device{
			"test.local/1001": {Domain: "test.local", Number: "1001", Password: "x", Enabled: false},
		},
	})
	body, err = disabled.Directory(context.Background(), "test.local", "1001")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `status="user not found"`) {
		t.Fatalf("disabled device should be not found: %s", body)
	}
}

func TestStaticProviderDynamicDirectoryEmptyDoesNotFallBack(t *testing.T) {
	provider := NewProvider(nil, fakeDeviceProvider{})
	body, err := provider.Directory(context.Background(), "test.local", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `section name="result"`) ||
		!strings.Contains(string(body), `status="user not found"`) {
		t.Fatalf("missing user in empty domain must be not found: %s", body)
	}
	if strings.Contains(string(body), `section name="directory"`) {
		t.Fatalf("missing user must not return a directory section: %s", body)
	}

	body, err = provider.Directory(context.Background(), "test.local", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `section name="directory"`) ||
		!strings.Contains(string(body), `<domain name="test.local"`) {
		t.Fatalf("empty domain must return an explicit empty directory: %s", body)
	}
	if strings.Contains(string(body), `<user id=`) {
		t.Fatalf("empty domain must not contain users: %s", body)
	}
}

func TestStaticProviderDynamicDirectoryListsEnabled(t *testing.T) {
	provider := NewProvider(nil, fakeDeviceProvider{
		list: []routing.Device{
			{Domain: "test.local", Number: "1001", Password: "a", Enabled: true},
			{Domain: "test.local", Number: "1002", Password: "b", Enabled: false},
		},
	})
	body, err := provider.Directory(context.Background(), "test.local", "")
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
	if _, err := provider.Directory(context.Background(), "test.local", "1001"); !errors.Is(err, sentinel) {
		t.Fatalf("expected provider error, got %v", err)
	}
}

type fakeTrunkProvider struct {
	remote   map[string]routing.Trunk
	list     []routing.Trunk
	gateways []routing.Trunk
	err      error
}

func (f fakeTrunkProvider) GetRemoteRegister(_ context.Context, domain, user string) (*routing.Trunk, error) {
	if f.err != nil {
		return nil, f.err
	}
	trunk, ok := f.remote[domain+"/"+user]
	if !ok {
		return nil, routing.ErrTrunkNotFound
	}
	return &trunk, nil
}

func (f fakeTrunkProvider) ListRemoteRegisters(context.Context, string) ([]routing.Trunk, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.list, nil
}

func (f fakeTrunkProvider) ListGateways(context.Context) ([]routing.Trunk, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.gateways, nil
}

type fakeOutboundProvider struct {
	route *routing.OutboundRoute
	trunk *routing.Trunk
	err   error
}

func (f fakeOutboundProvider) LookupOutbound(context.Context, string, string) (*routing.OutboundRoute, *routing.Trunk, error) {
	return f.route, f.trunk, f.err
}

func TestStaticProviderDirectoryIncludesRemoteRegisterTrunks(t *testing.T) {
	trunks := fakeTrunkProvider{
		list: []routing.Trunk{{
			Domain:           "test.local",
			Name:             "remote-a",
			TrunkMode:        routing.TrunkModeRemoteRegister,
			RegisterUser:     "gw100",
			RegisterPassword: "pwd100",
			Enabled:          true,
		}},
		remote: map[string]routing.Trunk{
			"test.local/gw100": {
				Domain:           "test.local",
				Name:             "remote-a",
				TrunkMode:        routing.TrunkModeRemoteRegister,
				RegisterUser:     "gw100",
				RegisterPassword: "pwd100",
				Enabled:          true,
			},
		},
	}
	provider := NewFullProvider(nil, fakeDeviceProvider{}, trunks, nil)
	body, err := provider.Directory(context.Background(), "test.local", "gw100")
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
	route := &routing.OutboundRoute{
		Domain:       "test.local",
		Name:         "nine",
		MatchPrefix:  "9",
		StripDigits:  1,
		Prepend:      "0",
		TrunkName:    "peer-a",
		CallerIDMode: "trunk",
		Enabled:      true,
	}
	trunk := &routing.Trunk{
		Domain:      "test.local",
		Name:        "peer-a",
		TrunkMode:   routing.TrunkModePeer,
		GatewayName: "cc_peer-a",
		Enabled:     true,
	}
	provider := NewFullProvider(nil, nil, nil, fakeOutboundProvider{route: route, trunk: trunk})
	body, err := provider.Dialplan(context.Background(), map[string]string{
		"context":       OutboundDialplanContext,
		"domain":        "test.local",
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

	trunk.TrunkMode = routing.TrunkModeRemoteRegister
	trunk.GatewayName = ""
	trunk.RegisterUser = "gw100"
	body, err = provider.Dialplan(context.Background(), map[string]string{
		"context":     OutboundDialplanContext,
		"domain":      "test.local",
		"destination": "90123",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `data="user/gw100@test.local"`) {
		t.Fatalf("remote-register outbound endpoint missing:\n%s", body)
	}
	body, err = NewFullProvider(nil, nil, nil, fakeOutboundProvider{err: routing.ErrOutboundRouteNotFound}).Dialplan(context.Background(), map[string]string{
		"context":     OutboundDialplanContext,
		"domain":      "test.local",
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
	provider := NewFullProvider(nil, nil, fakeTrunkProvider{gateways: []routing.Trunk{
		{
			Domain:      "test.local",
			Name:        "peer-a",
			TrunkMode:   routing.TrunkModePeer,
			GatewayName: "cc_peer-a",
			Proxy:       "192.0.2.10:5060",
			Enabled:     true,
		},
		{
			Domain:        "test.local",
			Name:          "register-a",
			TrunkMode:     routing.TrunkModeRegister,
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

func TestSofiaProfileAllowsMultipleDomains(t *testing.T) {
	provider := NewStaticProvider()
	body, err := provider.Configuration(context.Background(), "sofia.conf")
	if err != nil {
		t.Fatal(err)
	}
	xml := string(body)
	if !strings.Contains(xml, `<domain name="all" alias="true" parse="false"/>`) {
		t.Fatalf("sofia profile does not accept all domains:\n%s", xml)
	}
	for _, line := range strings.Split(xml, "\n") {
		trimmed := strings.TrimSpace(line)
		for _, name := range []string{
			"force-register-domain",
			"force-subscription-domain",
			"force-register-db-domain",
		} {
			if strings.HasPrefix(trimmed, `<param name="`+name+`"`) {
				t.Fatalf("sofia profile pins all traffic to one domain via %s", name)
			}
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
			"context": DefaultDialplanContext, "domain": "test.local", "destination": "9999",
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
			"context": DefaultDialplanContext, "domain": "test.local", "destination": "9999",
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
			"context": DefaultDialplanContext, "domain": "test.local", "destination": "9999",
		})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(body), `data="cc_flow_version=2"`) {
			t.Fatalf("pinned version was replaced: %s", body)
		}
	})
}
