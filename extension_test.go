package gql2sql_test

import (
	"context"
	"errors"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

// Compiled extensions are per instance. Neither importing an adapter nor
// registering it on a different engine changes the base schema.
func TestSchemaExtensions(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE jobs(id INTEGER PRIMARY KEY,tenant TEXT,state TEXT,name TEXT);INSERT INTO jobs VALUES(1,'A','ready','a'),(2,'B','ready','b')")
	cfg := engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "jobs", Tenant: "tenant", Fields: []string{"id", "state", "name"}, Writable: []string{"name"}}}}
	d := sqlite.Dialect{}
	base := setup(t, db, d, &cfg)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	fail := true
	claim := func(s *engine.Schema) error {
		return s.CompareAndSwap("jobs", "claim", "state", "ready", "taken", func(ctx context.Context, r engine.Runner, _ engine.Grant, id any) error {
			if _, err := r.ExecContext(ctx, "UPDATE jobs SET name='claimed' WHERE id=?", id); err != nil {
				return err
			}
			if fail {
				return errors.New("private error")
			}
			return nil
		})
	}
	cfg.Extensions = []engine.Extension{claim}
	jobs := setup(t, db, d, &cfg)
	for _, instance := range []*engine.Engine{base, jobs} {
		meta := success(t, instance.Execute(ctx, `{__schema{queryType{fields{name}} mutationType{fields{name}}} presentation:__type(name:"CmsCollection"){name} file:__type(name:"AssetChunk"){name}}`, "", nil))
		if meta["presentation"] != nil || meta["file"] != nil {
			t.Fatal("unexpected optional type", meta)
		}
		roots := meta["__schema"].(map[string]any)
		found := false
		for _, root := range []string{"queryType", "mutationType"} {
			for _, raw := range roots[root].(map[string]any)["fields"].([]any) {
				switch raw.(map[string]any)["name"] {
				case "cms", "assetChunk":
					t.Fatal("unexpected root", raw)
				case "claim":
					found = true
				}
			}
		}
		if found != (instance == jobs) {
			t.Fatal("extension leaked across engine instances")
		}
	}
	for _, doc := range []string{`{cms{name}}`, `{assetChunk(id:1,version:"a",offset:0){size}}`, `mutation{claim(id:1)}`} {
		if len(base.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal("unexpected extension", doc)
		}
	}
	const doc = `mutation{claim(id:1)}`
	if result := jobs.Execute(ctx, doc, "", nil); len(result.Errors) != 1 || result.Errors[0].Message != "operation failed" {
		t.Fatal(result.Errors)
	}
	check := func(id int, state, name string) {
		t.Helper()
		var actual, label string
		if err := db.QueryRow("SELECT state,name FROM jobs WHERE id=?", id).Scan(&actual, &label); err != nil || actual != state || label != name {
			t.Fatal(actual, label, err)
		}
	}
	check(1, "ready", "a")
	fail = false
	success(t, jobs.Execute(ctx, doc, "", nil))
	for _, query := range []string{doc, `mutation{claim(id:2)}`} {
		if len(jobs.Execute(ctx, query, "", nil).Errors) == 0 {
			t.Fatal("invalid conditional update", query)
		}
	}
	check(1, "taken", "claimed")
	check(2, "ready", "b")
	for _, bad := range []engine.Extension{nil, claim, func(s *engine.Schema) error { return s.CompareAndSwap("jobs", "rename", "name", "a", "b", nil) }, func(s *engine.Schema) error {
		return s.Query("jobs", gql.Field{Type: gql.String}, func(gql.ResolveParams, engine.Runner) (any, error) { return "shadow", nil })
	}} {
		cfg.Extensions = []engine.Extension{claim, bad}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("invalid extension accepted")
		}
	}
}
