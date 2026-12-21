package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	domainPattern      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,253}[a-z0-9])?$`)
	edgeGatewayPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	edgeHeaderPattern  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

func normalizeDomain(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

const defaultConfigPath = "configs/config.yaml"

type Duration struct {
	time.Duration
}

func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var s string
	if err := value.Decode(&s); err != nil {
		return err
	}
	s = strings.TrimSpace(s)
	if s == "" {
		d.Duration = 0
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", s, err)
	}
	d.Duration = v
	return nil
}

func (d Duration) MarshalYAML() (any, error) {
	return d.String(), nil
}

type HTTP struct {
	Addr              string   `yaml:"addr"`
	ReadTimeout       Duration `yaml:"read_timeout"`
	ReadHeaderTimeout Duration `yaml:"read_header_timeout"`
	WriteTimeout      Duration `yaml:"write_timeout"`
	IdleTimeout       Duration `yaml:"idle_timeout"`
	ShutdownTimeout   Duration `yaml:"shutdown_timeout"`
	// TrustedProxies lists reverse-proxy IPs or CIDRs. X-Forwarded-For is only
	// honored when the direct peer matches one of these entries.
	TrustedProxies []string `yaml:"trusted_proxies"`
}

type Log struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

type Database struct {
	Driver          string   `yaml:"driver"`
	DSN             string   `yaml:"dsn"`
	AutoMigrate     bool     `yaml:"auto_migrate"`
	MaxOpenConns    int      `yaml:"max_open_conns"`
	MaxIdleConns    int      `yaml:"max_idle_conns"`
	ConnMaxLifetime Duration `yaml:"conn_max_lifetime"`
}

type Node struct {
	Name     string `yaml:"name"`
	Addr     string `yaml:"addr"`
	Password string `yaml:"password"`
	Enabled  *bool  `yaml:"enabled"`
}

// IsEnabled defaults to true so existing configs without the field keep working.
func (n Node) IsEnabled() bool { return n.Enabled == nil || *n.Enabled }

type FreeSWITCH struct {
	EventBuffer      int             `yaml:"event_buffer"`
	WriterPool       int             `yaml:"writer_pool"`
	CommandTimeout   Duration        `yaml:"command_timeout"`
	HeartbeatTimeout Duration        `yaml:"heartbeat_timeout"`
	ReconnectMin     Duration        `yaml:"reconnect_min"`
	ReconnectMax     Duration        `yaml:"reconnect_max"`
	AllowNoNodes     bool            `yaml:"allow_no_nodes"`
	Reconnect        ReconnectConfig `yaml:"reconnect"`
	Nodes            []Node          `yaml:"nodes"`
}

const (
	// OrphanPolicyAlert only logs channels that were created while opencc was
	// disconnected and are not tracked by any local Call.
	OrphanPolicyAlert = "alert"
	// OrphanPolicyHangup actively hangs up those orphan channels.
	OrphanPolicyHangup = "hangup"
	// OrphanPolicyIgnore disables even the warning log.
	OrphanPolicyIgnore = "ignore"
)

// ReconnectConfig controls the cleanup performed after an ESL reader
// reconnects. An orphan channel is one that was created while opencc was
// disconnected and has no local Call/leg. The default is alert-only; call
// centers that prefer a clean node after a FreeSWITCH restart can set
// orphan_policy=hangup.
type ReconnectConfig struct {
	OrphanPolicy   string   `yaml:"orphan_policy"`
	OrphanLookback Duration `yaml:"orphan_lookback"`
	OrphanSettle   Duration `yaml:"orphan_settle"`
}

type Telephony struct {
	DefaultDomain      string   `yaml:"default_domain"`
	Domains            []Domain `yaml:"domains"`
	PrimaryHangupGrace Duration `yaml:"primary_hangup_grace"`
	MaxCallDuration    Duration `yaml:"max_call_duration"`
	ReconcileInterval  Duration `yaml:"reconcile_interval"`
	ReconcileGrace     Duration `yaml:"reconcile_grace"`
	// RequireRegistration controls whether ACD availability requires a live SIP
	// registration. When nil, registration is required (the safe default for a
	// call center); static-endpoint deployments can opt out.
	RequireRegistration *bool `yaml:"require_registration"`
	Edge                Edge  `yaml:"edge"`
}

type Domain struct {
	Name  string   `yaml:"name"`
	Nodes []string `yaml:"nodes"`
}

// Edge describes how FreeSWITCH reaches endpoints that register through an
// external SIP edge (for example Kamailio). When Gateway and Address are both
// empty, opencc keeps the original user/<device>@<domain> behavior.
type Edge struct {
	Gateway      string      `yaml:"gateway"`
	Address      string      `yaml:"address"`
	InviteDomain string      `yaml:"invite_domain"`
	PushToken    string      `yaml:"push_token"`
	AllowedCIDRs []string    `yaml:"allowed_cidrs"`
	Headers      EdgeHeaders `yaml:"headers"`
}

type EdgeHeaders struct {
	Domain       string `yaml:"domain"`
	CallID       string `yaml:"call_id"`
	DeviceNumber string `yaml:"device_number"`
}

// Enabled reports whether any edge integration is configured. It is evaluated
// after defaults are applied.
func (e Edge) Enabled() bool {
	return strings.TrimSpace(e.Gateway) != "" ||
		strings.TrimSpace(e.Address) != "" ||
		strings.TrimSpace(e.PushToken) != "" ||
		len(e.AllowedCIDRs) > 0
}

type Auth struct {
	JWT            JWT            `yaml:"jwt"`
	Bootstrap      Bootstrap      `yaml:"bootstrap"`
	LoginRateLimit LoginRateLimit `yaml:"login_rate_limit"`
	ConsoleCookie  ConsoleCookie  `yaml:"console_cookie"`
}

// ConsoleCookie controls the HttpOnly refresh cookie used by the embedded
// console. Secure is "auto", "true" or "false"; auto enables Secure when the
// request is TLS or arrives through a trusted proxy with X-Forwarded-Proto.
type ConsoleCookie struct {
	Secure         string   `yaml:"secure"`
	AllowedOrigins []string `yaml:"allowed_origins"`
}

// LoginRateLimit throttles credential endpoints. A zero per-minute value
// disables that dimension; burst is the bucket size.
type LoginRateLimit struct {
	PerIPPerMinute        int `yaml:"per_ip_per_minute"`
	PerUsernamePerMinute  int `yaml:"per_username_per_minute"`
	RefreshPerIPPerMinute int `yaml:"refresh_per_ip_per_minute"`
	Burst                 int `yaml:"burst"`
}

type JWT struct {
	Secret     string   `yaml:"secret"`
	Issuer     string   `yaml:"issuer"`
	Audience   string   `yaml:"audience"`
	AccessTTL  Duration `yaml:"access_ttl"`
	RefreshTTL Duration `yaml:"refresh_ttl"`
}

// Bootstrap creates the first administrator when the users table is empty.
// It is intentionally ignored once any user exists.
type Bootstrap struct {
	Domain              string `yaml:"domain"`
	Username            string `yaml:"username"`
	Password            string `yaml:"password"`
	DisplayName         string `yaml:"display_name"`
	PrimaryDeviceNumber string `yaml:"primary_device_number"`
}

type Debug struct {
	Enabled bool `yaml:"enabled"`
}

type FSXML struct {
	Enabled      bool     `yaml:"enabled"`
	AllowAll     bool     `yaml:"allow_all"`
	AllowedCIDRs []string `yaml:"allowed_cidrs"`
}

type CDR struct {
	StaleAfter      Duration `yaml:"stale_after"`
	JanitorInterval Duration `yaml:"janitor_interval"`
	// FlowRunRetention removes finished flow_runs/flow_run_steps older than
	// this duration. Zero disables flow run purging.
	FlowRunRetention Duration `yaml:"flow_run_retention"`
	// FlowRunPurgeInterval is how often the flow run purge runs.
	FlowRunPurgeInterval Duration `yaml:"flow_run_purge_interval"`
	// CallRetention removes CDR calls/legs/queue attempts/flow rows older
	// than this duration. Zero disables call-data purging.
	CallRetention Duration `yaml:"call_retention"`
	// CallPurgeInterval is how often call-data purge runs.
	CallPurgeInterval Duration `yaml:"call_purge_interval"`
	// PurgeBatchSize bounds rows removed per batch.
	PurgeBatchSize int       `yaml:"purge_batch_size"`
	Writer         CDRWriter `yaml:"writer"`
}

// Reports configures historical agent state collection and report queries.
type Reports struct {
	// Timezone is the IANA location used for report day/hour buckets. Empty
	// uses the server local timezone.
	Timezone string `yaml:"timezone"`
	// AgentStateRetention removes closed agent state intervals older than
	// this duration. Zero disables history purging.
	AgentStateRetention Duration `yaml:"agent_state_retention"`
	// AgentStatePurgeInterval is how often history purge runs.
	AgentStatePurgeInterval Duration `yaml:"agent_state_purge_interval"`
	// AgentStateSampleInterval is how often runtime agent states are sampled.
	AgentStateSampleInterval Duration `yaml:"agent_state_sample_interval"`
}

// CDRWriter bounds the asynchronous CDR writer. The zero value is replaced by
// the defaults in Validate.
type CDRWriter struct {
	QueueSize         int      `yaml:"queue_size"`
	BatchSize         int      `yaml:"batch_size"`
	FlushInterval     Duration `yaml:"flush_interval"`
	WriteTimeout      Duration `yaml:"write_timeout"`
	MaxPendingRecords int      `yaml:"max_pending_records"`
	MaxFlushRecords   int      `yaml:"max_flush_records"`
}

type Metrics struct {
	Enabled      bool     `yaml:"enabled"`
	AllowAll     bool     `yaml:"allow_all"`
	AllowedCIDRs []string `yaml:"allowed_cidrs"`
}

// Recording configures agent-conversation recording. The root must be visible
// to the API process; use a shared mount or object-storage uploader.
type Recording struct {
	Enabled bool   `yaml:"enabled"`
	Root    string `yaml:"root"`
	// Retention removes recording files and marks metadata purged after this
	// duration. Zero disables recording purging.
	Retention Duration `yaml:"retention"`
	// PurgeInterval is how often recording purge runs.
	PurgeInterval Duration `yaml:"purge_interval"`
}

type Config struct {
	HTTP       HTTP       `yaml:"http"`
	Log        Log        `yaml:"log"`
	Database   Database   `yaml:"database"`
	FreeSWITCH FreeSWITCH `yaml:"freeswitch"`
	Telephony  Telephony  `yaml:"telephony"`
	ACD        ACD        `yaml:"acd"`
	Auth       Auth       `yaml:"auth"`
	Debug      Debug      `yaml:"debug"`
	FSXML      FSXML      `yaml:"fsxml"`
	Metrics    Metrics    `yaml:"metrics"`
	CDR        CDR        `yaml:"cdr"`
	Recording  Recording  `yaml:"recording"`
	Reports    Reports    `yaml:"reports"`
}

// ACD bounds queue admission. Per-queue limits live in the queue definition;
// this section only holds cross-queue guardrails.
type ACD struct {
	// MaxWaitingCallsPerDomain is the total number of waiting callers allowed
	// across all queues in one domain. Zero disables the domain-level guard.
	MaxWaitingCallsPerDomain int `yaml:"max_waiting_calls_per_domain"`
}

func Default() *Config {
	return &Config{
		HTTP: HTTP{
			Addr:              ":32180",
			ReadTimeout:       Duration{15 * time.Second},
			ReadHeaderTimeout: Duration{5 * time.Second},
			WriteTimeout:      Duration{15 * time.Second},
			IdleTimeout:       Duration{60 * time.Second},
			ShutdownTimeout:   Duration{10 * time.Second},
		},
		Log: Log{
			Level:  "info",
			Format: "text",
		},
		Database: Database{
			Driver:          "mysql",
			AutoMigrate:     false,
			MaxOpenConns:    20,
			MaxIdleConns:    5,
			ConnMaxLifetime: Duration{30 * time.Minute},
		},
		FreeSWITCH: FreeSWITCH{
			EventBuffer:      4096,
			WriterPool:       4,
			CommandTimeout:   Duration{2 * time.Second},
			HeartbeatTimeout: Duration{60 * time.Second},
			ReconnectMin:     Duration{time.Second},
			ReconnectMax:     Duration{10 * time.Second},
			Reconnect: ReconnectConfig{
				OrphanPolicy:   OrphanPolicyAlert,
				OrphanLookback: Duration{5 * time.Second},
				OrphanSettle:   Duration{2 * time.Second},
			},
		},
		Telephony: Telephony{
			DefaultDomain:      "default",
			PrimaryHangupGrace: Duration{30 * time.Second},
			MaxCallDuration:    Duration{24 * time.Hour},
			ReconcileInterval:  Duration{30 * time.Second},
			ReconcileGrace:     Duration{30 * time.Second},
		},
		CDR: CDR{
			StaleAfter:           Duration{2 * time.Hour},
			JanitorInterval:      Duration{5 * time.Minute},
			FlowRunRetention:     Duration{7 * 24 * time.Hour},
			FlowRunPurgeInterval: Duration{time.Hour},
			CallPurgeInterval:    Duration{time.Hour},
			PurgeBatchSize:       1000,
			Writer: CDRWriter{
				QueueSize:         4096,
				BatchSize:         100,
				FlushInterval:     Duration{time.Second},
				WriteTimeout:      Duration{5 * time.Second},
				MaxPendingRecords: 50000,
				MaxFlushRecords:   500,
			},
		},
		Auth: Auth{
			JWT: JWT{
				Issuer:     "opencc",
				Audience:   "opencc-api",
				AccessTTL:  Duration{15 * time.Minute},
				RefreshTTL: Duration{7 * 24 * time.Hour},
			},
			LoginRateLimit: LoginRateLimit{
				PerIPPerMinute:        20,
				PerUsernamePerMinute:  5,
				RefreshPerIPPerMinute: 60,
				Burst:                 5,
			},
			ConsoleCookie: ConsoleCookie{Secure: "auto"},
		},
		FSXML: FSXML{
			Enabled: false,
		},
		Recording: Recording{
			PurgeInterval: Duration{time.Hour},
		},
		Reports: Reports{
			AgentStatePurgeInterval:  Duration{time.Hour},
			AgentStateSampleInterval: Duration{time.Second},
		},
	}
}

func Load(path string) (*Config, error) {
	if path == "" {
		path = os.Getenv("OPENCC_CONFIG")
	}
	if path == "" {
		path = defaultConfigPath
	}
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}

	cfg := Default()
	decoder := yaml.NewDecoder(bytes.NewReader(buf))
	decoder.KnownFields(true)
	if err = decoder.Decode(cfg); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}
	applyEnv(cfg)
	if err = cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func applyEnv(cfg *Config) {
	if v := os.Getenv("OPENCC_HTTP_ADDR"); v != "" {
		cfg.HTTP.Addr = v
	}
	if v := os.Getenv("OPENCC_DB_DRIVER"); v != "" {
		cfg.Database.Driver = v
	}
	if v := os.Getenv("OPENCC_DB_DSN"); v != "" {
		cfg.Database.DSN = v
	}
	if v := os.Getenv("OPENCC_JWT_SECRET"); v != "" {
		cfg.Auth.JWT.Secret = v
	}
	if v := os.Getenv("OPENCC_BOOTSTRAP_PASSWORD"); v != "" {
		cfg.Auth.Bootstrap.Password = v
	}
	if v := os.Getenv("OPENCC_LOG_LEVEL"); v != "" {
		cfg.Log.Level = v
	}
}

func (c *Config) Validate() error {
	if strings.TrimSpace(c.HTTP.Addr) == "" {
		return fmt.Errorf("http.addr is required")
	}
	if c.HTTP.ReadTimeout.Duration < 0 || c.HTTP.ReadHeaderTimeout.Duration < 0 ||
		c.HTTP.WriteTimeout.Duration < 0 || c.HTTP.IdleTimeout.Duration < 0 ||
		c.HTTP.ShutdownTimeout.Duration < 0 {
		return fmt.Errorf("http timeouts must not be negative")
	}
	for i, raw := range c.HTTP.TrustedProxies {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return fmt.Errorf("http.trusted_proxies[%d] must not be empty", i)
		}
		if _, _, err := net.ParseCIDR(raw); err != nil {
			if ip := net.ParseIP(raw); ip == nil {
				return fmt.Errorf("invalid http.trusted_proxies entry %q", raw)
			}
		}
		c.HTTP.TrustedProxies[i] = raw
	}
	switch strings.ToLower(strings.TrimSpace(c.Log.Level)) {
	case "", "debug", "info", "warn", "warning", "error":
	default:
		return fmt.Errorf("log.level must be one of debug/info/warn/error")
	}
	switch strings.ToLower(strings.TrimSpace(c.Log.Format)) {
	case "", "text", "json":
	default:
		return fmt.Errorf("log.format must be text or json")
	}
	if strings.TrimSpace(c.Database.Driver) == "" {
		return fmt.Errorf("database.driver is required")
	}
	switch driver := strings.ToLower(strings.TrimSpace(c.Database.Driver)); driver {
	case "mysql", "postgres", "postgresql":
		c.Database.Driver = driver
	default:
		return fmt.Errorf("database.driver must be mysql or postgres")
	}
	if strings.TrimSpace(c.Database.DSN) == "" {
		return fmt.Errorf("database.dsn is required")
	}
	c.Auth.JWT.Secret = strings.TrimSpace(c.Auth.JWT.Secret)
	if len(c.Auth.JWT.Secret) < 32 {
		return fmt.Errorf("auth.jwt.secret must be at least 32 bytes")
	}
	c.Auth.JWT.Issuer = strings.TrimSpace(c.Auth.JWT.Issuer)
	if c.Auth.JWT.Issuer == "" {
		c.Auth.JWT.Issuer = "opencc"
	}
	c.Auth.JWT.Audience = strings.TrimSpace(c.Auth.JWT.Audience)
	if c.Auth.JWT.Audience == "" {
		c.Auth.JWT.Audience = "opencc-api"
	}
	if c.Auth.JWT.AccessTTL.Duration <= 0 {
		c.Auth.JWT.AccessTTL = Duration{15 * time.Minute}
	}
	if c.Auth.JWT.RefreshTTL.Duration <= 0 {
		c.Auth.JWT.RefreshTTL = Duration{7 * 24 * time.Hour}
	}
	if c.Auth.JWT.RefreshTTL.Duration <= c.Auth.JWT.AccessTTL.Duration {
		return fmt.Errorf("auth.jwt.refresh_ttl must be greater than auth.jwt.access_ttl")
	}
	if c.Auth.LoginRateLimit.PerIPPerMinute < 0 ||
		c.Auth.LoginRateLimit.PerUsernamePerMinute < 0 ||
		c.Auth.LoginRateLimit.RefreshPerIPPerMinute < 0 {
		return fmt.Errorf("auth.login_rate_limit values must not be negative")
	}
	if c.Auth.LoginRateLimit.Burst <= 0 {
		c.Auth.LoginRateLimit.Burst = 5
	}
	if err := validateBootstrap(&c.Auth.Bootstrap); err != nil {
		return err
	}
	if c.Database.MaxOpenConns <= 0 {
		c.Database.MaxOpenConns = 20
	}
	if c.Database.MaxIdleConns < 0 {
		c.Database.MaxIdleConns = 0
	}
	if c.FreeSWITCH.EventBuffer <= 0 {
		c.FreeSWITCH.EventBuffer = 4096
	}
	if c.FreeSWITCH.WriterPool <= 0 {
		c.FreeSWITCH.WriterPool = 4
	}
	if c.FreeSWITCH.CommandTimeout.Duration <= 0 {
		c.FreeSWITCH.CommandTimeout = Duration{2 * time.Second}
	}
	if c.FreeSWITCH.HeartbeatTimeout.Duration < 0 {
		return fmt.Errorf("freeswitch.heartbeat_timeout must not be negative")
	}
	if c.FreeSWITCH.ReconnectMin.Duration <= 0 {
		c.FreeSWITCH.ReconnectMin = Duration{time.Second}
	}
	if c.FreeSWITCH.ReconnectMax.Duration < c.FreeSWITCH.ReconnectMin.Duration {
		c.FreeSWITCH.ReconnectMax = c.FreeSWITCH.ReconnectMin
	}
	switch strings.ToLower(strings.TrimSpace(c.FreeSWITCH.Reconnect.OrphanPolicy)) {
	case "", OrphanPolicyAlert:
		c.FreeSWITCH.Reconnect.OrphanPolicy = OrphanPolicyAlert
	case OrphanPolicyHangup:
		c.FreeSWITCH.Reconnect.OrphanPolicy = OrphanPolicyHangup
	case OrphanPolicyIgnore:
		c.FreeSWITCH.Reconnect.OrphanPolicy = OrphanPolicyIgnore
	default:
		return fmt.Errorf("freeswitch.reconnect.orphan_policy must be one of alert/hangup/ignore")
	}
	if c.FreeSWITCH.Reconnect.OrphanLookback.Duration < 0 {
		return fmt.Errorf("freeswitch.reconnect.orphan_lookback must not be negative")
	}
	if c.FreeSWITCH.Reconnect.OrphanSettle.Duration < 0 {
		return fmt.Errorf("freeswitch.reconnect.orphan_settle must not be negative")
	}
	if c.FreeSWITCH.Reconnect.OrphanLookback.Duration == 0 {
		c.FreeSWITCH.Reconnect.OrphanLookback = Duration{5 * time.Second}
	}
	if c.FreeSWITCH.Reconnect.OrphanSettle.Duration == 0 {
		c.FreeSWITCH.Reconnect.OrphanSettle = Duration{2 * time.Second}
	}
	// ChannelInfo.CreatedEpoch is second-precision. A settle shorter than one
	// second can make a channel created after reconnect look like it was
	// created before the cutoff. Keep the cleanup window conservative.
	if c.FreeSWITCH.Reconnect.OrphanSettle.Duration < time.Second {
		return fmt.Errorf("freeswitch.reconnect.orphan_settle must be at least 1s")
	}
	if c.Telephony.PrimaryHangupGrace.Duration < 0 ||
		c.Telephony.MaxCallDuration.Duration < 0 ||
		c.Telephony.ReconcileInterval.Duration < 0 ||
		c.Telephony.ReconcileGrace.Duration < 0 {
		return fmt.Errorf("telephony durations must not be negative")
	}
	if c.ACD.MaxWaitingCallsPerDomain < 0 {
		return fmt.Errorf("acd.max_waiting_calls_per_domain must not be negative")
	}
	if c.CDR.StaleAfter.Duration < 0 || c.CDR.JanitorInterval.Duration < 0 ||
		c.CDR.FlowRunRetention.Duration < 0 || c.CDR.FlowRunPurgeInterval.Duration < 0 ||
		c.CDR.CallRetention.Duration < 0 || c.CDR.CallPurgeInterval.Duration < 0 {
		return fmt.Errorf("cdr durations must not be negative")
	}
	if c.CDR.PurgeBatchSize == 0 {
		c.CDR.PurgeBatchSize = 1000
	}
	if c.CDR.PurgeBatchSize < 0 || c.CDR.PurgeBatchSize > 10000 {
		return fmt.Errorf("cdr.purge_batch_size must be between 1 and 10000")
	}
	if c.Recording.Retention.Duration < 0 || c.Recording.PurgeInterval.Duration < 0 {
		return fmt.Errorf("recording retention durations must not be negative")
	}
	if c.Recording.Retention.Duration > 0 && strings.TrimSpace(c.Recording.Root) == "" {
		return fmt.Errorf("recording.root is required when recording.retention is enabled")
	}
	if c.Recording.PurgeInterval.Duration == 0 {
		c.Recording.PurgeInterval = Duration{time.Hour}
	}
	if c.Reports.AgentStateRetention.Duration < 0 || c.Reports.AgentStatePurgeInterval.Duration < 0 ||
		c.Reports.AgentStateSampleInterval.Duration < 0 {
		return fmt.Errorf("reports durations must not be negative")
	}
	if c.Reports.AgentStatePurgeInterval.Duration == 0 {
		c.Reports.AgentStatePurgeInterval = Duration{time.Hour}
	}
	if c.Reports.AgentStateSampleInterval.Duration == 0 {
		c.Reports.AgentStateSampleInterval = Duration{time.Second}
	}
	if c.Reports.AgentStateSampleInterval.Duration < 100*time.Millisecond ||
		c.Reports.AgentStateSampleInterval.Duration > time.Hour {
		return fmt.Errorf("reports.agent_state_sample_interval must be between 100ms and 1h")
	}
	c.Reports.Timezone = strings.TrimSpace(c.Reports.Timezone)
	if c.Reports.Timezone != "" {
		if _, err := time.LoadLocation(c.Reports.Timezone); err != nil {
			return fmt.Errorf("reports.timezone is invalid: %w", err)
		}
	}
	switch strings.ToLower(strings.TrimSpace(c.Auth.ConsoleCookie.Secure)) {
	case "", "auto", "true", "false":
	default:
		return fmt.Errorf("auth.console_cookie.secure must be auto/true/false")
	}
	if len(c.Auth.ConsoleCookie.AllowedOrigins) > 0 {
		normalized := make([]string, 0, len(c.Auth.ConsoleCookie.AllowedOrigins))
		for i, raw := range c.Auth.ConsoleCookie.AllowedOrigins {
			raw = strings.TrimSpace(raw)
			parsed, err := url.Parse(raw)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" ||
				(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
				return fmt.Errorf("auth.console_cookie.allowed_origins[%d] must be an http(s) origin", i)
			}
			normalized = append(normalized, parsed.Scheme+"://"+parsed.Host)
		}
		c.Auth.ConsoleCookie.AllowedOrigins = normalized
	}
	if err := validateCDRWriter(&c.CDR.Writer); err != nil {
		return err
	}
	c.Recording.Root = strings.TrimSpace(c.Recording.Root)
	if c.Recording.Enabled && c.Recording.Root == "" {
		return fmt.Errorf("recording.root is required when recording.enabled is true")
	}
	if strings.ContainsAny(c.Recording.Root, "\"\r\n") {
		return fmt.Errorf("recording.root must not contain quotes or newlines")
	}
	c.Telephony.DefaultDomain = normalizeDomain(c.Telephony.DefaultDomain)
	if c.Telephony.DefaultDomain == "" {
		c.Telephony.DefaultDomain = "default"
	}
	if !domainPattern.MatchString(c.Telephony.DefaultDomain) {
		return fmt.Errorf("telephony.default_domain is invalid")
	}
	if err := validateEdge(&c.Telephony.Edge); err != nil {
		return err
	}

	seen := make(map[string]struct{}, len(c.FreeSWITCH.Nodes))
	nodeNames := make(map[string]struct{}, len(c.FreeSWITCH.Nodes))
	enabledNodes := 0
	for i := range c.FreeSWITCH.Nodes {
		n := &c.FreeSWITCH.Nodes[i]
		n.Name = strings.TrimSpace(n.Name)
		n.Addr = strings.TrimSpace(n.Addr)
		if n.Name == "" {
			return fmt.Errorf("freeswitch.nodes[%d].name is required", i)
		}
		if n.Addr == "" {
			return fmt.Errorf("freeswitch.nodes[%d].addr is required", i)
		}
		if _, ok := seen[n.Name]; ok {
			return fmt.Errorf("duplicate freeswitch node name %q", n.Name)
		}
		seen[n.Name] = struct{}{}
		nodeNames[n.Name] = struct{}{}
		if n.IsEnabled() {
			enabledNodes++
		}
	}
	if enabledNodes == 0 && !c.FreeSWITCH.AllowNoNodes {
		return fmt.Errorf("at least one enabled freeswitch node is required (set freeswitch.allow_no_nodes=true only when intentional)")
	}

	seenDomains := make(map[string]struct{}, len(c.Telephony.Domains))
	for i := range c.Telephony.Domains {
		d := &c.Telephony.Domains[i]
		d.Name = normalizeDomain(d.Name)
		if d.Name == "" {
			return fmt.Errorf("telephony.domains[%d].name is required", i)
		}
		if !domainPattern.MatchString(d.Name) {
			return fmt.Errorf("telephony.domains[%d].name %q is invalid", i, d.Name)
		}
		if _, ok := seenDomains[d.Name]; ok {
			return fmt.Errorf("duplicate telephony domain %q", d.Name)
		}
		seenDomains[d.Name] = struct{}{}
		for j := range d.Nodes {
			d.Nodes[j] = strings.TrimSpace(d.Nodes[j])
			if _, ok := nodeNames[d.Nodes[j]]; !ok {
				return fmt.Errorf("telephony.domains[%d].nodes[%d] references unknown freeswitch node %q", i, j, d.Nodes[j])
			}
		}
	}
	if len(c.Telephony.Domains) > 0 {
		if _, ok := seenDomains[c.Telephony.DefaultDomain]; !ok {
			return fmt.Errorf("telephony.default_domain %q must be listed in telephony.domains", c.Telephony.DefaultDomain)
		}
	}

	if c.FSXML.Enabled {
		if !c.FSXML.AllowAll && len(c.FSXML.AllowedCIDRs) == 0 {
			return fmt.Errorf("fsxml.allowed_cidrs is required when fsxml.enabled=true (or set fsxml.allow_all=true)")
		}
	}
	for _, raw := range c.FSXML.AllowedCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(raw); err != nil {
			return fmt.Errorf("invalid fsxml.allowed_cidrs entry %q: %w", raw, err)
		}
	}
	if c.Metrics.Enabled {
		if !c.Metrics.AllowAll && len(c.Metrics.AllowedCIDRs) == 0 {
			return fmt.Errorf("metrics.allowed_cidrs is required when metrics.enabled=true (or set metrics.allow_all=true)")
		}
	}
	for _, raw := range c.Metrics.AllowedCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(raw); err != nil {
			return fmt.Errorf("invalid metrics.allowed_cidrs entry %q: %w", raw, err)
		}
	}
	return nil
}

func validateCDRWriter(w *CDRWriter) error {
	if w.QueueSize < 0 || w.BatchSize < 0 || w.MaxPendingRecords < 0 || w.MaxFlushRecords < 0 {
		return fmt.Errorf("cdr.writer sizes must not be negative")
	}
	if w.FlushInterval.Duration < 0 || w.WriteTimeout.Duration < 0 {
		return fmt.Errorf("cdr.writer durations must not be negative")
	}
	if w.QueueSize == 0 {
		w.QueueSize = 4096
	}
	if w.BatchSize == 0 {
		w.BatchSize = 100
	}
	if w.FlushInterval.Duration == 0 {
		w.FlushInterval = Duration{time.Second}
	}
	if w.WriteTimeout.Duration == 0 {
		w.WriteTimeout = Duration{5 * time.Second}
	}
	if w.MaxPendingRecords == 0 {
		w.MaxPendingRecords = 50000
	}
	if w.MaxFlushRecords == 0 {
		w.MaxFlushRecords = 500
	}
	if w.MaxPendingRecords < w.BatchSize {
		return fmt.Errorf("cdr.writer.max_pending_records must be at least batch_size")
	}
	if w.MaxFlushRecords < w.BatchSize {
		return fmt.Errorf("cdr.writer.max_flush_records must be at least batch_size")
	}
	if w.MaxFlushRecords > w.MaxPendingRecords {
		return fmt.Errorf("cdr.writer.max_flush_records must not exceed max_pending_records")
	}
	return nil
}

// validateEdge normalizes the optional SIP edge configuration. The default is
// disabled, which keeps the existing FreeSWITCH-local registration model.
func validateEdge(e *Edge) error {
	if e == nil {
		return nil
	}
	e.Gateway = strings.TrimSpace(e.Gateway)
	e.Address = strings.TrimSpace(e.Address)
	e.InviteDomain = normalizeDomain(e.InviteDomain)
	e.PushToken = strings.TrimSpace(e.PushToken)

	if e.Gateway != "" && e.Address != "" {
		return fmt.Errorf("telephony.edge.gateway and telephony.edge.address are mutually exclusive")
	}
	if (e.PushToken != "" || len(e.AllowedCIDRs) > 0) && e.Gateway == "" && e.Address == "" {
		return fmt.Errorf("telephony.edge.gateway or address is required when registration push is configured")
	}
	if e.Gateway != "" && !edgeGatewayPattern.MatchString(e.Gateway) {
		return fmt.Errorf("telephony.edge.gateway is invalid")
	}
	if e.Address != "" {
		host, port, err := net.SplitHostPort(e.Address)
		if err != nil || strings.TrimSpace(host) == "" {
			return fmt.Errorf("telephony.edge.address must be host:port")
		}
		portNumber, err := strconv.Atoi(port)
		if err != nil || portNumber <= 0 || portNumber > 65535 {
			return fmt.Errorf("telephony.edge.address has an invalid port")
		}
	}
	if e.InviteDomain != "" && !domainPattern.MatchString(e.InviteDomain) {
		return fmt.Errorf("telephony.edge.invite_domain is invalid")
	}

	for i, raw := range e.AllowedCIDRs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return fmt.Errorf("telephony.edge.allowed_cidrs[%d] must not be empty", i)
		}
		if _, _, err := net.ParseCIDR(raw); err != nil {
			if ip := net.ParseIP(raw); ip == nil {
				return fmt.Errorf("invalid telephony.edge.allowed_cidrs entry %q", raw)
			}
		}
		e.AllowedCIDRs[i] = raw
	}

	if e.Headers.Domain == "" {
		e.Headers.Domain = "X-CC-Domain"
	}
	if e.Headers.CallID == "" {
		e.Headers.CallID = "X-CC-Call-ID"
	}
	if e.Headers.DeviceNumber == "" {
		e.Headers.DeviceNumber = "X-CC-Device-Number"
	}
	for name, value := range map[string]string{
		"headers.domain":        e.Headers.Domain,
		"headers.call_id":       e.Headers.CallID,
		"headers.device_number": e.Headers.DeviceNumber,
	} {
		if !edgeHeaderPattern.MatchString(value) {
			return fmt.Errorf("telephony.edge.%s is invalid", name)
		}
	}

	// The registration push endpoint is internal but still writes runtime
	// state. When edge integration is configured, never leave it open to the
	// world: default to loopback when no token/CIDR was supplied.
	if e.Enabled() && e.PushToken == "" && len(e.AllowedCIDRs) == 0 {
		e.AllowedCIDRs = []string{"127.0.0.1/32", "::1/128"}
	}
	return nil
}

func validateBootstrap(b *Bootstrap) error {
	b.Domain = normalizeDomain(b.Domain)
	b.Username = strings.TrimSpace(b.Username)
	b.Password = strings.TrimSpace(b.Password)
	b.DisplayName = strings.TrimSpace(b.DisplayName)
	b.PrimaryDeviceNumber = strings.TrimSpace(b.PrimaryDeviceNumber)

	empty := b.Domain == "" && b.Username == "" && b.Password == "" && b.DisplayName == "" && b.PrimaryDeviceNumber == ""
	if empty {
		return nil
	}
	if b.Domain == "" || b.Username == "" || b.Password == "" {
		return fmt.Errorf("auth.bootstrap.domain, username and password must be configured together")
	}
	if !domainPattern.MatchString(b.Domain) {
		return fmt.Errorf("auth.bootstrap.domain is invalid")
	}
	if len(b.Username) > 64 {
		return fmt.Errorf("auth.bootstrap.username must be at most 64 bytes")
	}
	if len(b.Password) < 8 || len(b.Password) > 72 {
		return fmt.Errorf("auth.bootstrap.password must be between 8 and 72 bytes")
	}
	if len(b.DisplayName) > 128 {
		return fmt.Errorf("auth.bootstrap.display_name must be at most 128 bytes")
	}
	if len(b.PrimaryDeviceNumber) > 64 {
		return fmt.Errorf("auth.bootstrap.primary_device_number must be at most 64 bytes")
	}
	return nil
}
