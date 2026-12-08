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
