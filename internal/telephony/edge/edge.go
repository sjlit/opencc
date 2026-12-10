// Package edge describes how FreeSWITCH reaches endpoints that register
// through an external SIP edge such as Kamailio. In the default local mode it
// returns the historical user/<extension>@<domain> endpoint.
package edge

import "strings"

const (
	defaultDomainHeader    = "X-CC-Domain"
	defaultCallUUIDHeader  = "X-CC-Call-UUID"
	defaultExtensionHeader = "X-CC-Extension"
)

// HeaderNames configures the SIP headers used to carry opencc call metadata
// across the edge.
type HeaderNames struct {
	Domain    string
	CallUUID  string
	Extension string
}

// Config is the runtime view of telephony.edge.
type Config struct {
	Gateway      string
	Address      string
	InviteDomain string
	Headers      HeaderNames
}

// Enabled reports whether FreeSWITCH should send calls through an edge.
func (c Config) Enabled() bool {
	return strings.TrimSpace(c.Gateway) != "" || strings.TrimSpace(c.Address) != ""
}

// UserEndpoint returns the originate endpoint for one extension plus the
// edge-specific channel variables. In local mode it preserves the existing
// user/<extension>@<domain> behavior.
func (c Config) UserEndpoint(domain, extension string) (string, map[string]string) {
	domain = strings.TrimSpace(domain)
	extension = strings.TrimSpace(extension)
	if !c.Enabled() {
		return "user/" + extension + "@" + domain, nil
	}

	endpoint := ""
	if gateway := strings.TrimSpace(c.Gateway); gateway != "" {
		endpoint = "sofia/gateway/" + gateway + "/" + extension
	} else {
		endpoint = "sofia/internal/sip:" + extension + "@" + strings.TrimSpace(c.Address)
	}

	headers := c.normalizedHeaders()
	inviteDomain := strings.TrimSpace(c.InviteDomain)
	if inviteDomain == "" {
		inviteDomain = domain
	}
	vars := map[string]string{
		"sip_invite_domain":          inviteDomain,
		"sip_h_" + headers.Domain:    domain,
		"sip_h_" + headers.Extension: extension,
	}
	return endpoint, vars
}

// ApplyCallUUID adds the configured call UUID header when edge routing is
// active. Callers use it after the endpoint variables have been merged.
func (c Config) ApplyCallUUID(vars map[string]string, callID string) {
	if !c.Enabled() || strings.TrimSpace(callID) == "" || vars == nil {
		return
	}
	headers := c.normalizedHeaders()
	vars["sip_h_"+headers.CallUUID] = callID
}

func (c Config) normalizedHeaders() HeaderNames {
	headers := c.Headers
	if strings.TrimSpace(headers.Domain) == "" {
		headers.Domain = defaultDomainHeader
	}
	if strings.TrimSpace(headers.CallUUID) == "" {
		headers.CallUUID = defaultCallUUIDHeader
	}
	if strings.TrimSpace(headers.Extension) == "" {
		headers.Extension = defaultExtensionHeader
	}
	return headers
}
