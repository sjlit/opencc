package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testJWTSecret = "test-secret-at-least-32-bytes-long!!"

func TestLoadDefaultsAndEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(`
database:
  dsn: "user:pass@tcp(127.0.0.1:3306)/test"
auth:
  jwt:
    secret: "test-secret-at-least-32-bytes-long!!"
freeswitch:
  nodes:
    - name: fs1
      addr: "127.0.0.1:8021"
`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCC_HTTP_ADDR", ":19090")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTP.Addr != ":19090" {
		t.Fatalf("unexpected addr %q", cfg.HTTP.Addr)
	}
	if cfg.FreeSWITCH.EventBuffer != 4096 {
		t.Fatalf("unexpected event buffer %d", cfg.FreeSWITCH.EventBuffer)
	}
	if cfg.HTTP.ReadTimeout.Duration == 0 {
		t.Fatal("expected default read timeout")
	}
	if cfg.HTTP.ReadHeaderTimeout.Duration == 0 {
		t.Fatal("expected default read header timeout")
	}
	if cfg.FreeSWITCH.HeartbeatTimeout.Duration == 0 {
		t.Fatal("expected default heartbeat timeout")
	}
	if cfg.Telephony.MaxCallDuration.Duration == 0 {
		t.Fatal("expected default max call duration")
	}
	if cfg.Telephony.DefaultDomain != "default" {
		t.Fatalf("unexpected default domain %q", cfg.Telephony.DefaultDomain)
	}
}

func TestLoadTrustedProxiesAndCDRWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(`
http:
  trusted_proxies: ["127.0.0.1/32", "10.0.0.0/8"]
database:
  dsn: "user:pass@tcp(127.0.0.1:3306)/test"
auth:
  jwt:
    secret: "test-secret-at-least-32-bytes-long!!"
freeswitch:
  nodes:
    - name: fs1
      addr: "127.0.0.1:8021"
cdr:
  writer:
    batch_size: 50
    max_flush_records: 200
`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.HTTP.TrustedProxies) != 2 || cfg.HTTP.TrustedProxies[0] != "127.0.0.1/32" {
		t.Fatalf("trusted proxies = %v", cfg.HTTP.TrustedProxies)
	}
	if cfg.CDR.Writer.BatchSize != 50 || cfg.CDR.Writer.MaxFlushRecords != 200 {
		t.Fatalf("writer = %+v", cfg.CDR.Writer)
	}
	if cfg.CDR.Writer.QueueSize != 4096 {
		t.Fatalf("writer default queue size = %d", cfg.CDR.Writer.QueueSize)
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(`
database:
  dsn: "dsn"
auth:
  jwt:
    secret: "test-secret-at-least-32-bytes-long!!"
unknown_section:
  foo: bar
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestValidateDatabaseDriver(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	if cfg.Database.AutoMigrate {
		t.Fatal("auto_migrate should default to false")
	}
	for _, driver := range []string{"mysql", "postgres", "postgresql"} {
		cfg.Database.Driver = driver
		if err := cfg.Validate(); err != nil {
			t.Fatalf("driver %q rejected: %v", driver, err)
		}
	}
	cfg.Database.Driver = "sqlite"
	if err := cfg.Validate(); err == nil {
		t.Fatal("unsupported driver accepted")
	}
}

func TestValidateRequiresJWTSecret(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.FreeSWITCH.AllowNoNodes = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected jwt secret validation error")
	}
	cfg.Auth.JWT.Secret = testJWTSecret
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid jwt secret rejected: %v", err)
	}
}

func TestValidateRequiresEnabledNode(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected missing node validation error")
	}
	cfg.FreeSWITCH.AllowNoNodes = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("allow_no_nodes should permit an empty node list: %v", err)
	}
}

func TestValidateMetricsRequiresCIDR(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	cfg.Metrics.Enabled = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected metrics.allowed_cidrs validation error")
	}
	cfg.Metrics.AllowedCIDRs = []string{"not-a-cidr"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid CIDR error")
	}
	cfg.Metrics.AllowedCIDRs = []string{"192.0.2.0/24"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid metrics config rejected: %v", err)
	}
}

func TestValidateTrustedProxies(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	cfg.HTTP.TrustedProxies = []string{"10.0.0.0/8", "192.0.2.5", "::1"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid trusted proxies rejected: %v", err)
	}
	cfg.HTTP.TrustedProxies = []string{"not-an-ip"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid trusted proxy error")
	}
	cfg.HTTP.TrustedProxies = []string{""}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected empty trusted proxy error")
	}
}

func TestValidateCDRWriter(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	cfg.CDR.Writer = CDRWriter{}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("zero writer config rejected: %v", err)
	}
	if cfg.CDR.Writer.QueueSize != 4096 || cfg.CDR.Writer.BatchSize != 100 {
		t.Fatalf("writer defaults not applied: %+v", cfg.CDR.Writer)
	}

	cfg.CDR.Writer.BatchSize = 1000
	cfg.CDR.Writer.MaxPendingRecords = 100
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected max_pending_records validation error")
	}
	cfg.CDR.Writer.MaxPendingRecords = 5000
	cfg.CDR.Writer.MaxFlushRecords = 100
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected max_flush_records validation error")
	}
	cfg.CDR.Writer.MaxFlushRecords = 5000
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid writer config rejected: %v", err)
	}
}

func TestValidateEdge(t *testing.T) {
	base := func() *Config {
		cfg := Default()
		cfg.Database.DSN = "dsn"
		cfg.Auth.JWT.Secret = testJWTSecret
		cfg.FreeSWITCH.AllowNoNodes = true
		return cfg
	}

	cfg := base()
	cfg.Telephony.Edge.Gateway = "edge"
	cfg.Telephony.Edge.Address = "kamailio:5060"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected gateway/address conflict")
	}

	cfg = base()
	cfg.Telephony.Edge.Address = "kamailio"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected address without port error")
	}

	cfg = base()
	cfg.Telephony.Edge.PushToken = "secret"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected edge route error for push-only config")
	}

	cfg = base()
	cfg.Telephony.Edge.Gateway = "edge"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.Telephony.Edge.Headers.Domain != "X-CC-Domain" {
		t.Fatalf("domain header = %q", cfg.Telephony.Edge.Headers.Domain)
	}
	if len(cfg.Telephony.Edge.AllowedCIDRs) != 2 {
		t.Fatalf("expected loopback defaults, got %v", cfg.Telephony.Edge.AllowedCIDRs)
	}

	cfg = base()
	cfg.Telephony.Edge.Gateway = "edge"
	cfg.Telephony.Edge.AllowedCIDRs = []string{"not-a-cidr"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid CIDR error")
	}
}

func TestValidateBootstrap(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("empty bootstrap rejected: %v", err)
	}
	cfg.Auth.Bootstrap = Bootstrap{DisplayName: "only-a-name"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("bootstrap without credentials accepted")
	}
	cfg.Auth.Bootstrap = Bootstrap{Domain: "example.com", Username: "admin"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("partial bootstrap accepted")
	}
	cfg.Auth.Bootstrap.Password = "short"
	if err := cfg.Validate(); err == nil {
		t.Fatal("short bootstrap password accepted")
	}
	cfg.Auth.Bootstrap.Password = "admin12345"
	cfg.Auth.Bootstrap.RoleCode = "admin"
	cfg.Auth.Bootstrap.RoleName = "Administrator"
	cfg.Auth.Bootstrap.Permissions = []string{"*"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid bootstrap rejected: %v", err)
	}
	if cfg.Auth.Bootstrap.Domain != "example.com" {
		t.Fatalf("bootstrap domain not normalized: %q", cfg.Auth.Bootstrap.Domain)
	}
}

func TestValidateFSXMLAllowList(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	cfg.FSXML.Enabled = true

	if err := cfg.Validate(); err == nil {
		t.Fatal("expected fsxml allow list validation error")
	}
	cfg.FSXML.AllowedCIDRs = []string{"not-a-cidr"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected invalid cidr validation error")
	}
	cfg.FSXML.AllowedCIDRs = []string{"127.0.0.1/32"}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid cidr rejected: %v", err)
	}
	cfg.FSXML.AllowedCIDRs = nil
	cfg.FSXML.AllowAll = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("allow_all should permit no cidrs: %v", err)
	}
}

func TestValidateDuplicateNode(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.Nodes = []Node{
		{Name: "fs1", Addr: "127.0.0.1:8021"},
		{Name: "fs1", Addr: "127.0.0.1:8022"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected duplicate node error")
	}
}

func TestValidateDomains(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.Nodes = []Node{
		{Name: "fs1", Addr: "127.0.0.1:8021"},
		{Name: "fs2", Addr: "127.0.0.1:8022"},
	}
	cfg.Telephony.Domains = []Domain{
		{Name: "A.Example.com", Nodes: []string{"fs1", " fs2 "}},
	}
	cfg.Telephony.DefaultDomain = "a.example.com"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid domains rejected: %v", err)
	}
	if cfg.Telephony.Domains[0].Name != "a.example.com" {
		t.Fatalf("domain not normalized: %q", cfg.Telephony.Domains[0].Name)
	}
	if cfg.Telephony.Domains[0].Nodes[1] != "fs2" {
		t.Fatalf("node not trimmed: %q", cfg.Telephony.Domains[0].Nodes[1])
	}

	cfg.Telephony.Domains = []Domain{{Name: "a.example.com", Nodes: []string{"missing"}}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected unknown node validation error")
	}

	cfg.Telephony.Domains = []Domain{
		{Name: "a.example.com"},
		{Name: "a.example.com"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected duplicate domain validation error")
	}
	cfg.Telephony.Domains = []Domain{{Name: "a.example.com"}}
	cfg.Telephony.DefaultDomain = "missing.example.com"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected default domain validation error")
	}
}

func TestValidatePhase4Config(t *testing.T) {
	base := func() *Config {
		cfg := Default()
		cfg.Database.DSN = "dsn"
		cfg.Auth.JWT.Secret = testJWTSecret
		cfg.FreeSWITCH.AllowNoNodes = true
		return cfg
	}

	cfg := base()
	if cfg.CDR.CallPurgeInterval.Duration != time.Hour || cfg.CDR.PurgeBatchSize != 1000 ||
		cfg.CDR.Writer.SpoolDir != "data/cdr-spool" ||
		cfg.Recording.PurgeInterval.Duration != time.Hour ||
		cfg.Reports.AgentStatePurgeInterval.Duration != time.Hour ||
		cfg.Auth.ConsoleCookie.Secure != "auto" {
		t.Fatalf("unexpected defaults: %+v %+v %+v", cfg.CDR, cfg.Recording, cfg.Reports)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default phase4 config rejected: %v", err)
	}

	cfg = base()
	cfg.CDR.CallRetention = Duration{MinCDRRetention}
	cfg.Recording.Root = "/var/lib/opencc/recordings"
	cfg.Recording.Retention = Duration{24 * time.Hour}
	cfg.Reports.AgentStateRetention = Duration{24 * time.Hour}
	cfg.Auth.ConsoleCookie.Secure = "true"
	cfg.Auth.ConsoleCookie.AllowedOrigins = []string{" https://console.example.com/ "}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid retention config rejected: %v", err)
	}
	if len(cfg.Auth.ConsoleCookie.AllowedOrigins) != 1 || cfg.Auth.ConsoleCookie.AllowedOrigins[0] != "https://console.example.com" {
		t.Fatalf("allowed origins not normalized: %+v", cfg.Auth.ConsoleCookie.AllowedOrigins)
	}

	bad := []func(*Config){
		func(c *Config) { c.CDR.CallRetention = Duration{-time.Second} },
		func(c *Config) { c.CDR.PurgeBatchSize = -1 },
		func(c *Config) { c.CDR.PurgeBatchSize = 10001 },
		func(c *Config) { c.Recording.Retention = Duration{-time.Second} },
		func(c *Config) { c.Reports.AgentStateRetention = Duration{-time.Second} },
		func(c *Config) { c.Auth.ConsoleCookie.Secure = "maybe" },
		func(c *Config) { c.Auth.ConsoleCookie.AllowedOrigins = []string{"ftp://console.example.com"} },
		func(c *Config) { c.Auth.ConsoleCookie.AllowedOrigins = []string{"https://console.example.com/path"} },
		func(c *Config) { c.Recording.Root = ""; c.Recording.Retention = Duration{time.Hour} },
	}
	for i, mutate := range bad {
		cfg = base()
		mutate(cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("bad config #%d accepted", i)
		}
	}
}

func TestValidateBootstrapRejectsPrimaryDeviceAndLongDomain(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.JWT.Secret = testJWTSecret
	cfg.FreeSWITCH.AllowNoNodes = true
	cfg.Auth.Bootstrap = Bootstrap{
		Domain: "example.com", Username: "admin", Password: "admin12345",
		PrimaryDeviceNumber: "1001",
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("bootstrap primary device must be rejected")
	}
	cfg.Auth.Bootstrap.PrimaryDeviceNumber = ""
	long := strings.Repeat("a", 65)
	cfg.Telephony.DefaultDomain = long
	if err := cfg.Validate(); err == nil {
		t.Fatal("domain longer than 64 bytes must be rejected")
	}
}

func TestValidateStateBackend(t *testing.T) {
	base := func() *Config {
		cfg := Default()
		cfg.Database.DSN = "user:pass@tcp(127.0.0.1:3306)/test"
		cfg.Auth.JWT.Secret = testJWTSecret
		cfg.FreeSWITCH.Nodes = []Node{{Name: "fs1", Addr: "127.0.0.1:8021"}}
		return cfg
	}

	cfg := base()
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.State.Backend != "memory" {
		t.Fatalf("default backend = %q", cfg.State.Backend)
	}

	cfg = base()
	cfg.State.Backend = "redis"
	cfg.State.Redis.Addr = "127.0.0.1:6379"
	cfg.State.Redis.KeyPrefix = ""
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if cfg.State.Redis.KeyPrefix != "opencc" || cfg.State.Redis.DialTimeout.Duration != 2*time.Second {
		t.Fatalf("redis defaults not applied: %+v", cfg.State.Redis)
	}

	cfg = base()
	cfg.State.Backend = "redis"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "state.redis.addr") {
		t.Fatalf("missing redis addr error = %v", err)
	}

	cfg = base()
	cfg.State.Backend = "bogus"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected unsupported backend error")
	}
}

func TestValidateStateInstanceAndLease(t *testing.T) {
	base := func() *Config {
		cfg := Default()
		cfg.Database.DSN = "user:pass@tcp(127.0.0.1:3306)/test"
		cfg.Auth.JWT.Secret = testJWTSecret
		cfg.FreeSWITCH.Nodes = []Node{{Name: "fs1", Addr: "127.0.0.1:8021"}}
		return cfg
	}
	cfg := base()
	cfg.State.InstanceID = "instance-1"
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	cfg = base()
	cfg.State.InstanceID = "bad id"
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "state.instance_id") {
		t.Fatalf("invalid instance id error = %v", err)
	}
	cfg = base()
	cfg.State.NodeLeaseTTL = Duration{5 * time.Second}
	cfg.State.NodeLeaseRenewInterval = Duration{5 * time.Second}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "node_lease_renew_interval") {
		t.Fatalf("invalid lease interval error = %v", err)
	}
}
