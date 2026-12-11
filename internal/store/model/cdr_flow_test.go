package model

import (
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestCDRFlowSchemaIndexes(t *testing.T) {
	parsed, err := schema.Parse(&CDRFlow{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	indexes := make(map[string]struct{})
	for _, index := range parsed.ParseIndexes() {
		indexes[index.Name] = struct{}{}
	}
	for _, name := range []string{"idx_cdr_flows_domain_flow_started", "idx_cdr_flows_domain_call_start"} {
		if _, ok := indexes[name]; !ok {
			t.Fatalf("index %q is missing: %+v", name, indexes)
		}
	}
	for _, field := range []string{"FlowID", "FlowVersion"} {
		if _, ok := parsed.FieldsByName[field]; !ok {
			t.Fatalf("field %q is missing", field)
		}
	}
}
