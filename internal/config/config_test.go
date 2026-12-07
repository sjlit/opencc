package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsAndEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(`
database:
  dsn: "user:pass@tcp(127.0.0.1:3306)/test"
auth:
  api_key: "test-key"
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
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte(`
database:
  dsn: "dsn"
auth:
  api_key: "test-key"
unknown_section:
  foo: bar
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("expected unknown field error")
	}
}

func TestValidateRequiresAPIKey(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.FreeSWITCH.AllowNoNodes = true
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected api key validation error")
	}
	cfg.Auth.AllowEmpty = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("allow_empty should permit an empty key: %v", err)
	}
}

func TestValidateRequiresEnabledNode(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.APIKey = "test-key"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected missing node validation error")
	}
	cfg.FreeSWITCH.AllowNoNodes = true
	if err := cfg.Validate(); err != nil {
		t.Fatalf("allow_no_nodes should permit an empty node list: %v", err)
	}
}

func TestValidateFSXMLAllowList(t *testing.T) {
	cfg := Default()
	cfg.Database.DSN = "dsn"
	cfg.Auth.APIKey = "test-key"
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
	cfg.Auth.APIKey = "test-key"
	cfg.FreeSWITCH.Nodes = []Node{
		{Name: "fs1", Addr: "127.0.0.1:8021"},
		{Name: "fs1", Addr: "127.0.0.1:8022"},
	}
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected duplicate node error")
	}
}
