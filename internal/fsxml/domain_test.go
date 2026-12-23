package fsxml

import (
	"context"
	"strings"
	"testing"
)

type fakeDomainRoutes struct {
	fakeInboundRoutes
	known bool
}

func (f fakeDomainRoutes) DomainExists(context.Context, string) (bool, error) {
	return f.known, nil
}

func TestStaticProviderRejectsUnknownDomain(t *testing.T) {
	provider := NewStaticProvider(fakeDomainRoutes{known: false})
	body, err := provider.Dialplan(context.Background(), map[string]string{
		"context": DefaultDialplanContext,
		"domain":  "unknown.example.com",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `application="hangup"`) ||
		strings.Contains(string(body), `application="park"`) {
		t.Fatalf("unknown domain should be hung up explicitly: %s", body)
	}
	body, err = provider.Directory(context.Background(), "unknown.example.com", "1001")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), `<section name="directory">`) {
		t.Fatalf("unknown domain must not serve directory users: %s", body)
	}
}
