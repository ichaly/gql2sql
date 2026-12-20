package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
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

func TestLookupPairs(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE snapshots(id INTEGER PRIMARY KEY,tenant VARCHAR(20),holder INTEGER,rev VARCHAR(20))")
		defer exec(t, db, "DROP TABLE snapshots")
		exec(t, db, "INSERT INTO snapshots VALUES(1,'A',8,'one'),(2,'A',8,'two'),(3,'A',9,'one'),(4,'B',8,'two'),(5,'A',8,'one')")
		var table *engine.Table
		deny := false
		setup(t, db, d, &engine.Config{Resources: []engine.Resource{{Table: "snapshots", Tenant: "tenant", Fields: []string{"id", "rev"}}}, Extensions: []engine.Extension{func(s *engine.Schema) error { table = s.Table("snapshots"); return nil }}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if deny || a.Action != "get" || !slices.Contains(a.Reads, "rev") || !slices.Contains(a.Filters, "id") || !slices.Contains(a.Filters, "rev") {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A", Match: map[string]any{"holder": 8}}, nil
		}})
		lookup, err := table.Lookup([]string{"rev"}, "rev", func(d catalog.Dialect) string { return d.Quote("id") + "+" + d.Bind(1) })
		if err != nil {
			t.Fatal(err)
		}
		type key = engine.LookupKey
		counter := &counting{Runner: db}
		check := func(keys []key, want ...int) {
			t.Helper()
			n := counter.queries.Load()
			rows, err := lookup(t.Context(), counter, keys, 10)
			if deny || len(keys) == 0 || len(keys) > 200 || slices.ContainsFunc(keys, func(k key) bool { return k.ID == nil || k.Value == nil }) {
				if err == nil || counter.queries.Load() != n {
					t.Fatal("invalid lookup reached SQL", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []int
			for rows.Next() {
				var id int
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				got = append(got, id)
			}
			slices.Sort(got)
			if err := rows.Err(); err != nil || !slices.Equal(got, want) || counter.queries.Load() != n+1 {
				t.Fatal(got, want, err)
			}
		}
		check([]key{{ID: 2, Value: "two"}, {ID: 1, Value: "one"}, {ID: 3, Value: "one"}, {ID: 4, Value: "two"}}, 11, 12)
		check([]key{{ID: 2, Value: "one"}, {ID: 1, Value: "two"}})
		check([]key{{ID: 1, Value: "one"}, {ID: 5, Value: "one"}}, 11, 15)
		check([]key{{ID: 1, Value: "one"}}, 11)
		check(nil)
		check([]key{{ID: 1}})
		check([]key{{ID: 2, Value: "two"}, {Value: "one"}})
		keys := make([]key, 200)
		for i := range keys {
			keys[i] = key{ID: i + 1, Value: "one"}
		}
		check(keys, 11, 15)
		check(append(keys, keys[0]))
		deny = true
		check([]key{{ID: 1, Value: "one"}, {ID: 2, Value: "two"}})
	})
}

func TestReservedEnumValues(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, `CREATE TABLE reports(id INTEGER PRIMARY KEY,"true" TEXT)`)
	cfg := engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "reports", Fields: []string{"id", "true"}}}}
	// A field named true is legal, but it cannot be an enum member.
	exec(t, db, `INSERT INTO reports VALUES(1,'ok')`)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	api := setup(t, db, sqlite.Dialect{}, &cfg)
	defer api.Retire()
	if data := success(t, api.Execute(ctx, "{reports{true}}", "", nil)); data["reports"].([]any)[0].(map[string]any)["true"] != "ok" {
		t.Fatal(data)
	}
	cfg.Resources[0].Groups = []string{"true"}
	if _, err := engine.New(ctx, db, sqlite.Dialect{}, cfg); err == nil {
		t.Error("reserved distinct value accepted")
	}
	cfg.Resources[0].Groups = nil
	for _, value := range []string{"true", "false", "null", "__private", "_visible", "True"} {
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			typ := gql.NewEnum(gql.EnumConfig{Name: "ReportStatus", Values: gql.EnumValueConfigMap{value: {Value: value}}})
			return s.Query("reportStatus", gql.Field{Type: typ}, func(gql.ResolveParams, engine.Runner) (any, error) { return value, nil })
		}}
		e, err := engine.New(ctx, db, sqlite.Dialect{}, cfg)
		if value == "_visible" || value == "True" {
			if err != nil {
				t.Fatal(err)
			}
			if data := success(t, e.Execute(ctx, "{reportStatus}", "", nil)); data["reportStatus"] != value {
				t.Fatal(data)
			}
			e.Retire()
		} else if err == nil {
			t.Error("reserved extension value accepted", value)
		}
	}
}

func TestKeyReaderNestedProjection(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, `CREATE TABLE shops(id INTEGER PRIMARY KEY, name TEXT);
	CREATE TABLE products(id INTEGER PRIMARY KEY, shop_id INTEGER REFERENCES shops(id), name TEXT);
	INSERT INTO shops VALUES(1,'north'),(2,'south');
	INSERT INTO products VALUES(10,1,'pen'),(11,1,'book');`)
	loader := engine.Loader{Key: "id", Load: func(context.Context, engine.Runner, []string) (map[string]any, error) {
		return map[string]any{"1": nil}, nil
	}}
	cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "shops", Loaders: map[string]engine.Loader{"note": loader}}}}, Extensions: []engine.Extension{func(s *engine.Schema) error {
		readers, err := s.KeyReaders(map[string]string{"shops": ""})
		if err != nil {
			return err
		}
		reader := readers["shops"]
		return s.Query("findShops", gql.Field{Type: gql.NewList(reader.Object())}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
			rows, err := reader.ReadKeys(p, r, []any{2, 1, 3, 1})
			if err != nil {
				return nil, err
			}
			if len(rows) != 4 || rows[2] != nil {
				return nil, errors.New("missing key order changed")
			}
			_, missing := rows[0]["note"]
			v, present := rows[1]["note"]
			if missing || !present || v != nil {
				return nil, errors.New("missing and null loader results conflated")
			}
			children, ok := rows[1]["\x00goods"].([]any)
			if !ok || len(children) != 2 {
				return nil, errors.New("missing aliased collection")
			}
			first, ok := children[0].(map[string]any)
			if !ok || first["name"] != "pen" {
				return nil, errors.New("expected named child row")
			}
			owner, ok := first["\x00owner"].(map[string]any)
			if !ok || owner["name"] != "north" {
				return nil, errors.New("expected named single relation")
			}
			// Match the gateway's nullable list entries: a missing entity is a nil interface.
			entities := make([]any, len(rows))
			for i, row := range rows {
				if row != nil {
					entities[i] = row
				}
			}
			return entities, nil
		})
	}}}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	r := &counting{Runner: db}
	data := success(t, e.ExecuteOn(ctx, r, `{findShops {id note goods: products {name owner: shop {name}}}}`, "", nil))
	raw, err := json.Marshal(data)
	const north = `{"goods":[{"name":"pen","owner":{"name":"north"}},{"name":"book","owner":{"name":"north"}}],"id":"1","note":null}`
	if err != nil || string(raw) != `{"findShops":[{"goods":[],"id":"2","note":null},`+north+`,null,`+north+`]}` || r.queries.Load() != 1 {
		t.Fatal(string(raw), r.queries.Load(), err)
	}
}
