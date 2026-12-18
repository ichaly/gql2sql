package gql2sql

import (
	"database/sql"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestScanRowsLifetime(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, tc := range []struct {
		name, query string
		stop, fail  bool
	}{
		{"early return", "SELECT 42 UNION ALL SELECT 43", true, false},
		{"conversion", "SELECT 42 UNION ALL SELECT 'invalid'", false, true},
		{"driver", "SELECT 42 UNION ALL SELECT abs(-9223372036854775808)", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var value, rows, failures int
			for err := range scanRows(t.Context(), db, tc.query, nil, &value) {
				if err != nil {
					failures++
					continue
				}
				if value != 42 {
					t.Fatalf("unexpected value %d", value)
				}
				rows++
				if tc.stop {
					break
				}
			}
			if rows != 1 || failures > 1 || (failures == 1) != tc.fail || db.Stats().InUse != 0 {
				t.Fatalf("rows=%d errors=%d connections=%d", rows, failures, db.Stats().InUse)
			}
		})
	}
}
