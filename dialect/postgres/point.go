package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

// PointFilters verifies the PostGIS type and typmod before publishing the filter.
func (my Dialect) PointFilters(ctx context.Context, db *sql.DB, table, column string) (*catalog.PointFilters, error) {
	prefix, err := my.geometry(ctx, db, table, column, "Point")
	if err != nil {
		return nil, err
	}
	return &catalog.PointFilters{Polygon: polygonPredicate(prefix), Inside: func(col string, bounds []string) string {
		return prefix + "ST_Contains(" + prefix + "ST_MakeEnvelope(" + strings.Join(bounds, ",") + ",4326)," + col + ")"
	}, Near: func(col string, args []string) string {
		geography := "::" + prefix + "geography"
		point := prefix + "ST_SetSRID(" + prefix + "ST_MakePoint(" + args[0] + "," + args[1] + "),4326)"
		return prefix + "ST_DWithin(" + col + geography + "," + point + geography + "," + args[2] + ")"
	}}, nil
}

func (my Dialect) geometry(ctx context.Context, db *sql.DB, table, column, kind string) (string, error) {
	lookup, arg := my.lookup(table)
	var ns string
	err := db.QueryRowContext(ctx, `SELECT n.nspname FROM pg_attribute a
 JOIN pg_type t ON t.oid=a.atttypid
 JOIN pg_namespace n ON n.oid=t.typnamespace
 JOIN pg_extension e ON e.extnamespace=n.oid AND e.extname='postgis'
 WHERE a.attrelid=`+lookup+` AND a.attname=$2 AND NOT a.attisdropped
 AND t.typname='geometry' AND format_type(t.oid,a.atttypmod)=format_type(t.oid,NULL)||'('||$3::text||',4326)'`, arg, column, kind).Scan(&ns)
	if err != nil {
		return "", fmt.Errorf("%s.%s requires PostGIS geometry(%s,4326): %w", table, column, kind, err)
	}

	return my.Quote(ns) + ".", nil
}

func (my Dialect) PolygonFilter(ctx context.Context, db *sql.DB, table, column string) (catalog.PolygonPredicate, error) {
	prefix, err := my.geometry(ctx, db, table, column, "Polygon")
	if err != nil {
		return nil, err
	}
	return polygonPredicate(prefix), nil
}

func polygonPredicate(prefix string) catalog.PolygonPredicate {
	return func(op, col, param string) string {
		return prefix + "ST_" + op + "(" + col + "," + prefix + "ST_GeomFromText(" + param + ",4326))"
	}
}
