package domain

import (
	"errors"
	"slices"
	"strings"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
	"github.com/sjlit/opencc/internal/esl"
)

var (
	// ErrCrossNodeTransfer is returned when a transfer target resolves to a
	// different FreeSWITCH node than the call. opencc currently keeps a Call
	// node-local and does not hand calls over between nodes.
	ErrCrossNodeTransfer = errors.New("cross-node transfer is not supported")
	// ErrCrossDomainTransfer is returned when a transfer target belongs to a
	// different tenant domain than the call.
	ErrCrossDomainTransfer = errors.New("cross-domain transfer is not allowed")
	// ErrDomainNotConfigured is returned when a domain is not served by any
	// configured node.
	ErrDomainNotConfigured = errors.New("domain is not configured")
	// ErrNodeAmbiguous is returned when a domain spans multiple connected
	// nodes and the caller did not specify one.
	ErrNodeAmbiguous = errors.New("multiple nodes are available; specify node")
)

// DefaultDomain is used when an event or API request does not carry a domain.
const DefaultDomain = tenantdomain.Default

// NormalizeDomain lower-cases and trims a domain. SIP domains are
// case-insensitive, and the domain is used as a state key.
func NormalizeDomain(raw string) string {
	return tenantdomain.Normalize(raw)
}

// DomainFromEvent returns the domain carried by a FreeSWITCH event. A
// transfer target domain wins over the inherited cc_domain because the target
// leg may still carry the source call's exported domain. The SIP domain
// variables are a fallback for dialplans that have not been updated yet.
func DomainFromEvent(event *esl.Event, fallback string) string {
	if event != nil {
		if domain := NormalizeDomain(event.Getter(
			"variable_cc_transfer_domain",
			"variable_cc_domain",
			"variable_domain_name",
			"Variable-domain_name",
			"Variable-sip_to_host",
		)); domain != "" {
			return domain
		}
	}
	return NormalizeDomain(fallback)
}

// BaseDomainFromEvent ignores transfer-specific variables. It is used for the
// owner domain of a Call so a transfer does not rewrite the owner.
func BaseDomainFromEvent(event *esl.Event, fallback string) string {
	if event != nil {
		if domain := NormalizeDomain(event.Getter(
			"variable_cc_domain",
			"variable_domain_name",
			"Variable-domain_name",
			"Variable-sip_to_host",
		)); domain != "" {
			return domain
		}
	}
	return NormalizeDomain(fallback)
}

// DomainRoute maps one domain to the nodes that may serve calls for it.
type DomainRoute struct {
	Name  string
	Nodes []string
}

// DomainRouter answers which nodes may serve a domain. An empty route list
// means single-domain mode: every node is allowed for any domain.
type DomainRouter struct {
	defaultDomain string
	strict        bool
	all           []string
	nodes         map[string]map[string]struct{}
}

func NewDomainRouter(defaultDomain string, routes []DomainRoute, allNodes []string) *DomainRouter {
	defaultDomain = NormalizeDomain(defaultDomain)
	if defaultDomain == "" {
		defaultDomain = DefaultDomain
	}
	all := make([]string, 0, len(allNodes))
	allSet := make(map[string]struct{}, len(allNodes))
	for _, name := range allNodes {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		all = append(all, name)
		allSet[name] = struct{}{}
	}
	r := &DomainRouter{
		defaultDomain: defaultDomain,
		strict:        len(routes) > 0,
		all:           all,
		nodes:         make(map[string]map[string]struct{}, len(routes)),
	}
	for _, route := range routes {
		domain := NormalizeDomain(route.Name)
		if domain == "" {
			continue
		}
		set := make(map[string]struct{}, len(route.Nodes))
		for _, name := range route.Nodes {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			if _, ok := allSet[name]; !ok {
				continue
			}
			set[name] = struct{}{}
		}
		if len(set) == 0 {
			if len(route.Nodes) == 0 {
				set = allSet
			} else {
				set = make(map[string]struct{})
			}
		}
		r.nodes[domain] = set
	}
	return r
}

func (r *DomainRouter) DefaultDomain() string {
	if r == nil || r.defaultDomain == "" {
		return DefaultDomain
	}
	return r.defaultDomain
}

func (r *DomainRouter) Strict() bool {
	return r != nil && r.strict
}

// Nodes returns the nodes that can serve the domain. The bool is false for an
// unknown domain in strict multi-domain mode.
func (r *DomainRouter) Nodes(domain string) ([]string, bool) {
	if r == nil {
		return nil, true
	}
	domain = NormalizeDomain(domain)
	if domain == "" {
		domain = r.DefaultDomain()
	}
	if !r.strict {
		return append([]string(nil), r.all...), true
	}
	set, ok := r.nodes[domain]
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	return out, true
}

// Allowed reports whether the domain may be served by node. Unknown domains
// are allowed in single-domain mode and rejected in multi-domain mode.
func (r *DomainRouter) Allowed(domain, node string) bool {
	node = strings.TrimSpace(node)
	if node == "" {
		return false
	}
	if r == nil || !r.strict {
		return true
	}
	domain = NormalizeDomain(domain)
	if domain == "" {
		domain = r.DefaultDomain()
	}
	nodes, ok := r.Nodes(domain)
	if !ok {
		return false
	}
	if len(nodes) == 0 {
		return false
	}
	return slices.Contains(nodes, node)
}
