package extended

import (
	"context"
	"database/sql"
	"fmt"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/tidwall/geodesic"
)

func distance(x, y, lon, lat float64) float64 {
	var meters float64
	geodesic.WGS84.Inverse(y, x, lat, lon, &meters, nil, nil)
	return meters
}

// PointFilters accepts two-dimensional GeoJSON Point objects. Keep the raw
// geometry out of discovery by requiring a dedicated SQLite declared type.
func (my Dialect) PointFilters(ctx context.Context, db *sql.DB, table, column string) (*catalog.PointFilters, error) {
	var valid int
	if err := db.QueryRowContext(ctx, `SELECT 1 FROM pragma_table_xinfo(?,'main')
 WHERE name=? AND upper(type)='GEOJSON_POINT' AND EXISTS
 (SELECT 1 FROM pragma_function_list WHERE name='gql_wgs84_distance' AND narg=4) AND EXISTS
 (SELECT 1 FROM pragma_function_list WHERE name='gql_polygon' AND narg=4)`, table, column).Scan(&valid); err != nil {
		return nil, fmt.Errorf("%s.%s requires GEOJSON_POINT and the extended SQLite driver: %w", table, column, err)
	}
	// CASE shields JSON extraction from malformed text. Invalid or missing
	// geometry stays NULL under negation, like a NULL spatial column.
	predicate := func(test func(string, string, []string) string) func(string, []string) string {
		return func(col string, args []string) string {
			x, y := "json_extract("+col+",'$.coordinates[0]')", "json_extract("+col+",'$.coordinates[1]')"
			return fmt.Sprintf(`(CASE WHEN json_valid(%[1]s) THEN CASE WHEN
 json_extract(%[1]s,'$.type')='Point' AND json_array_length(%[1]s,'$.coordinates')=2
 AND json_type(%[1]s,'$.coordinates[0]') IN ('real','integer')
 AND json_type(%[1]s,'$.coordinates[1]') IN ('real','integer')
 AND %[2]s BETWEEN -180 AND 180 AND %[3]s BETWEEN -90 AND 90
 THEN %[4]s END END)`, col, x, y, test(x, y, args))
		}
	}
	return &catalog.PointFilters{
		Polygon: polygonPredicate("Point"),
		Inside: predicate(func(x, y string, a []string) string {
			return x + ">" + a[0] + " AND " + y + ">" + a[1] + " AND " + x + "<" + a[2] + " AND " + y + "<" + a[3]
		}),
		Near: predicate(func(x, y string, a []string) string {
			// JSON integers must reach the SQLite callback as FLOAT.
			return "gql_wgs84_distance(CAST(" + x + " AS REAL),CAST(" + y + " AS REAL)," + a[0] + "," + a[1] + ")<=" + a[2]
		}),
	}, nil
}
