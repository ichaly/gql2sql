package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	gql "github.com/gql-go/graphql"
)

func TestArrayContract(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := context.WithValue(t.Context(), identity{}, "A")
		kind, invalid := "JSON", `'[null]'`
		_, native := d.(postgres.Dialect)
		if native {
			kind, invalid = "VARCHAR[]", "ARRAY[NULL]::varchar[]"
		}
		exec(t, db, "CREATE TABLE lists(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),items "+kind+" NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE lists") })
		exec(t, db, "INSERT INTO lists VALUES(1,'A',"+invalid+")")
		config := func(a map[string]engine.Array) engine.Config {
			return engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "lists", Arrays: a}}}}
		}
		for _, bad := range []map[string]engine.Array{
			{"items": {Type: gql.Float}}, {"items": {Type: gql.String, Table: "missing"}}, {"id": {Type: gql.Int}}, {"missing": {Type: gql.String}},
		} {
			if _, err := engine.New(ctx, db, d, config(bad)); err == nil {
				t.Fatal("invalid array accepted")
			}
		}
		fields := map[string]engine.Array{"items": {Type: gql.String}}
		if native {
			delete(fields, "items")
		}
		cfg := config(fields)
		e := setup(t, db, d, &cfg)
		fields["items"] = engine.Array{Type: gql.Int}
		for _, doc := range []string{`{lists{items}}`, `mutation{lists(id:1,update:{items:null}){id}}`, `mutation{lists(insert:{id:2}){id}}`} {
			if len(e.Execute(ctx, doc, "", nil).Errors) == 0 {
				t.Fatal(doc)
			}
		}
		value := []any{"a,b", "中文", "'", ""}
		data := success(t, e.Execute(ctx, `mutation($v:[String!]!){lists(id:1,update:{items:$v}){items}}`, "", map[string]any{"v": value}))
		got, _ := json.Marshal(data)
		if string(got) != `{"lists":[{"items":["a,b","中文","'",""]}]}` {
			t.Fatal(string(got))
		}
		data = success(t, e.Execute(ctx, `{lists(where:{items:{overlaps:["a,b"]}}){id}}`, "", nil))
		got, _ = json.Marshal(data)
		if string(got) != `{"lists":[{"id":"1"}]}` {
			t.Fatal(string(got))
		}
	})
}
