package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	gql "github.com/gql-go/graphql"
)

// The upstream fixture creates its own JSONB tables and prints literal output
// on other databases. Use those six rows on all three, with independent typed
// columns for the control queries. Do not expose the control columns.
func checkJSONKeys(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	kind := "JSON"
	if _, pg := d.(postgres.Dialect); pg {
		kind = "JSONB"
	}
	for _, table := range []string{"json_key_items", "json_merge_items"} {
		if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY,doc " + kind + " NOT NULL,rating DECIMAL(6,1),label VARCHAR(64))"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
	}
	const seed = `INSERT INTO json_key_items VALUES
 (1,'{"rank":10,"title":"Gamma, third"}',10,'Gamma, third'),
 (2,'{"rank":9,"title":"Alpha, first"}',9,'Alpha, first'),
 (3,'{"rank":25,"title":"Beta"}',25,'Beta'),
 (4,'{"title":"Delta"}',NULL,'Delta'),
 (5,'{"rank":1,"title":"Epsilon, fifth"}',1,'Epsilon, fifth'),
 (6,'{"rank":2.5,"title":"Alpha, second"}',2.5,'Alpha, second')`
	if _, err := db.Exec(seed); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO json_merge_items(id,doc) VALUES(1,'{"rank":1,"title":"Kept"}')`); err != nil {
		t.Fatal(err)
	}
	cfg := engine.Config{NumericScalars: true, Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	for _, table := range []string{"json_key_items", "json_merge_items"} {
		r := fixtureResource(cfg.Discovery, table)
		r.Fields = []string{"id", "doc"}
		r.JSONKeys = fixtureJSONKeys(table)
	}
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	ids := func(sql string) []row {
		t.Helper()
		rows, err := db.QueryContext(ctx, "SELECT id FROM json_key_items "+sql)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		out := []row{}
		for rows.Next() {
			var id int
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, row{"id": id})
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const prefix = "Example_queryJSONKey"
	for suffix, control := range map[string]string{"NumericFilter": "WHERE rating>8 ORDER BY id", "OrderBy": "ORDER BY rating IS NULL,rating DESC,id", "Aggregate": ""} {
		fn := prefix + suffix
		op := explicitSample(t, schema, cases, fn)
		var expected []row
		if control != "" {
			expected = ids(control)
		} else {
			var n int
			var total float64
			if err := db.QueryRowContext(ctx, "SELECT COUNT(rating),SUM(rating) FROM json_key_items").Scan(&n, &total); err != nil {
				t.Fatal(err)
			}
			expected = []row{{"ranked": n, "total": total}}
		}
		want := row{"json_key_items": expected}
		b, err := json.Marshal(want)
		if v := result(b, err, op.want); v.status != "matched" {
			t.Fatal(fn, v)
		}
		checkListResult(t, db, api, fn, op.query, op.vars, want)
		cases.verified(t, fn)
	}
	for suffix, controls := range map[string][]string{
		"NumericListFilters":   {"rating<>9", "rating IN (9,25)", "rating NOT IN (9,25)"},
		"NullAndListVariables": {"rating IS NULL", "rating IS NOT NULL", "label IN ('Alpha, first','Beta')", "label NOT IN ('Alpha, first','Beta')"},
	} {
		fn := prefix + suffix
		n := 0
		for _, s := range cases.samples {
			if s.function != fn || s.query == "" {
				continue
			}
			if n >= len(controls) {
				t.Fatal(fn, s.query)
			}
			vars := row{}
			if strings.Contains(s.query, "$titles") {
				vars["titles"] = []any{"Alpha, first", "Beta"}
			}
			doc, err := schema.explicit("query { json_key_items(where: "+s.query+", order_by: { id: asc }) { id } }", vars)
			if err != nil {
				t.Fatal(fn, s.query, err)
			}
			expected := ids("WHERE " + controls[n] + " ORDER BY id")
			checkListResult(t, db, api, fn, doc, vars, row{"json_key_items": expected})
			n++
		}
		if n != len(controls) {
			t.Fatal(fn, n)
		}
		cases.verified(t, fn)
	}
	const invalid = prefix + "OrderByRejectsBadKey"
	bad := explicitSample(t, schema, cases, invalid)
	counter := &queryCounter{Runner: db}
	denied := api.ExecuteOn(ctx, counter, bad.query, "", bad.vars)
	if len(denied.Errors) != 1 || !strings.Contains(denied.Errors[0].Message, `Argument "orderBy" has invalid value`) || denied.Data != nil || counter.statements != 0 {
		t.Fatal(invalid, denied, bad.query, counter.statements)
	}
	cases.verified(t, invalid)
	const page = prefix + "CursorPagination"
	pages := pageBridge{}
	vars := row{"cursor": ""}
	doc, err := schema.translate(cases.original(t, page).query, vars, pages, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		r := api.ExecuteOn(ctx, counter, doc, "", vars)
		if len(r.Errors) != 0 || counter.statements != i+1 {
			t.Fatal(page, r.Errors, counter.statements)
		}
		if err := pages.restore(r.Data); err != nil {
			t.Fatal(err)
		}
		data := r.Data.(row)
		cursor := data["json_key_items_cursor"]
		if (cursor == nil) != (i == 3) || cursor == vars["cursor"] {
			t.Fatal(page, i, cursor)
		}
		vars["cursor"] = cursor
		got, err := json.Marshal(data["json_key_items"])
		want, _ := json.Marshal(ids(fmt.Sprintf("ORDER BY label,id LIMIT 2 OFFSET %d", i*2)))
		if v := result(got, err, want); v.status != "matched" {
			t.Fatal(page, v, string(got))
		}
	}
	cases.verified(t, page)
	const merge = "Example_updateJSONColumnMerge"
	op := explicitSample(t, schema, cases, merge)
	r := api.Execute(ctx, op.query, "", op.vars)
	got, err := json.Marshal(r.Data)
	if v := result(got, err, []byte(`{"json_merge_items":[{"doc":{"rank":3,"title":"Kept"},"id":1}]}`)); len(r.Errors) != 0 || v.status != "matched" {
		t.Fatal(merge, r.Errors, v, string(got))
	}
	var stored []byte
	if err := db.QueryRowContext(ctx, "SELECT doc FROM json_merge_items WHERE id=1").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if v := result(stored, nil, []byte(`{"rank":3,"title":"Kept"}`)); v.status != "matched" {
		t.Fatal(merge, v)
	}
	cases.verified(t, merge)
}

func fixtureJSONKeys(table string) map[string]map[string]engine.JSONKey {
	rank := engine.JSONKey{Type: gql.Int}
	if table == "json_key_items" {
		rank = engine.JSONKey{Type: gql.Float, Aggregate: true}
	}
	return map[string]map[string]engine.JSONKey{"doc": {"rank": rank, "title": {Type: gql.String}}}
}
