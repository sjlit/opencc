package model

import (
	"strings"
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

func TestCDRQueueAttemptSchemaHasTimeIndex(t *testing.T) {
	parsed, err := schema.Parse(&CDRQueueAttempt{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatal(err)
	}
	for _, index := range parsed.ParseIndexes() {
		if index.Name != "idx_cdr_queue_attempts_domain_enqueued" {
			continue
		}
		var fields []string
		for _, option := range index.Fields {
			fields = append(fields, option.Field.Name)
		}
		if strings.Join(fields, ",") != "Domain,EnqueuedEpoch" {
			t.Fatalf("unexpected index fields: %v", fields)
		}
		return
	}
	t.Fatal("missing idx_cdr_queue_attempts_domain_enqueued")
}
