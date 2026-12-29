package sqlstore

import (
	"errors"
	"testing"

	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/sjlit/opencc/internal/cdr"
)

func TestMapCDRWriteErrorPermanent(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"mysql data too long", &mysqldriver.MySQLError{Number: 1406}, true},
		{"mysql transient", &mysqldriver.MySQLError{Number: 1205}, false},
		{"pg data exception", &pgconn.PgError{Code: "22001"}, true},
		{"pg not null", &pgconn.PgError{Code: "23502"}, true},
		{"pg deadlock", &pgconn.PgError{Code: "40P01"}, false},
		{"generic", errors.New("temporary"), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := errors.Is(mapCDRWriteError(tc.err), cdr.ErrPermanent)
			if got != tc.want {
				t.Fatalf("permanent=%v, want %v (err=%v)", got, tc.want, mapCDRWriteError(tc.err))
			}
		})
	}
	if mapCDRWriteError(nil) != nil {
		t.Fatal("nil error must remain nil")
	}
}
