package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/sjlit/opencc/internal/config"
)

// TestMigrate runs against a disposable test database when OPENCC_TEST_DSN is
// set. It is intentionally skipped by default so unit tests do not mutate a
// shared development database.
func TestMigrate(t *testing.T) {
	dsn := os.Getenv("OPENCC_TEST_DSN")
	if dsn == "" {
		t.Skip("OPENCC_TEST_DSN is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	st, err := Open(ctx, config.Database{
		Driver:          "mysql",
		DSN:             dsn,
		MaxOpenConns:    2,
		MaxIdleConns:    1,
		ConnMaxLifetime: config.Duration{Duration: time.Minute},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err = st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err = st.DB().PingContext(ctx); err != nil {
		t.Fatal(err)
	}
}
