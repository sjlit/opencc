package model

import (
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestFlowRunStepSchemaIndexes(t *testing.T) {
	parsed, err := schema.Parse(&FlowRunStep{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	indexes := map[string][]string{}
	for _, index := range parsed.ParseIndexes() {
		fields := make([]string, 0, len(index.Fields))
		for _, option := range index.Fields {
			fields = append(fields, option.Field.Name)
		}
		indexes[index.Name] = fields
	}
	checks := map[string]string{
		"idx_flow_run_steps_run_seq":     "RunID,Seq",
		"idx_flow_run_steps_domain_call": "Domain,CallID,StartedAt",
		"idx_flow_run_steps_node_call":   "Node,CallID,StartedAt",
	}
	for name, want := range checks {
		got := strings.Join(indexes[name], ",")
		if got != want {
			t.Fatalf("index %s fields = %q, want %q", name, got, want)
		}
	}
	for _, field := range []string{"Domain", "Node", "CallID", "RunID", "Seq", "FlowID", "FlowVersion"} {
		if _, ok := parsed.FieldsByName[field]; !ok {
			t.Fatalf("field %q is missing", field)
		}
	}
}
