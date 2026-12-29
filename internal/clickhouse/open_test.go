package clickhouse

import (
	"context"
	"strings"
	"testing"
)

func TestOpenValidatesOptionsBeforeConnecting(t *testing.T) {
	if _, _, err := Open(context.Background(), Options{}); err == nil || !strings.Contains(err.Error(), "dsn is required") {
		t.Fatalf("missing dsn err=%v", err)
	}
	if _, _, err := Open(context.Background(), Options{DSN: "clickhouse://localhost:9000/default", Timezone: "Not/AZone"}); err == nil || !strings.Contains(err.Error(), "load clickhouse timezone") {
		t.Fatalf("invalid timezone err=%v", err)
	}
}
