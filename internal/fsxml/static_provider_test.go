package fsxml

import (
	"context"
	"strings"
	"testing"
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
