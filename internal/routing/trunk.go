package routing

import (
	"fmt"
	"regexp"
	"strings"

	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

var (
	trunkNamePattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	trunkProfilePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	trunkTransport      = regexp.MustCompile(`^(udp|tcp|tls)$`)
)

// NormalizeTrunk applies defaults, validates values and normalizes a trunk.
func NormalizeTrunk(trunk *Trunk) error {
	if trunk == nil {
		return fmt.Errorf("%w: nil trunk", ErrTrunkInvalid)
	}
	trunk.Domain = tenantdomain.Normalize(trunk.Domain)
	trunk.Name = strings.TrimSpace(trunk.Name)
	trunk.TrunkMode = TrunkMode(strings.ToLower(strings.TrimSpace(string(trunk.TrunkMode))))
	trunk.Profile = strings.TrimSpace(trunk.Profile)
	if trunk.Profile == "" {
		trunk.Profile = "default"
	}
	trunk.GatewayName = strings.TrimSpace(trunk.GatewayName)
	trunk.Proxy = strings.TrimSpace(trunk.Proxy)
	trunk.Transport = strings.ToLower(strings.TrimSpace(trunk.Transport))
	if trunk.Transport == "" {
		trunk.Transport = "udp"
	}
	trunk.Username = strings.TrimSpace(trunk.Username)
	trunk.FromDomain = strings.TrimSpace(trunk.FromDomain)
	trunk.FromUser = strings.TrimSpace(trunk.FromUser)
	trunk.RegisterUser = strings.TrimSpace(trunk.RegisterUser)
	trunk.CallerIDName = strings.TrimSpace(trunk.CallerIDName)
	trunk.CallerIDNumber = strings.TrimSpace(trunk.CallerIDNumber)
	trunk.CodecPrefs = strings.TrimSpace(trunk.CodecPrefs)

	if !trunkNamePattern.MatchString(trunk.Name) {
		return fmt.Errorf("%w: invalid trunk name", ErrTrunkInvalid)
	}
	if !trunkProfilePattern.MatchString(trunk.Profile) {
		return fmt.Errorf("%w: invalid profile", ErrTrunkInvalid)
	}
	if trunk.Profile != "default" {
		return fmt.Errorf("%w: only the default sofia profile is supported", ErrTrunkInvalid)
	}
	if !trunkTransport.MatchString(trunk.Transport) {
		return fmt.Errorf("%w: transport must be udp/tcp/tls", ErrTrunkInvalid)
	}
	if trunk.ExpireSeconds < 0 || trunk.ExpireSeconds > 86400 {
		return fmt.Errorf("%w: expire_seconds out of range", ErrTrunkInvalid)
	}
	if trunk.RetrySeconds < 0 || trunk.RetrySeconds > 3600 {
		return fmt.Errorf("%w: retry_seconds out of range", ErrTrunkInvalid)
	}
	switch trunk.TrunkMode {
	case TrunkModePeer:
		if err := normalizeGatewayFields(trunk); err != nil {
			return err
		}
		if trunk.Username != "" || trunk.Password != "" {
			return fmt.Errorf("%w: peer trunks must not set username/password", ErrTrunkInvalid)
		}
		if trunk.RegisterUser != "" || trunk.RegisterPassword != "" {
			return fmt.Errorf("%w: peer trunks must not set register_user", ErrTrunkInvalid)
		}
	case TrunkModeRegister:
		if err := normalizeGatewayFields(trunk); err != nil {
			return err
		}
		if trunk.Username == "" || trunk.Password == "" {
			return fmt.Errorf("%w: register trunks require username/password", ErrTrunkInvalid)
		}
		if trunk.RegisterUser != "" || trunk.RegisterPassword != "" {
			return fmt.Errorf("%w: register trunks must not set register_user", ErrTrunkInvalid)
		}
		if trunk.ExpireSeconds == 0 {
			trunk.ExpireSeconds = 3600
		}
		if trunk.RetrySeconds == 0 {
			trunk.RetrySeconds = 30
		}
	case TrunkModeRemoteRegister:
		if trunk.RegisterUser == "" || trunk.RegisterPassword == "" {
			return fmt.Errorf("%w: remote-register trunks require register_user/password", ErrTrunkInvalid)
		}
		if trunk.GatewayName != "" || trunk.Proxy != "" || trunk.Username != "" || trunk.Password != "" {
			return fmt.Errorf("%w: remote-register trunks must not set gateway/proxy/username", ErrTrunkInvalid)
		}
	default:
		return fmt.Errorf("%w: mode must be peer/register/remote-register", ErrTrunkInvalid)
	}
	return nil
}

func normalizeGatewayFields(trunk *Trunk) error {
	if trunk.Proxy == "" {
		return fmt.Errorf("%w: proxy is required", ErrTrunkInvalid)
	}
	if trunk.GatewayName == "" {
		trunk.GatewayName = gatewayNameFor(trunk.Domain, trunk.Name)
	}
	if len(trunk.GatewayName) > 64 {
		return fmt.Errorf("%w: gateway_name is too long", ErrTrunkInvalid)
	}
	return nil
}

func gatewayNameFor(domain, name string) string {
	raw := "cc_" + domain + "_" + name
	var b strings.Builder
	for _, r := range raw {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}
