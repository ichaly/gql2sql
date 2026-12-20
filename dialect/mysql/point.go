package mysql

import (
	"context"
	"database/sql"
	"fmt"

	"gitee.com/ichaly/gql2sql/catalog"
)

// PointFilters requires the column itself to enforce WGS84.
func (my Dialect) PointFilters(ctx context.Context, db *sql.DB, table, column string) (*catalog.PointFilters, error) {
	if err := my.geometry(ctx, db, table, column, "point"); err != nil {
		return nil, err
	}
	return &catalog.PointFilters{Polygon: polygonPredicate, Inside: func(col string, b []string) string {
		// Compare coordinates, not geodesic edges between polygon vertices.
		x, y := "ST_Longitude("+col+")", "ST_Latitude("+col+")"
		return "(" + x + ">" + b[0] + " AND " + y + ">" + b[1] + " AND " + x + "<" + b[2] + " AND " + y + "<" + b[3] + ")"
	}, Near: func(col string, a []string) string {
		// POINT takes X/Y even though 4326 WKT defaults to latitude first.
		center := "ST_SRID(POINT(COALESCE(NULLIF(" + a[0] + ",-180),180)," + a[1] + "),4326)"
		return "ST_Distance(" + col + "," + center + ")<=" + a[2]
	}}, nil
}

func (my Dialect) geometry(ctx context.Context, db *sql.DB, table, column, kind string) error {
	var valid int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM information_schema.columns
 WHERE table_schema=DATABASE() AND table_name=? AND column_name=? AND data_type=? AND srs_id=4326`, table, column, kind).Scan(&valid)
	if err != nil {
		return fmt.Errorf("%s.%s requires %s SRID 4326: %w", table, column, kind, err)
	}

	return nil
}
func (my Dialect) PolygonFilter(ctx context.Context, db *sql.DB, table, column string) (catalog.PolygonPredicate, error) {
	if err := my.geometry(ctx, db, table, column, "polygon"); err != nil {
		return nil, err
	}
	return polygonPredicate, nil
}

func polygonPredicate(op, col, param string) string {
	// For a point, coverage is intersection. For two valid non-empty
	// polygons, containment implies an interior intersection.
	switch op {
	case "Covers":
		op = "Intersects"
	case "CoveredBy":
		op = "Within"
	}
	return "ST_" + op + "(ST_GeomFromWKB(ST_AsWKB(" + col + ",'axis-order=long-lat')),ST_GeomFromText(" + param + "))"
}
