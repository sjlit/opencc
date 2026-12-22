package fsxml

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"strings"
)

const maxFormBytes = 1 << 20

type Options struct {
	Enabled      bool
	AllowAll     bool
	AllowedCIDRs []string
	// DialplanGate, when non-nil, rejects new managed dialplan executions while
	// it returns false. Existing channels are cleaned by node recovery; this
	// gate prevents new calls from entering opencc during that window.
	DialplanGate func() bool
}

type configurationProvider interface {
	Configuration(ctx context.Context, name string) ([]byte, error)
}

type Handler struct {
	logger       *slog.Logger
	provider     Provider
	enabled      bool
	allowAll     bool
	restrict     bool
	allowed      []*net.IPNet
	dialplanGate func() bool
}

func New(logger *slog.Logger, provider Provider, opts Options) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	h := &Handler{
		logger:       logger,
		provider:     provider,
		enabled:      opts.Enabled,
		allowAll:     opts.AllowAll,
		dialplanGate: opts.DialplanGate,
	}
	for _, raw := range opts.AllowedCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		h.restrict = true
		_, network, err := net.ParseCIDR(raw)
		if err != nil {
			logger.Warn("invalid fsxml allowed cidr", "cidr", raw, "error", err)
			continue
		}
		h.allowed = append(h.allowed, network)
	}
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !h.enabled {
		http.Error(w, "fsxml is disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.allowedSource(r) {
		h.logger.Warn("fsxml request denied", "remote", r.RemoteAddr)
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}

	section := strings.TrimSpace(r.FormValue("section"))
	domain, domainSource := requestDomain(r)
	destination := requestDestination(r)
	user := strings.TrimSpace(r.FormValue("user"))

	h.logger.Debug("fs xml request", "section", section, "domain", domain, "domain_source", domainSource,
		"destination", destination, "user", user, "key_name", r.FormValue("key_name"))

	switch section {
	case "directory":
		if h.provider == nil {
			http.Error(w, "directory provider is not configured", http.StatusServiceUnavailable)
			return
		}
		body, err := h.provider.Directory(r.Context(), domain, user)
		if err != nil {
			h.logger.Warn("fsxml directory failed", "domain", domain, "user", user, "error", err)
			http.Error(w, "directory lookup failed", http.StatusBadGateway)
			return
		}
		writeXML(w, body)
	case "dialplan":
		if h.provider == nil {
			http.Error(w, "dialplan provider is not configured", http.StatusServiceUnavailable)
			return
		}
		contextName := strings.TrimSpace(r.FormValue("Hunt-Context"))
		if h.dialplanGate != nil && !h.dialplanGate() && isManagedContext(contextName) {
			writeXML(w, []byte(recoveringDialplan(contextName)))
			return
		}
		params := map[string]string{
			"domain":        domain,
			"destination":   destination,
			"user":          user,
			"context":       contextName,
			"section":       section,
			"caller_number": firstFormValue(r, "Caller-Caller-ID-Number", "variable_effective_caller_id_number"),
			"caller_name":   firstFormValue(r, "Caller-Caller-ID-Name", "variable_effective_caller_id_name"),
		}
		body, err := h.provider.Dialplan(r.Context(), params)
		if err != nil {
			h.logger.Warn("fsxml dialplan failed", "domain", domain, "error", err)
			http.Error(w, "dialplan lookup failed", http.StatusBadGateway)
			return
		}
		writeXML(w, body)
	case "configuration":
		configProvider, ok := h.provider.(configurationProvider)
		if !ok {
			writeXML(w, []byte(emptyXML))
			return
		}
		name := strings.TrimSpace(r.FormValue("key_value"))
		if name == "" {
			name = strings.TrimSpace(r.FormValue("key_name"))
		}
		body, err := configProvider.Configuration(r.Context(), name)
		if err != nil {
			h.logger.Warn("fsxml configuration failed", "name", name, "error", err)
			http.Error(w, "configuration lookup failed", http.StatusBadGateway)
			return
		}
		writeXML(w, body)
	default:
		writeXML(w, []byte(emptyXML))
	}
}

// requestDomain returns the business domain for an xml_curl request. The
// dialplan binding does not send a "domain" form field; FreeSWITCH exposes it
// as channel variables instead. Prefer the same variables as the telephony
// event path so the dialplan and Call owner agree.
func requestDomain(r *http.Request) (string, string) {
	for _, key := range []string{
		"variable_cc_transfer_domain",
		"variable_cc_domain",
		"variable_domain_name",
		"variable_requested_domain_name",
		"variable_sip_to_host",
		"domain",
		"key_value",
	} {
		if value := strings.TrimSpace(r.FormValue(key)); value != "" {
			return value, key
		}
	}
	return "default", "default"
}

func requestDestination(r *http.Request) string {
	for _, key := range []string{
		"Caller-Destination-Number",
		"Hunt-Destination-Number",
		"variable_destination_number",
		"destination_number",
	} {
		if value := strings.TrimSpace(r.FormValue(key)); value != "" {
			return value
		}
	}
	return ""
}

func (h *Handler) allowedSource(r *http.Request) bool {
	if h.allowAll {
		return true
	}
	if !h.restrict {
		// Deny by default when enabled without an explicit allow_all.
		return false
	}
	if len(h.allowed) == 0 {
		// Allowed CIDRs were configured but none were valid. Deny by default
		// instead of silently turning a typo into "allow everyone".
		return false
	}
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	for _, network := range h.allowed {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}

func writeXML(w http.ResponseWriter, body []byte) {
	w.Header().Set("Content-Type", `text/xml; charset="utf-8"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

const emptyXML = `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml"></document>`

func isManagedContext(contextName string) bool {
	switch contextName {
	case DefaultDialplanContext, OutboundDialplanContext:
		return true
	default:
		return false
	}
}

func recoveringDialplan(contextName string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>
<document type="freeswitch/xml">
  <section name="dialplan">
    <context name="` + contextName + `">
      <extension name="opencc_recovering">
        <condition field="destination_number" expression="^.*$">
          <action application="hangup" data="NORMAL_CLEARING"/>
        </condition>
      </extension>
    </context>
  </section>
</document>`
}

func firstFormValue(r *http.Request, keys ...string) string {
	for _, key := range keys {
		if value := strings.TrimSpace(r.FormValue(key)); value != "" {
			return value
		}
	}
	return ""
}
