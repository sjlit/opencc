package edge

import "testing"

func TestUserEndpointLocalMode(t *testing.T) {
	var cfg Config
	endpoint, vars := cfg.UserEndpoint("example.com", "1001")
	if endpoint != "user/1001@example.com" {
		t.Fatalf("endpoint = %q", endpoint)
	}
	if len(vars) != 0 {
		t.Fatalf("unexpected vars: %v", vars)
	}
}

func TestUserEndpointGateway(t *testing.T) {
	cfg := Config{
		Gateway: "edge",
		Headers: HeaderNames{
			Domain:       "X-Tenant",
			CallID:       "X-Call",
			DeviceNumber: "X-Ext",
		},
	}
	endpoint, vars := cfg.UserEndpoint("example.com", "1001")
	if endpoint != "sofia/gateway/edge/1001" {
		t.Fatalf("endpoint = %q", endpoint)
	}
	if vars["sip_invite_domain"] != "example.com" {
		t.Fatalf("invite domain = %q", vars["sip_invite_domain"])
	}
	if vars["sip_h_X-Tenant"] != "example.com" || vars["sip_h_X-Ext"] != "1001" {
		t.Fatalf("headers = %v", vars)
	}
	cfg.ApplyCallID(vars, "call-1")
	if vars["sip_h_X-Call"] != "call-1" {
		t.Fatalf("call id header = %q", vars["sip_h_X-Call"])
	}
}

func TestUserEndpointAddress(t *testing.T) {
	cfg := Config{Address: "kamailio.example.com:5060"}
	endpoint, vars := cfg.UserEndpoint("example.com", "1001")
	if endpoint != "sofia/internal/sip:1001@kamailio.example.com:5060" {
		t.Fatalf("endpoint = %q", endpoint)
	}
	if vars["sip_h_X-CC-Domain"] != "example.com" || vars["sip_h_X-CC-Device-Number"] != "1001" {
		t.Fatalf("headers = %v", vars)
	}
}

func TestUserEndpointInviteDomainOverride(t *testing.T) {
	cfg := Config{Gateway: "edge", InviteDomain: "invite.example.com"}
	_, vars := cfg.UserEndpoint("tenant.example.com", "1001")
	if vars["sip_invite_domain"] != "invite.example.com" {
		t.Fatalf("invite domain = %q", vars["sip_invite_domain"])
	}
	if vars["sip_h_X-CC-Domain"] != "tenant.example.com" {
		t.Fatalf("tenant header = %q", vars["sip_h_X-CC-Domain"])
	}
}
