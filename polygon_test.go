package gql2sql_test

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
)

func TestPolygon(t *testing.T) {
	db := database(t, extended.Driver, ":memory:")
	db.SetMaxOpenConns(1)
	exec(t, db, `CREATE TABLE zones(id INTEGER PRIMARY KEY,tenant TEXT,boundary GEOJSON_POLYGON);
 INSERT INTO zones VALUES
 (1,'A','{"type":"Polygon","coordinates":[[[0,0],[6,0],[6,6],[0,6],[0,0]],[[2,2],[2,4],[4,4],[4,2],[2,2]]]}'),
 (2,'A','{"type":"Polygon","coordinates":[[[2,2],[4,2],[4,4],[2,4],[2,2]]]}'),
 (3,'B','{"type":"Polygon","coordinates":[[[0,0],[6,0],[6,6],[0,6],[0,0]]]}'),
 (4,'A',NULL),(5,'A','broken'),(6,'A','{"type":"Point","coordinates":[1,1]}'),
 (7,'A','{"type":"Polygon","coordinates":[[[0,0],[181,0],[181,6],[0,0]]]}')`)
	ctx := t.Context()
	blocked := false
	cfg := engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "zones", Tenant: "tenant", Fields: []string{"id"}, Polygon: "boundary"}}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if blocked && slices.Contains(a.Filters, "boundary") {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		return engine.Grant{Tenant: "A"}, nil
	}}
	d := extended.Dialect{}
	e := setup(t, db, d, &cfg)
	checkOperationGuide(t, e, "zones")
	type row = map[string]any
	c := &counting{Runner: db}
	query := func(filter string) string { return "{zones(where:{" + filter + "}){id}}" }
	for _, tc := range []struct{ filter, want string }{
		{"containsPoint:{longitude:3,latitude:3}", `[{"id":2}]`},
		{"not:{containsPoint:{longitude:3,latitude:3}}", `[{"id":1}]`},
		{"coversPoint:{longitude:2,latitude:3}", `[{"id":1},{"id":2}]`},
		{"touchesPoint:{longitude:2,latitude:3}", `[{"id":1},{"id":2}]`},
		{"containsPoint:{longitude:2,latitude:3}", "[]"},
		{"touchesPoint:{longitude:0,latitude:3}", `[{"id":1}]`},
	} {
		before := c.queries.Load()
		r := success(t, e.ExecuteOn(ctx, c, query(tc.filter), "", nil))
		got, _ := json.Marshal(r["zones"])
		if string(got) != tc.want || c.queries.Load() != before+1 {
			t.Fatal(tc, string(got))
		}
	}
	const q = `query($shape:ZonesPolygon!){zones(where:{intersectsPolygon:$shape}){id}}`
	point := func(x, y int) row { return row{"longitude": x, "latitude": y} }
	a, b, h, k := point(0, 0), point(1, 0), point(1, 1), point(0, 1)
	beforeValid := c.queries.Load()
	good := row{"shape": row{"rings": [][]row{{a, b, h, k, a}}}}
	data := success(t, e.ExecuteOn(ctx, c, q, "", good))
	got, _ := json.Marshal(data["zones"])
	if string(got) != `[{"id":1}]` || c.queries.Load() != beforeValid+1 {
		t.Fatal(string(got))
	}
	for _, ring := range [][]row{{}, {a, b, h}, {a, b, h, k}, {a, h, b, k, a}, {a, b, point(181, 1), a}, {a, b, point(1, 91), a}} {
		before := c.queries.Load()
		r := e.ExecuteOn(ctx, c, q, "", row{"shape": row{"rings": [][]row{ring}}})
		if len(r.Errors) != 1 || r.Errors[0].Message != "invalid WGS84 geometry" || r.Data != nil || c.queries.Load() != before {
			t.Fatal(ring, r.Data, r.Errors)
		}
	}
	blocked = true
	before := c.queries.Load()
	r := e.ExecuteOn(ctx, c, query("coversPoint:{longitude:1,latitude:1}"), "", nil)
	if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil || c.queries.Load() != before {
		t.Fatal(r.Data, r.Errors)
	}
	cfg.Resources[0].Polygon = "tenant"
	if _, err := engine.New(ctx, db, d, cfg); err == nil || !strings.Contains(err.Error(), "GEOJSON_POLYGON") {
		t.Fatal(err)
	}
}

func BenchmarkPolygon(b *testing.B) {
	db := database(b, extended.Driver, ":memory:")
	db.SetMaxOpenConns(1)
	exec(b, db, `CREATE TABLE zones(id INTEGER PRIMARY KEY,boundary GEOJSON_POLYGON);
 WITH RECURSIVE n(x) AS (SELECT 0 UNION ALL SELECT x+1 FROM n WHERE x<9)
 INSERT INTO zones SELECT a.x+10*c.x+1,
 json_object('type','Polygon','coordinates',json_array(json_array(
 json_array(a.x,c.x),json_array(a.x+1,c.x),json_array(a.x+1,c.x+1),json_array(a.x,c.x+1),json_array(a.x,c.x))))
 FROM n a CROSS JOIN n c`)
	api := setup(b, db, extended.Dialect{}, &engine.Config{Resources: []engine.Resource{{Table: "zones", Fields: []string{"id"}, Polygon: "boundary"}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	const doc = `{zones(where:{coversPoint:{longitude:2.5,latitude:3.5}}){id}}`
	c := &counting{Runner: db}
	for b.Loop() {
		rows := success(b, api.ExecuteOn(b.Context(), c, doc, "", nil))["zones"].([]any)
		if len(rows) != 1 || rows[0].(map[string]any)["id"] != "33" {
			b.Fatal(rows)
		}
	}
	if int(c.queries.Load()) != b.N {
		b.Fatal(c.queries.Load(), b.N)
	}
	b.ReportMetric(1, "SQL/op")
}
