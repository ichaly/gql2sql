package graphjintest

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/gql-go/graphql/language/ast"
	"github.com/peterstace/simplefeatures/geom"
)

// The pinned schema uses untyped geometry for both "boundary" and "geom".
// Both columns refer to the single polygon source in this fixture.
func checkCompilerPolygons(t *testing.T, db, control *sql.DB, d database, cases inventory) {
	ctx := t.Context()
	qcode := compilerDocuments(t, cases, "core/internal/qcode/geo_test.go", 13)
	psql := compilerDocuments(t, cases, "core/internal/psql/geo_test.go", 12)
	const area = "POLYGON((-122.5 37.7,-122.3 37.7,-122.3 37.9,-122.5 37.9,-122.5 37.7))"
	const center = "POINT(-122.4194 37.7749)"
	shapes := []string{
		"POLYGON((-122.45 37.74,-122.4 37.74,-122.4 37.8,-122.45 37.8,-122.45 37.74))",
		"POLYGON((-122.4194 37.6,-122.39 37.6,-122.39 37.8,-122.4194 37.8,-122.4194 37.6))",
		"POLYGON((-122.6 37.7,-122.5 37.7,-122.5 37.8,-122.6 37.7))",
		"POLYGON((-122.2 37.6,-122 37.6,-122 37.8,-122.2 37.6))",
		area,
	}
	col := map[string]string{"postgres": "geometry(Polygon,4326)", "mysql": "POLYGON SRID 4326", "sqlite": "GEOJSON_POLYGON"}[d.name]
	if _, err := db.Exec("CREATE TABLE geo_regions(id INTEGER PRIMARY KEY,name VARCHAR(20),boundary " + col + ")"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE geo_regions")
	var seed []string
	for i, wkt := range shapes {
		name := fmt.Sprintf("Area %d", i+1)
		seed = append(seed, fmt.Sprintf("(%d,'%s',ST_GeomFromText('%s',4326))", i+1, name, wkt))
		value := wkt
		arg := "ST_GeomFromText($1,4326)"
		switch d.name {
		case "mysql":
			arg = "ST_GeomFromText(?,4326,'axis-order=long-lat')"
		case "sqlite":
			arg = "?"
			shape, err := geom.UnmarshalWKT(wkt)
			if err != nil {
				t.Fatal(err)
			}
			data, err := shape.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			value = string(data)
		}
		if _, err := db.Exec(fmt.Sprintf("INSERT INTO geo_regions VALUES(%d,'%s',%s)", i+1, name, arg), value); err != nil {
			t.Fatal(err)
		}
	}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "geo_regions", PublicName: "locations", Fields: []string{"id", "name"}, Polygon: "boundary"}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	oracle := compilerRows(t, control)
	for _, tc := range []struct {
		a, b, count int
		op, wkt     string
	}{
		{90, 53, 2, "Contains", center},
		{134, 81, 4, "Intersects", area},
		{199, 109, 1, "Touches", center},
		{220, 122, 1, "Overlaps", area},
		{243, 137, 2, "CoveredBy", area},
		{266, 152, 3, "Covers", center},
	} {
		sqlText := "WITH areas(id,name,g) AS (VALUES " + strings.Join(seed, ",") + ") SELECT id,name FROM areas WHERE ST_" + tc.op + "(g,ST_GeomFromText('" + tc.wkt + "',4326)) ORDER BY id"
		want := row{"locations": oracle(sqlText, tc.count, "id", "name")}
		for _, doc := range []string{qcode[tc.a], psql[tc.b]} {
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(doc, err)
			}
			checkListResult(t, db, api, doc, q, nil, want)
		}
	}
	for op, count := range map[string]int{"contains": 1, "covers": 1, "touches": 1, "within": 2} {
		doc := "{locations(where:{boundary:{st_" + op + ":{polygon:[[-122.5,37.7],[-122.3,37.7],[-122.3,37.9],[-122.5,37.9],[-122.5,37.7]]}}},order_by:{id:asc}){id name}}"
		q, err := schema.explicit(doc, nil)
		if err != nil {
			t.Fatal(err)
		}
		sql := "WITH areas(id,name,g) AS (VALUES " + strings.Join(seed, ",") + ") SELECT id,name FROM areas WHERE ST_" + op + "(g,ST_GeomFromText('" + area + "',4326)) ORDER BY id"
		checkListResult(t, db, api, doc, q, nil, row{"locations": oracle(sql, count, "id", "name")})
	}
}

// The operand and the published column determine the direction of the predicate.
func polygonOperator(fields []schemaField, arg *ast.ObjectField) string {
	op := arg.Name.Value
	if objectValues(arg.Value, "point") != nil {
		return map[string]string{"st_contains": "containsPoint", "st_covers": "coversPoint", "st_intersects": "coversPoint", "st_touches": "touchesPoint"}[op]
	}
	if _, ok := findField(fields, "pointWithinPolygon"); ok {
		return map[string]string{"st_within": "pointWithinPolygon", "st_coveredby": "pointCoveredByPolygon", "st_intersects": "pointCoveredByPolygon", "st_touches": "pointTouchesPolygon"}[op]
	}
	return map[string]string{"st_contains": "containsPolygon", "st_covers": "containsPolygon", "st_touches": "touchesPolygon", "st_intersects": "intersectsPolygon", "st_overlaps": "overlapsPolygon", "st_coveredby": "coveredByPolygon", "st_within": "coveredByPolygon"}[op]
}

func polygonOperand(v ast.Value) ast.Value {
	coord := func(v ast.Value) ast.Value {
		pair, ok := v.(*ast.ListValue)
		if !ok || len(pair.Values) != 2 {
			return nil
		}
		return ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{
			ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: "longitude"}), Value: pair.Values[0]}),
			ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: "latitude"}), Value: pair.Values[1]}),
		}})
	}
	if point := objectValues(v, "point"); point != nil {
		return coord(point["point"])
	}
	var rings *ast.ListValue
	if area := objectValues(v, "polygon"); area != nil {
		rings = ast.NewListValue(&ast.ListValue{Values: []ast.Value{area["polygon"]}})
	} else {
		obj := objectValues(objectValues(v, "geometry")["geometry"], "type", "coordinates")
		kind, ok := obj["type"].(*ast.StringValue)
		if !ok || kind.Value != "Polygon" {
			return nil
		}
		rings, _ = obj["coordinates"].(*ast.ListValue)
	}
	if rings == nil {
		return nil
	}
	for _, r := range rings.Values {
		ring, ok := r.(*ast.ListValue)
		if !ok {
			return nil
		}
		for j, p := range ring.Values {
			pt := coord(p)
			if pt == nil {
				return nil
			}
			ring.Values[j] = pt
		}
	}
	return wrapInput("rings", rings)
}
