package extended

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"sync"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/peterstace/simplefeatures/geom"
	db "modernc.org/sqlite"
)

func (my Dialect) PolygonFilter(ctx context.Context, db *sql.DB, table, column string) (catalog.PolygonPredicate, error) {
	var valid int
	if err := db.QueryRowContext(ctx, `SELECT 1 FROM pragma_table_xinfo(?,'main')
 WHERE name=? AND upper(type)='GEOJSON_POLYGON' AND EXISTS
 (SELECT 1 FROM pragma_function_list WHERE name='gql_polygon' AND narg=4)`, table, column).Scan(&valid); err != nil {
		return nil, fmt.Errorf("%s.%s requires GEOJSON_POLYGON and the extended SQLite driver: %w", table, column, err)
	}
	return polygonPredicate("Polygon"), nil
}

func polygonPredicate(kind string) catalog.PolygonPredicate {
	return func(op, col, param string) string {
		return "gql_polygon('" + kind + "','" + op + "'," + col + "," + param + ")"
	}
}

type polygonTest func(geom.Geometry) (bool, error)

// Prepare the constant operand rather than each stored row. Intersects and
// Overlaps cost fewer allocations on the direct geometry path.
func preparePolygon(op, param string) (polygonTest, error) {
	arg, err := geom.UnmarshalWKT(param)
	if err != nil {
		return nil, err
	}
	switch op {
	case "Intersects":
		return func(row geom.Geometry) (bool, error) { return geom.Intersects(row, arg), nil }, nil
	case "Overlaps":
		return func(row geom.Geometry) (bool, error) { return geom.Overlaps(row, arg) }, nil
	}
	p, err := geom.Prepare(arg)
	if err != nil {
		return nil, err
	}
	switch op {
	case "Contains":
		return p.Within, nil
	case "Covers":
		return p.CoveredBy, nil
	case "Within":
		return p.Contains, nil
	case "CoveredBy":
		return p.Covers, nil
	case "Touches":
		return p.Touches, nil
	}
	return nil, fmt.Errorf("unknown polygon operation %q", op)
}

type polygonKey struct{ op, param string }

// A prepared geometry builds indexes lazily. Lend each caller a private
// cache so unrelated connections never wait for a geometry operation.
var polygonCaches = sync.Pool{New: func() any {
	c, _ := simplelru.NewLRU[polygonKey, polygonTest](8, nil)
	return c
}}

func polygon(_ *db.FunctionContext, args []driver.Value) (driver.Value, error) {
	kind, _ := args[0].(string)
	op, _ := args[1].(string)
	param, ok := args[3].(string)
	if !ok {
		return nil, nil
	}
	var raw []byte
	switch x := args[2].(type) {
	case []byte:
		raw = x
	case string:
		raw = []byte(x)
	default:
		return nil, nil
	}
	if len(raw) == 0 {
		return nil, nil
	}
	shape, err := geom.UnmarshalGeoJSON(raw)
	if err != nil || shape.Type().String() != kind || shape.IsEmpty() || shape.CoordinatesType() != geom.DimXY {
		return nil, nil
	}
	min, max, valid := shape.Envelope().MinMaxXYs()
	if !valid || min.X < -180 || max.X > 180 || min.Y < -90 || max.Y > 90 {
		return nil, nil
	}
	polygons := polygonCaches.Get().(*simplelru.LRU[polygonKey, polygonTest])
	defer polygonCaches.Put(polygons)
	k := polygonKey{op, param}
	test, ok := polygons.Get(k)
	if !ok {
		test, err = preparePolygon(op, param)
		if err != nil {
			return nil, err
		}
		if len(param) <= 65536 {
			polygons.Add(k, test)
		}
	}
	return test(shape)
}
