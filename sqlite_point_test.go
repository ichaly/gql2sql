package gql2sql_test

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
)

func TestSQLitePoint(t *testing.T) {
	db := database(t, extended.Driver, filepath.Join(t.TempDir(), "points.db"))
	exec(t, db, `CREATE TABLE products(id INTEGER PRIMARY KEY,tenant TEXT, name TEXT, pos GEOJSON_POINT);
 INSERT INTO products VALUES
 (1,'A','east','{"type":"Point","coordinates":[1,0]}'),
 (2,'A','edge','{"type":"Point","coordinates":[2,0]}'),
 (3,'B','other','{"type":"Point","coordinates":[1,0]}'),
 (4,'A','missing',NULL),(5,'A','invalid','broken'),
 (6,'A','boolean','{"type":"Point","coordinates":[true,0]}'),
 (7,'A','not a point','{"type":"LineString","coordinates":[1,0]}'),
 (8,'A','range','{"type":"Point","coordinates":[361,0]}')`)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	cfg := configured()
	cfg.OnError = func(_ context.Context, err error) { t.Error(err) }
	cfg.Resources[0].Point = "name"
	d := extended.Dialect{}
	if _, err := engine.New(ctx, db, d, *cfg); err == nil {
		t.Fatal("accepted TEXT geometry")
	}
	cfg.Resources[0].Point = "pos"
	type deny struct{}
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if ctx.Value(deny{}) == true && slices.Contains(a.Fields(), "pos") {
			return engine.Grant{}, errors.New("denied")
		}
		return policy(ctx, a)
	}
	e := setup(t, db, d, cfg)
	conn, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	const shape = "{rings:[[{longitude:0,latitude:-1},{longitude:2,latitude:-1},{longitude:2,latitude:1},{longitude:0,latitude:1},{longitude:0,latitude:-1}]]}"
	const query = "{products(where:{pointWithinPolygon:" + shape + "}){id}}"
	checkSpecClient(t, e, map[string][]string{"pointPolygon": {"", "", query, "{}"}}, "pointPolygon")
	// The WGS84 equatorial distance for one degree is pi * 6378137 / 180.
	for where, want := range map[string]string{
		"pointWithinPolygon:" + shape:                     "[map[id:1]]",
		"not:{pointWithinPolygon:" + shape + "}":          "[map[id:2]]",
		"pointTouchesPolygon:" + shape:                    "[map[id:2]]",
		"pointCoveredByPolygon:" + shape:                  "[map[id:1] map[id:2]]",
		"inside:{west:0,south:-1,east:2,north:1}":         "[map[id:1]]",
		"not:{inside:{west:0,south:-1,east:2,north:1}}":   "[map[id:2]]",
		"near:{longitude:1,latitude:0,meters:0}":          "[map[id:1]]",
		"near:{longitude:0,latitude:0,meters:111319.49}":  "[]",
		"near:{longitude:0,latitude:0,meters:111319.491}": "[map[id:1]]",
	} {
		c := &counting{Runner: db}
		got := success(t, e.ExecuteOn(ctx, c, "{products(where:{"+where+"}){id}}", "", nil))
		if fmt.Sprint(got["products"]) != want || c.queries.Load() != 1 {
			t.Fatal(where, got, c.queries.Load())
		}
	}
	for q, user := range map[string]context.Context{
		"{products(where:{inside:{west:0,south:-1,east:2,north:1}}){id}}": context.WithValue(ctx, deny{}, true),
		"{products(where:{near:{longitude:1,latitude:0,meters:0}}){id}}":  context.WithValue(ctx, deny{}, true),
		query: context.WithValue(ctx, deny{}, true),
		"{products(where:{pointCoveredByPolygon:{rings:[]}}){id}}": ctx,
		"{products(where:{containsPolygon:" + shape + "}){id}}":    ctx,
		"{products{pos}}": ctx,
		"{products(where:{near:{longitude:0,latitude:0,meters:-1}}){id}}": ctx,
	} {
		c := &counting{Runner: db}
		if r := e.ExecuteOn(user, c, q, "", nil); len(r.Errors) == 0 || c.queries.Load() != 0 {
			t.Fatal(q, r.Errors)
		}
	}
}
