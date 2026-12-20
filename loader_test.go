package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestPrivateLoaderKey(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE documents(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),private_data TEXT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE documents") })
		exec(t, db, "INSERT INTO documents VALUES(1,'A','abc'),(2,'A','abc'),(3,'A',NULL),(4,'B','xyz')")
		type access struct{}
		calls := 0
		loader := engine.Loader{Key: "private_data", Load: func(ctx context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
			calls++
			if !slices.Equal(keys, []string{"abc"}) {
				t.Fatal(keys)
			}
			return map[string]any{"abc": ctx.Value(access{})}, nil
		}}
		loaders := map[string]engine.Loader{"summary": loader, "preview": loader}
		cfg := engine.Config{Discovery: &engine.Discovery{Exclude: []string{"documents.private_data"}, Overrides: []engine.Resource{{Table: "documents", Loaders: loaders}}},
			Revision: func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return "same", nil },
			Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if slices.Contains(a.Reads, "summary") || slices.Contains(a.Reads, "preview") {
					if !slices.Contains(a.Reads, "private_data") || a.PublicField("private_data") != "" || !slices.Contains(slices.Collect(a.PublicFields(a.Reads)), "") {
						t.Fatal(a.Reads)
					}
					if a.CoversFields(a.Reads, map[string]bool{"summary": true, "": true, "*": true}) {
						t.Fatal("unmapped loader dependency covered")
					}
					if ctx.Value(access{}) == nil {
						return engine.Grant{}, errors.New("private")
					}
				}
				return engine.Grant{Tenant: "A"}, nil
			}}
		ctx := context.WithValue(t.Context(), access{}, "public")
		api := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		const doc = `{documents(orderBy:{id:asc}){summary other:summary}}`
		for _, q := range []string{doc, `{documents{privateData}}`, `{documents(where:{privateData:{eq:"abc"}}){id}}`, `{documents(orderBy:{privateData:asc}){id}}`, `mutation{documents(id:1,update:{privateData:"fake"}){id}}`} {
			if r := api.ExecuteOn(t.Context(), counter, q, "", nil); len(r.Errors) == 0 || counter.queries.Load()+counter.execs.Load() != 0 || calls != 0 {
				t.Fatal(q, r)
			}
		}
		const want = `{"documents":[{"other":"public","summary":"public"},{"other":"public","summary":"public"},{"other":null,"summary":null}]}`
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, counter, doc, "", nil)))
		if string(got) != want || calls != 1 || counter.queries.Load() != 1 {
			t.Fatal(string(got), calls, counter.queries.Load())
		}
		// The SQL revision cache may reuse private inputs, never the output
		// computed for a previous identity.
		for _, name := range []string{"public", "member"} {
			current := context.WithValue(t.Context(), access{}, name)
			rows := success(t, api.Execute(current, doc, "", nil))["documents"].([]any)
			if rows[0].(map[string]any)["summary"] != name {
				t.Fatal(rows)
			}
		}
		if r := api.Execute(t.Context(), doc, "", nil); len(r.Errors) == 0 || calls != 3 {
			t.Fatal("authorization or loader bypassed", r, calls)
		}
		success(t, api.Execute(t.Context(), `{documents{id}}`, "", nil))
		if calls != 3 {
			t.Fatal("unselected loader executed")
		}
		record := &recordQuery{Runner: counter}
		got, _ = json.Marshal(success(t, api.ExecuteOn(ctx, record, `{documents(orderBy:{id:asc}){preview summary}}`, "", nil)))
		if string(got) != `{"documents":[{"preview":"public","summary":"public"},{"preview":"public","summary":"public"},{"preview":null,"summary":null}]}` || calls != 5 || counter.queries.Load() != 2 || strings.Count(record.query, d.Quote("private_data")) != 1 {
			t.Fatal(string(got), calls, counter.queries.Load(), record.query)
		}
		// The default GraphQL field resolver evaluates func() any values per alias.
		resolved := 0
		lazy := context.WithValue(t.Context(), access{}, func() any {
			resolved++
			return "public"
		})
		got, _ = json.Marshal(success(t, api.ExecuteOn(lazy, counter, doc, "", nil)))
		if string(got) != want || calls != 6 || counter.queries.Load() != 3 || resolved != 4 {
			t.Fatal(string(got), calls, counter.queries.Load(), resolved)
		}
		for _, key := range []string{"tenant_id", "missing", "private_data.id"} {
			loader.Key = key
			loaders["summary"] = loader
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal(key)
			}
		}
	})
}
