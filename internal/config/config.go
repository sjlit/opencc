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

	tenantdomain "github.com/sjlit/opencc/internal/domain"
)

var (
	edgeGatewayPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	edgeHeaderPattern  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

var roleCodePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{1,63}$`)

var instanceIDPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)

func normalizeDomain(raw string) string {
	return tenantdomain.Normalize(raw)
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

const (
	// MinCDRRetention is the mandatory minimum CDR fact retention window.
	MinCDRRetention = 5 * 366 * 24 * time.Hour
)

// ClickHouse configures the optional ClickHouse CDR fact store. It is only
// opened when cdr.backend=clickhouse. The DSN uses the Native protocol
// (gorm.io/driver/clickhouse / clickhouse-go v2).
type ClickHouse struct {
	DSN             string   `yaml:"dsn"`
	Database        string   `yaml:"database"`
	Timezone        string   `yaml:"timezone"`
	Timeout         Duration `yaml:"timeout"`
	MaxOpenConns    int      `yaml:"max_open_conns"`
	MaxIdleConns    int      `yaml:"max_idle_conns"`
	ConnMaxLifetime Duration `yaml:"conn_max_lifetime"`
	RetentionYears  int      `yaml:"retention_years"`
	RetentionGrace  Duration `yaml:"retention_grace"`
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
	EventBuffer      int      `yaml:"event_buffer"`
	WriterPool       int      `yaml:"writer_pool"`
	CommandTimeout   Duration `yaml:"command_timeout"`
	HeartbeatTimeout Duration `yaml:"heartbeat_timeout"`
	ReconnectMin     Duration `yaml:"reconnect_min"`
	ReconnectMax     Duration `yaml:"reconnect_max"`
	AllowNoNodes     bool     `yaml:"allow_no_nodes"`
	Nodes            []Node   `yaml:"nodes"`
}

type Telephony struct {
	DefaultDomain      string   `yaml:"default_domain"`
	Domains            []Domain `yaml:"domains"`
	PrimaryHangupGrace Duration `yaml:"primary_hangup_grace"`
	MaxCallDuration    Duration `yaml:"max_call_duration"`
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

// State configures shared runtime state backends. Memory is the default and
// preserves the single-process behavior. Redis is used for multi-instance
// deployments that share registration state across opencc processes.
type State struct {
	Backend                string     `yaml:"backend"`
	InstanceID             string     `yaml:"instance_id"`
	NodeLeaseTTL           Duration   `yaml:"node_lease_ttl"`
	NodeLeaseRenewInterval Duration   `yaml:"node_lease_renew_interval"`
	Redis                  StateRedis `yaml:"redis"`
}

type StateRedis struct {
	Addr         string   `yaml:"addr"`
	Username     string   `yaml:"username"`
	Password     string   `yaml:"password"`
	DB           int      `yaml:"db"`
	KeyPrefix    string   `yaml:"key_prefix"`
	DialTimeout  Duration `yaml:"dial_timeout"`
	ReadTimeout  Duration `yaml:"read_timeout"`
	WriteTimeout Duration `yaml:"write_timeout"`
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
	// RoleCode/RoleName/Permissions explicitly configure the initial role when
	// the users table is empty. No built-in role defaults exist in code.
	RoleCode    string   `yaml:"role_code"`
	RoleName    string   `yaml:"role_name"`
	Permissions []string `yaml:"permissions"`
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
	// Backend selects the CDR fact store: "sql" uses the primary relational
	// database (MySQL/PostgreSQL via GORM); "clickhouse" stores CDR facts in
	// ClickHouse while the primary database keeps config and report rollups.
	Backend         string   `yaml:"backend"`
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

// Reports configures historical agent state retention and report queries.
// Report time zone is always the operating system time zone, not a config
// value, so reports and exports share one unambiguous business time base.
type Reports struct {
	// AgentStateRetention removes closed agent state intervals older than
	// this duration. Zero disables history purging.
	AgentStateRetention Duration `yaml:"agent_state_retention"`
	// AgentStatePurgeInterval is how often history purge runs.
	AgentStatePurgeInterval Duration `yaml:"agent_state_purge_interval"`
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
	// SpoolDir stores final CDR, queue-attempt, flow-run summary and
	// flow-step facts until the database commit succeeds. Empty disables
	// disk spooling.
	SpoolDir string `yaml:"spool_dir"`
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
	ClickHouse ClickHouse `yaml:"clickhouse"`
	State      State      `yaml:"state"`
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
		ClickHouse: ClickHouse{
			Database:        "opencc",
			Timezone:        "Asia/Shanghai",
			Timeout:         Duration{30 * time.Second},
			MaxOpenConns:    10,
			MaxIdleConns:    2,
			ConnMaxLifetime: Duration{30 * time.Minute},
			RetentionYears:  5,
			RetentionGrace:  Duration{35 * 24 * time.Hour},
		},
		State: State{
			Backend:                "memory",
			NodeLeaseTTL:           Duration{15 * time.Second},
			NodeLeaseRenewInterval: Duration{5 * time.Second},
			Redis: StateRedis{
				KeyPrefix:    "opencc",
				DialTimeout:  Duration{2 * time.Second},
				ReadTimeout:  Duration{2 * time.Second},
				WriteTimeout: Duration{2 * time.Second},
			},
		},
		FreeSWITCH: FreeSWITCH{
			EventBuffer:      4096,
			WriterPool:       4,
			CommandTimeout:   Duration{2 * time.Second},
			HeartbeatTimeout: Duration{60 * time.Second},
			ReconnectMin:     Duration{time.Second},
			ReconnectMax:     Duration{10 * time.Second},
		},
		Telephony: Telephony{
			DefaultDomain:      "default",
			PrimaryHangupGrace: Duration{30 * time.Second},
			MaxCallDuration:    Duration{24 * time.Hour},
		},
		CDR: CDR{
			Backend:              "sql",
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
				SpoolDir:          "data/cdr-spool",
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
			AgentStatePurgeInterval: Duration{time.Hour},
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
	if v := os.Getenv("OPENCC_STATE_BACKEND"); v != "" {
		cfg.State.Backend = v
	}
	if v := os.Getenv("OPENCC_STATE_REDIS_ADDR"); v != "" {
		cfg.State.Redis.Addr = v
	}
	if v := os.Getenv("OPENCC_STATE_REDIS_PASSWORD"); v != "" {
		cfg.State.Redis.Password = v
	}
	if v := os.Getenv("OPENCC_STATE_REDIS_DB"); v != "" {
		if db, err := strconv.Atoi(v); err == nil && db >= 0 {
			cfg.State.Redis.DB = db
		}
	}
	if v := os.Getenv("OPENCC_STATE_REDIS_KEY_PREFIX"); v != "" {
		cfg.State.Redis.KeyPrefix = v
	}
	if v := os.Getenv("OPENCC_INSTANCE_ID"); v != "" {
		cfg.State.InstanceID = v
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
	c.State.InstanceID = strings.TrimSpace(c.State.InstanceID)
	if c.State.InstanceID != "" && !instanceIDPattern.MatchString(c.State.InstanceID) {
		return fmt.Errorf("state.instance_id must match %s", instanceIDPattern.String())
	}
	if c.State.NodeLeaseTTL.Duration <= 0 {
		c.State.NodeLeaseTTL = Duration{15 * time.Second}
	}
	if c.State.NodeLeaseRenewInterval.Duration <= 0 {
		c.State.NodeLeaseRenewInterval = Duration{5 * time.Second}
	}
	if c.State.NodeLeaseRenewInterval.Duration >= c.State.NodeLeaseTTL.Duration {
		return fmt.Errorf("state.node_lease_renew_interval must be less than state.node_lease_ttl")
	}
	switch backend := strings.ToLower(strings.TrimSpace(c.State.Backend)); backend {
	case "", "memory":
		c.State.Backend = "memory"
	case "redis":
		c.State.Backend = "redis"
		c.State.Redis.Addr = strings.TrimSpace(c.State.Redis.Addr)
		if c.State.Redis.Addr == "" {
			return fmt.Errorf("state.redis.addr is required when state.backend is redis")
		}
		if _, _, err := net.SplitHostPort(c.State.Redis.Addr); err != nil {
			return fmt.Errorf("state.redis.addr must be host:port")
		}
		if c.State.Redis.DB < 0 {
			return fmt.Errorf("state.redis.db must not be negative")
		}
		c.State.Redis.KeyPrefix = strings.TrimSpace(c.State.Redis.KeyPrefix)
		if c.State.Redis.KeyPrefix == "" {
			c.State.Redis.KeyPrefix = "opencc"
		}
		if c.State.Redis.DialTimeout.Duration <= 0 {
			c.State.Redis.DialTimeout = Duration{2 * time.Second}
		}
		if c.State.Redis.ReadTimeout.Duration < 0 || c.State.Redis.WriteTimeout.Duration < 0 {
			return fmt.Errorf("state.redis timeouts must not be negative")
		}
	default:
		return fmt.Errorf("state.backend must be memory or redis")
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
	c.CDR.Backend = strings.ToLower(strings.TrimSpace(c.CDR.Backend))
	if c.CDR.Backend == "" {
		c.CDR.Backend = "sql"
	}
	if c.CDR.Backend != "sql" && c.CDR.Backend != "clickhouse" {
		return fmt.Errorf("cdr.backend must be sql or clickhouse")
	}
	if c.CDR.Backend == "clickhouse" {
		c.ClickHouse.DSN = strings.TrimSpace(c.ClickHouse.DSN)
		c.ClickHouse.Database = strings.TrimSpace(c.ClickHouse.Database)
		c.ClickHouse.Timezone = strings.TrimSpace(c.ClickHouse.Timezone)
		if c.ClickHouse.DSN == "" {
			return fmt.Errorf("clickhouse.dsn is required when cdr.backend=clickhouse")
		}
		if c.ClickHouse.Database == "" {
			return fmt.Errorf("clickhouse.database is required when cdr.backend=clickhouse")
		}
		if c.ClickHouse.Timezone == "" {
			c.ClickHouse.Timezone = "Asia/Shanghai"
		}
		if _, err := time.LoadLocation(c.ClickHouse.Timezone); err != nil {
			return fmt.Errorf("clickhouse.timezone is invalid: %w", err)
		}
		if c.ClickHouse.Timeout.Duration <= 0 {
			c.ClickHouse.Timeout = Duration{30 * time.Second}
		}
		if c.ClickHouse.MaxOpenConns <= 0 {
			c.ClickHouse.MaxOpenConns = 10
		}
		if c.ClickHouse.MaxIdleConns < 0 {
			c.ClickHouse.MaxIdleConns = 0
		}
		if c.ClickHouse.ConnMaxLifetime.Duration <= 0 {
			c.ClickHouse.ConnMaxLifetime = Duration{30 * time.Minute}
		}
		if c.ClickHouse.RetentionYears < 0 {
			return fmt.Errorf("clickhouse.retention_years must not be negative")
		}
		if c.ClickHouse.RetentionYears == 0 {
			c.ClickHouse.RetentionYears = 5
		}
		if c.ClickHouse.RetentionYears < 5 {
			return fmt.Errorf("clickhouse.retention_years must be at least 5")
		}
		if c.ClickHouse.RetentionGrace.Duration < 0 {
			return fmt.Errorf("clickhouse.retention_grace must not be negative")
		}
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
	if c.Telephony.PrimaryHangupGrace.Duration < 0 ||
		c.Telephony.MaxCallDuration.Duration < 0 {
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
	if c.CDR.CallRetention.Duration == 0 {
		c.CDR.CallRetention = Duration{MinCDRRetention}
	}
	if c.CDR.CallRetention.Duration < MinCDRRetention {
		return fmt.Errorf("cdr.call_retention must be at least 5 years")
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
	if c.Reports.AgentStateRetention.Duration < 0 || c.Reports.AgentStatePurgeInterval.Duration < 0 {
		return fmt.Errorf("reports durations must not be negative")
	}
	if c.Reports.AgentStatePurgeInterval.Duration == 0 {
		c.Reports.AgentStatePurgeInterval = Duration{time.Hour}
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
	if c.CDR.Backend == "clickhouse" && c.CDR.Writer.SpoolDir == "" {
		return fmt.Errorf("cdr.writer.spool_dir is required when cdr.backend=clickhouse")
	}
	c.Recording.Root = strings.TrimSpace(c.Recording.Root)
	if c.Recording.Enabled && c.Recording.Root == "" {
		return fmt.Errorf("recording.root is required when recording.enabled is true")
	}
	if strings.ContainsAny(c.Recording.Root, "\"\r\n") {
		return fmt.Errorf("recording.root must not contain quotes or newlines")
	}
	if strings.TrimSpace(c.Telephony.DefaultDomain) == "" {
		c.Telephony.DefaultDomain = tenantdomain.Default
	}
	defaultDomain, err := tenantdomain.Validate(c.Telephony.DefaultDomain)
	if err != nil {
		return fmt.Errorf("telephony.default_domain is invalid: %w", err)
	}
	c.Telephony.DefaultDomain = defaultDomain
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
		name, err := tenantdomain.Validate(d.Name)
		if err != nil {
			return fmt.Errorf("telephony.domains[%d].name is invalid: %w", i, err)
		}
		d.Name = name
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
		if c.Auth.Bootstrap.Domain != "" {
			if _, ok := seenDomains[c.Auth.Bootstrap.Domain]; !ok {
				return fmt.Errorf("auth.bootstrap.domain %q must be listed in telephony.domains", c.Auth.Bootstrap.Domain)
			}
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
	w.SpoolDir = strings.TrimSpace(w.SpoolDir)
	if strings.ContainsAny(w.SpoolDir, "\"\r\n") {
		return fmt.Errorf("cdr.writer.spool_dir must not contain quotes or newlines")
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
	if e.InviteDomain != "" {
		inviteDomain, err := tenantdomain.Validate(e.InviteDomain)
		if err != nil {
			return fmt.Errorf("telephony.edge.invite_domain is invalid: %w", err)
		}
		e.InviteDomain = inviteDomain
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
	b.RoleCode = strings.ToLower(strings.TrimSpace(b.RoleCode))
	b.RoleName = strings.TrimSpace(b.RoleName)

	empty := b.Domain == "" && b.Username == "" && b.Password == "" && b.DisplayName == "" && b.PrimaryDeviceNumber == "" && b.RoleCode == "" && b.RoleName == "" && len(b.Permissions) == 0
	if empty {
		return nil
	}
	if b.Domain == "" || b.Username == "" || b.Password == "" {
		return fmt.Errorf("auth.bootstrap.domain, username and password must be configured together")
	}
	if b.RoleCode == "" || b.RoleName == "" || len(b.Permissions) == 0 {
		return fmt.Errorf("auth.bootstrap.role_code, role_name and permissions must be configured")
	}
	if !roleCodePattern.MatchString(b.RoleCode) {
		return fmt.Errorf("auth.bootstrap.role_code must match %s", roleCodePattern.String())
	}
	if len(b.RoleName) > 128 {
		return fmt.Errorf("auth.bootstrap.role_name must be at most 128 bytes")
	}
	for i, code := range b.Permissions {
		b.Permissions[i] = strings.TrimSpace(code)
		if b.Permissions[i] == "" {
			return fmt.Errorf("auth.bootstrap.permissions[%d] must not be empty", i)
		}
	}
	bootDomain, err := tenantdomain.Validate(b.Domain)
	if err != nil {
		return fmt.Errorf("auth.bootstrap.domain is invalid: %w", err)
	}
	b.Domain = bootDomain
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
	if b.PrimaryDeviceNumber != "" {
		return fmt.Errorf("auth.bootstrap.primary_device_number is no longer supported; create the device and bind it after startup")
	}
	return nil
}
