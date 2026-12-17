package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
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
	var table *engine.Table
	claim := func(s *engine.Schema) error {
		table = s.Table("jobs")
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
	preview := func(want ...string) {
		t.Helper()
		rights, err := table.ItemAccess(ctx, db, 1, engine.ItemSelection{Transitions: []string{"missing", "claim"}})
		if err != nil || rights == nil || !slices.Equal(rights.Transitions, want) || len(rights.Update) > 0 || rights.Delete {
			t.Fatal(rights, err)
		}
	}
	preview("claim")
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
	preview("claim")
	fail = false
	success(t, jobs.Execute(ctx, doc, "", nil))
	for _, query := range []string{doc, `mutation{claim(id:2)}`} {
		if len(jobs.Execute(ctx, query, "", nil).Errors) == 0 {
			t.Fatal("invalid conditional update", query)
		}
	}
	check(1, "taken", "claimed")
	preview()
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

func TestFixedInputAccess(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE jobs(id INTEGER PRIMARY KEY,owner TEXT,name TEXT)")
		defer exec(t, db, "DROP TABLE jobs")
		exec(t, db, "INSERT INTO jobs VALUES(1,'A','first')")
		var jobs *engine.Table
		cfg := engine.Config{Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) {
			return engine.Grant{Match: map[string]any{"owner": "A"}}, nil
		}, Extensions: []engine.Extension{func(s *engine.Schema) error { jobs = s.Table("jobs"); return nil }}}
		api := setup(t, db, d, &cfg)
		ctx := t.Context()
		for _, action := range []string{"create", "update"} {
			if jobs.Allowed(ctx, engine.Access{Action: action, Inputs: []string{"name", "owner"}}) || !jobs.Allowed(ctx, engine.Access{Action: action, Inputs: []string{"name"}}) {
				t.Fatal(action)
			}
		}
		if !jobs.Readable(ctx, "owner") {
			t.Fatal("scoped column must still be readable")
		}
		for _, doc := range []string{`mutation{jobs(insert:{id:2,name:"test",owner:"B"}){id}}`, `mutation{jobs(id:1,update:{owner:"B"}){id}}`} {
			if res := api.Execute(ctx, doc, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "cannot assign scoped field owner" {
				t.Fatal(res)
			}
		}
		success(t, api.Execute(ctx, `mutation{jobs(insert:{id:2,name:"test"}){id}}`, "", nil))
		var count int
		if err := db.QueryRow("SELECT count(*) FROM jobs WHERE owner='A'").Scan(&count); err != nil || count != 2 {
			t.Fatal(count, err)
		}
	})
}
