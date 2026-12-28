package routing

import (
	"fmt"
	"regexp"
	"strings"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

var (
	outboundPrefixPattern = regexp.MustCompile(`^[0-9+]{1,32}$`)
	outboundNamePattern   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// NormalizeOutboundRoute applies defaults, validates values and normalizes an
// outbound route.
func NormalizeOutboundRoute(route *OutboundRoute) error {
	if route == nil {
		return fmt.Errorf("%w: nil route", ErrOutboundRouteInvalid)
	}
	route.Domain = tenantdomain.Normalize(route.Domain)
	route.Name = strings.TrimSpace(route.Name)
	route.MatchPrefix = strings.TrimSpace(route.MatchPrefix)
	route.Prepend = strings.TrimSpace(route.Prepend)
	route.TrunkName = strings.TrimSpace(route.TrunkName)
	route.CallerIDMode = strings.ToLower(strings.TrimSpace(route.CallerIDMode))
	route.CallerIDNumber = strings.TrimSpace(route.CallerIDNumber)
	if route.CallerIDMode == "" {
		route.CallerIDMode = "trunk"
	}
	switch route.CallerIDMode {
	case "trunk", "device", "custom":
	default:
		return fmt.Errorf("%w: caller_id_mode must be trunk/device/custom", ErrOutboundRouteInvalid)
	}
	if !outboundNamePattern.MatchString(route.Name) {
		return fmt.Errorf("%w: invalid route name", ErrOutboundRouteInvalid)
	}
	if !outboundPrefixPattern.MatchString(route.MatchPrefix) {
		return fmt.Errorf("%w: match_prefix must be digits or +", ErrOutboundRouteInvalid)
	}
	if route.Priority < 0 || route.Priority > 1000 {
		return fmt.Errorf("%w: priority out of range", ErrOutboundRouteInvalid)
	}
	if route.StripDigits < 0 || route.StripDigits > len(route.MatchPrefix) {
		return fmt.Errorf("%w: strip_digits out of range", ErrOutboundRouteInvalid)
	}
	if route.Prepend != "" && !outboundPrefixPattern.MatchString(route.Prepend) {
		return fmt.Errorf("%w: prepend must be digits or +", ErrOutboundRouteInvalid)
	}
	if route.TrunkName == "" {
		return fmt.Errorf("%w: trunk_name is required", ErrOutboundRouteInvalid)
	}
	if route.CallerIDMode == "custom" && route.CallerIDNumber == "" {
		return fmt.Errorf("%w: caller_id_number is required for custom mode", ErrOutboundRouteInvalid)
	}
	return nil
}
