package model

import (
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestDomainForeignKeys(t *testing.T) {
	checks := []struct {
		model      any
		constraint string
		fk         []string
		ref        []string
		table      string
	}{
		{&Device{}, "fk_devices_domain", []string{"domain"}, []string{"name"}, "domains"},
		{&User{}, "fk_users_domain", []string{"domain"}, []string{"name"}, "domains"},
		{&User{}, "fk_users_primary_device", []string{"domain", "primary_device_number"}, []string{"domain", "number"}, "devices"},
		{&QueueMember{}, "fk_queue_members_queue", []string{"domain", "queue_id"}, []string{"domain", "id"}, "queues"},
		{&QueueMember{}, "fk_queue_members_user", []string{"domain", "user_id"}, []string{"domain", "id"}, "users"},
		{&OutboundRoute{}, "fk_outbound_routes_trunk", []string{"domain", "trunk_name"}, []string{"domain", "name"}, "trunks"},
		{&FlowRelease{}, "fk_flow_releases_version", []string{"domain", "flow_id", "active_version"}, []string{"domain", "flow_id", "version"}, "flows"},
		{&InboundRoute{}, "fk_inbound_routes_domain", []string{"domain"}, []string{"name"}, "domains"},
		{&InboundRoute{}, "fk_inbound_routes_flow", []string{"domain", "flow_id"}, []string{"domain", "flow_id"}, "flow_releases"},
		{&InboundRoute{}, "fk_inbound_routes_flow_version", []string{"domain", "flow_id", "flow_version"}, []string{"domain", "flow_id", "version"}, "flows"},
	}
	for _, check := range checks {
		s, err := schema.Parse(check.model, &sync.Map{}, schema.NamingStrategy{})
		if err != nil {
			t.Fatalf("parse %T: %v", check.model, err)
		}
		found := false
		for _, rel := range s.Relationships.Relations {
			c := rel.ParseConstraint()
			if c == nil || c.Name != check.constraint {
				continue
			}
			found = true
			if c.ReferenceSchema.Table != check.table {
				t.Fatalf("%s references table %s, want %s", check.constraint, c.ReferenceSchema.Table, check.table)
			}
			if len(c.ForeignKeys) != len(check.fk) || len(c.References) != len(check.ref) {
				t.Fatalf("%s fields = %d/%d", check.constraint, len(c.ForeignKeys), len(c.References))
			}
			for i := range check.fk {
				if c.ForeignKeys[i].DBName != check.fk[i] || c.References[i].DBName != check.ref[i] {
					t.Fatalf("%s field %d = %s->%s, want %s->%s",
						check.constraint, i, c.ForeignKeys[i].DBName, c.References[i].DBName, check.fk[i], check.ref[i])
				}
			}
		}
		if !found {
			t.Fatalf("missing constraint %s on %T", check.constraint, check.model)
		}
	}
}

func TestUserSchemaUniqueConstraints(t *testing.T) {
	s, err := schema.Parse(&User{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	checks := s.ParseCheckConstraints()
	if _, ok := checks["chk_users_username_lower"]; !ok {
		t.Fatalf("missing username lowercase check: %+v", checks)
	}
	indexes := map[string]bool{}
	for _, idx := range s.ParseIndexes() {
		indexes[idx.Name] = true
	}
	for _, name := range []string{"uk_users_username", "uk_users_domain_id", "uk_users_domain_primary_device"} {
		if !indexes[name] {
			t.Fatalf("missing index %s", name)
		}
	}
}
