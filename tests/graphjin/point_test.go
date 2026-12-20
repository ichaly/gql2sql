package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
)

func checkPoints(t *testing.T, db *sql.DB, d database, cases inventory) {
	ctx := t.Context()
	if d.name == "sqlite" {
		// Retain the five upstream IDs, city names and coordinate pairs.
		data, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), "tests", "sqlite_spatialite.sql"))
		if err != nil {
			t.Fatal(err)
		}
		_, values, ok := strings.Cut(string(data), "INSERT INTO locations (id, name, geom) VALUES")
		if !ok || strings.Count(values, "MakePoint(") != 5 {
			t.Fatal("unexpected spatial fixture")
		}
		db, err = sql.Open(extended.Driver, ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		values = strings.NewReplacer("MakePoint(", "json_object('type','Point','coordinates',json_array(", ", 4326)", "))").Replace(values)
		if _, err = db.ExecContext(ctx, "CREATE TABLE locations(id INTEGER PRIMARY KEY,name TEXT,geom GEOJSON_POINT); INSERT INTO locations VALUES"+values); err != nil {
			t.Fatal(err)
		}
		d.dialect = extended.Dialect{}
	}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "locations", Fields: []string{"id", "name"}, Point: "geom"}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	control, err := sql.Open("pgx", os.Getenv("GRAPHJIN_TEST_POSTGRES"))
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	t.Run("compiler", func(t *testing.T) { checkCompilerPoints(t, db, control, d, cases) })
	t.Run("polygons", func(t *testing.T) { checkCompilerPolygons(t, db, control, d, cases) })
	for suffix, condition := range map[string]string{
		"Contains": "ST_Within(geom,ST_MakeEnvelope(-122.5,37.7,-122.3,37.85,4326))",
		"Filter":   "ST_Distance(geom::geography,ST_SetSRID(ST_Point(-122.4,37.8),4326)::geography)<=10000",
	} {
		fn := "Example_queryWithGeo" + suffix
		s := explicitSample(t, schema, cases, fn)
		var want []byte
		if err = control.QueryRowContext(ctx, "SELECT json_build_object('locations',json_agg(r ORDER BY id)) FROM (SELECT id,name FROM locations WHERE "+condition+") r").Scan(&want); err != nil {
			t.Fatal(err)
		}
		if v := result(want, nil, s.want); v.status != "matched" {
			t.Fatal(fn, v, string(want))
		}
		c := &queryCounter{Runner: db}
		r := api.ExecuteOn(ctx, c, s.query, "", s.vars)
		got, err := json.Marshal(r.Data)
		if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" || c.statements != 1 {
			t.Fatal(fn, s.query, r.Errors, v, string(got), c.statements)
		}
		cases.verified(t, fn)
	}
}

// Use points on both sides of each radius, including a rectangle boundary.
// Keep an independent PostGIS oracle for all three storage formats.
func checkCompilerPoints(t *testing.T, db, control *sql.DB, d database, cases inventory) {
	ctx := t.Context()
	qcode := compilerDocuments(t, cases, "core/internal/qcode/geo_test.go", 13)
	psql := compilerDocuments(t, cases, "core/internal/psql/geo_test.go", 12)
	const data = `(1,'San Francisco',-122.4194,37.7749),(2,'Port',-122.4194,37.80),(3,'San Hill',-122.4194,37.84),(4,'San Shore',-122.4194,37.86),(5,'Edge',-122.5,37.8),(6,'San Far',-122.4194,38.0)`
	const seed = "WITH points(id,name,x,y) AS (VALUES " + data + ") "
	col := map[string]string{"postgres": "geometry(Point,4326)", "mysql": "POINT SRID 4326", "sqlite": "GEOJSON_POINT"}[d.name]
	if _, err := db.Exec("CREATE TABLE geo_locations(id INTEGER PRIMARY KEY,name VARCHAR(40),geom " + col + ")"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE geo_locations")
	point := map[string]string{"postgres": "ST_SetSRID(ST_Point(x,y),4326)", "mysql": "ST_SRID(POINT(x,y),4326)", "sqlite": "json_object('type','Point','coordinates',json_array(x,y))"}[d.name]
	source := seed
	if d.name == "mysql" {
		source = strings.Replace(seed, data, strings.ReplaceAll(data, "(", "ROW("), 1)
	}
	if _, err := db.Exec("INSERT INTO geo_locations " + source + "SELECT id,name," + point + " FROM points"); err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "geo_locations", PublicName: "locations", Fields: []string{"id", "name"}, Point: "geom"}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	const distance = "ST_Distance(ST_SetSRID(ST_Point(x,y),4326)::geography,ST_SetSRID(ST_Point(-122.4194,37.7749),4326)::geography)<="
	oracle := compilerRows(t, control)
	for _, tc := range []struct {
		a, b, n   int
		condition string
	}{
		{22, 9, 1, distance + "1000"}, {43, 22, 4, distance + "8046.72"}, {64, 35, 1, distance + "1000"},
		{111, 66, 4, "ST_Within(ST_SetSRID(ST_Point(x,y),4326),ST_MakeEnvelope(-122.5,37.7,-122.3,37.9,4326))"},
		{157, 96, 2, distance + "5000"}, {178, 0, 1, distance + "1000"}, {287, 165, 3, "name LIKE 'San%' AND " + distance + "10000"},
	} {
		want := row{"locations": oracle(seed+"SELECT id,name FROM points WHERE "+tc.condition+" ORDER BY id", tc.n, "id", "name")}
		documents := []string{qcode[tc.a]}
		if tc.b != 0 {
			documents = append(documents, psql[tc.b])
		}
		for _, doc := range documents {
			if doc == "" {
				t.Fatal(tc)
			}
			var vars row
			if tc.a == 64 {
				doc = strings.NewReplacer("$loc: JSON!", "$longitude: Float!, $latitude: Float!", "point: $loc", "point: [$longitude, $latitude]").Replace(doc)
				vars = row{"longitude": -122.4194, "latitude": 37.7749, "radius": 1000}
			}
			q, err := schema.explicit(doc, vars)
			if err != nil {
				t.Fatal(doc, err)
			}
			checkListResult(t, db, api, doc, q, vars, want)
			if vars != nil {
				vars["radius"] = 5000
				checkListResult(t, db, api, doc, q, vars, row{"locations": oracle(seed+"SELECT id,name FROM points WHERE "+distance+"5000 ORDER BY id", 2, "id", "name")})
			}
		}
	}
	// The notch excludes point 4. The hole excludes point 2 and its rim touches point 3.
	const area = `{geometry:{type:"Polygon",coordinates:[
		[[-122.5,37.7],[-122.3,37.7],[-122.3,37.85],[-122.45,37.85],[-122.45,37.9],[-122.5,37.9],[-122.5,37.7]],
		[[-122.43,37.79],[-122.43,37.84],[-122.40,37.84],[-122.40,37.79],[-122.43,37.79]]
	]}}`
	const shape = "ST_GeomFromText('POLYGON((-122.5 37.7,-122.3 37.7,-122.3 37.85,-122.45 37.85,-122.45 37.9,-122.5 37.9,-122.5 37.7),(-122.43 37.79,-122.43 37.84,-122.40 37.84,-122.40 37.79,-122.43 37.79))',4326)"
	for _, tc := range []struct {
		op string
		n  int
	}{{"within", 1}, {"coveredby", 3}, {"touches", 2}, {"intersects", 3}} {
		doc := "{locations(where:{geom:{st_" + tc.op + ":" + area + "}},order_by:{id:asc}){id name}}"
		q, err := schema.explicit(doc, nil)
		if err != nil {
			t.Fatal(doc, err)
		}
		sql := seed + "SELECT id,name FROM points WHERE ST_" + tc.op + "(ST_SetSRID(ST_Point(x,y),4326)," + shape + ") ORDER BY id"
		checkListResult(t, db, api, doc, q, nil, row{"locations": oracle(sql, tc.n, "id", "name")})
	}
}
