package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// PointBounds verifies the PostGIS type and typmod before publishing the filter.
func (my Dialect) PointBounds(ctx context.Context, db *sql.DB, table, column string) (func(string, []string) string, error) {
	lookup, arg := my.lookup(table)
	var ns string
	err := db.QueryRowContext(ctx, `SELECT n.nspname FROM pg_attribute a
 JOIN pg_type t ON t.oid=a.atttypid
 JOIN pg_namespace n ON n.oid=t.typnamespace
 JOIN pg_extension e ON e.extnamespace=n.oid AND e.extname='postgis'
 WHERE a.attrelid=`+lookup+` AND a.attname=$2 AND NOT a.attisdropped
 AND t.typname='geometry' AND format_type(t.oid,a.atttypmod)=format_type(t.oid,NULL)||'(Point,4326)'`, arg, column).Scan(&ns)
	if err != nil {
		return nil, fmt.Errorf("%s.%s requires PostGIS geometry(Point,4326): %w", table, column, err)
	}
	prefix := my.Quote(ns) + "."
	return func(col string, bounds []string) string {
		return prefix + "ST_Contains(" + prefix + "ST_MakeEnvelope(" + strings.Join(bounds, ",") + ",4326)," + col + ")"
	}, nil
}
