package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
)

func TestReadOnlySource(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), title VARCHAR(80), status VARCHAR(20) DEFAULT 'draft')")
		defer exec(t, db, "DROP TABLE posts")
		exec(t, db, "CREATE TABLE labels(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8))")
		defer exec(t, db, "DROP TABLE labels")
		exec(t, db, "CREATE TABLE post_labels(post INTEGER NOT NULL,label INTEGER NOT NULL,tenant_id VARCHAR(8) NOT NULL,PRIMARY KEY(post,label,tenant_id))")
		defer exec(t, db, "DROP TABLE post_labels")
		exec(t, db, "INSERT INTO posts VALUES(1,'A','public','draft'),(2,'B','private','draft')")
		exec(t, db, "INSERT INTO labels VALUES(1,'A')")
		exec(t, db, "INSERT INTO post_labels VALUES(1,1,'A')")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		cfg := engine.Config{ReadOnly: true, Refresh: 20 * time.Millisecond, Policy: policy,
			Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "posts", Name: "Post", Writable: []string{"title"}}}},
			Many:      []engine.Many{{Table: "post_labels", From: engine.End{Table: "posts", Column: "post"}, To: engine.End{Table: "labels", Column: "label"}, Set: "setPostLabels"}},
			Actions: map[string]engine.Action{"archive": {Resource: "Post", Type: gql.Boolean, Run: func(context.Context, engine.Runner, engine.Grant, map[string]any) (any, error) {
				t.Fatal("action ran")
				return nil, nil
			}}},
			Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {Display: "title", StateField: "status", EditableState: "draft", PublishedValue: "live", Fields: map[string]cmsmeta.Label{"status": {Options: []string{"draft", "live"}}}, Transitions: []cmsmeta.Transition{{Name: "publish", From: "draft", To: "live"}}}, "labels": {}}, nil)},
		}
		e := setup(t, db, d, &cfg)
		r := &counting{Runner: db}
		meta := success(t, e.ExecuteOn(ctx, r, `{__schema{mutationType{name}} cms{name canCreate canDelete transitions{name} memberships{name} fields{writable creatable}}}`, "", nil))
		items := meta["cms"].([]any)
		if meta["__schema"].(map[string]any)["mutationType"] != nil || len(items) != 2 {
			t.Fatal(meta)
		}
		for _, raw := range items {
			m := raw.(map[string]any)
			if m["canCreate"] != false || m["canDelete"] != false || len(m["transitions"].([]any)) != 0 || len(m["memberships"].([]any)) != 0 {
				t.Fatal(m)
			}
			for _, f := range m["fields"].([]any) {
				field := f.(map[string]any)
				if field["writable"] != false || field["creatable"] != false {
					t.Fatal(field)
				}
			}
		}
		// GraphJin agent/agent_test.go:582. Reject even an unknown field before validation.
		for _, q := range []string{`mutation { x }`, `mutation{posts(insert:{id:3,title:"x"}){id}}`, `mutation{posts(id:1,update:{title:"x"}){id}}`, `mutation{posts(id:1,delete:true){id}}`, `mutation{archive}`, `mutation{publish(id:1)}`, `mutation{setPostLabels(changes:[{id:1,ids:[]}])}`, `mutation{...Write} fragment Write on Mutation{x:archive}`} {
			for _, res := range []*gql.Result{e.ExecuteOn(ctx, r, q, "", nil), e.Execute(ctx, q, "", nil)} {
				if res.Data != nil || len(res.Errors) != 1 || res.Errors[0].Message != "mutation blocked on read-only data source" {
					t.Fatal(q, res.Errors)
				}
			}
		}
		if r.queries.Load()+r.execs.Load() != 0 {
			t.Fatal("metadata or blocked operation ran SQL")
		}
		data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, r, `{posts{id title labels{id}}}`, "", nil)))
		if string(data) != `{"posts":[{"id":"1","labels":[{"id":"1"}],"title":"public"}]}` || r.queries.Load() != 1 {
			t.Fatal(string(data))
		}
		item, _ := json.Marshal(success(t, e.Execute(ctx, `{cmsItemPermissions(collection:posts,id:1){update delete memberships}}`, "", nil)))
		if string(item) != `{"cmsItemPermissions":{"delete":false,"memberships":[],"update":[]}}` {
			t.Fatal(string(item))
		}
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		sub, err := e.Subscribe(live, `subscription{posts{title}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, sub, `{"posts":[{"title":"public"}]}`)
		exec(t, db, "UPDATE posts SET title='new' WHERE id=1")
		frame(t, sub, `{"posts":[{"title":"new"}]}`)
		cancel()
		frame(t, sub, "")
		cfg.ReadOnly = false
		writable := setup(t, db, d, &cfg)
		success(t, writable.Execute(ctx, `mutation{publish(id:1)}`, "", nil))
		var status string
		if err := db.QueryRow("SELECT status FROM posts WHERE id=1").Scan(&status); err != nil || status != "live" {
			t.Fatal(status, err)
		}
	})
}

func TestTableSupportsCompiledOperations(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY, name TEXT NOT NULL);CREATE TABLE logs(id INTEGER PRIMARY KEY, name TEXT)")
	var items, logs *engine.Table
	cfg := engine.Config{
		Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		Resources: []engine.Resource{
			{Table: "items", Fields: []string{"id", "name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}},
			{Table: "logs", Fields: []string{"name"}, Writable: []string{"name"}, Operations: []string{"get", "list", "update"}},
		},
		Extensions: []engine.Extension{func(s *engine.Schema) error {
			items, logs = s.Table("items"), s.Table("logs")
			return nil
		}},
	}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	cfg.Resources[1].Operations[1] = "count"
	const doc = `{__schema{queryType{fields{name args{name}}} mutationType{fields{name args{name}}}} logs{name}}`
	schema := success(t, e.Execute(t.Context(), doc, "", nil))["__schema"].(map[string]any)
	for root, operations := range map[string]map[string]string{
		"queryType":    {"get": "id"},
		"mutationType": {"create": "insert", "update": "update", "delete": "delete"},
	} {
		pending := map[string]*engine.Table{"items": items, "logs": logs}
		for _, raw := range schema[root].(map[string]any)["fields"].([]any) {
			field := raw.(map[string]any)
			name := field["name"].(string)
			table := pending[name]
			if table == nil {
				t.Fatalf("unexpected %s.%s", root, name)
			}
			delete(pending, name)
			args := map[string]bool{}
			for _, v := range field["args"].([]any) {
				args[v.(map[string]any)["name"].(string)] = true
			}
			for op, arg := range operations {
				if table.Supports(op) != args[arg] {
					t.Errorf("%s.%s disagrees with introspection: %v", name, op, field)
				}
			}
		}
		if len(pending) != 0 {
			t.Errorf("missing fields on %s: %v", root, pending)
		}
	}
	if !items.Supports("get") || !items.Supports("delete") || items.Supports("create") || items.Supports("update") || items.Supports("unknown") {
		t.Error("delete-only table reported unexpected capabilities")
	}
	if !logs.Supports("list") || !logs.Supports("update") || logs.Supports("get") || logs.Supports("count") {
		t.Error("hidden key or modified config changed compiled capabilities")
	}
}

func TestResourceFieldTypes(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE packages(id INTEGER PRIMARY KEY, label VARCHAR(30) NOT NULL, entries JSON)")
		defer exec(t, db, "DROP TABLE packages")
		exec(t, db, `INSERT INTO packages VALUES(1,'Tea','[{"qty":2}]')`)
		rows := map[string]engine.JSONRows{"entries": {Fields: map[string]engine.JSONKey{"qty": {Type: gql.Int}}}}
		var table *engine.Table
		cfg := engine.Config{
			NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Resources:  []engine.Resource{{Table: "packages", Fields: []string{"id", "label", "entries"}, Writable: []string{"label"}, Conditional: []string{"label"}, JSONRows: rows}},
			Extensions: []engine.Extension{func(s *engine.Schema) error { table = s.Table("packages"); return nil }},
		}
		e := setup(t, db, d, &cfg)
		defer e.Retire()
		clear(rows)
		cfg.Resources[0].Writable[0] = "entries"
		cfg.Resources[0].Conditional[0] = "id"
		fields := table.Fields()
		if len(fields) != 2 || fields[0].Type != "ID" || fields[0].Output != "DatabaseNumber!" || fields[1].Output != "String" || fields[1].Nullable || !fields[1].Required || !fields[1].Writable {
			t.Fatalf("compiled output and storage constraints: %+v", fields)
		}
		const q = `{packages{id label(where:{id:{eq:2}}) entries{qty}}}`
		checkSpecClient(t, e, map[string][]string{"conditional": {"", "", q, "{}"}}, "conditional")
		r := &counting{Runner: db}
		result := success(t, e.ExecuteOn(t.Context(), r, q, "", nil))
		raw, err := json.Marshal(result)
		if err != nil || string(raw) != `{"packages":[{"entries":[{"qty":2}],"id":1,"label":null}]}` || r.queries.Load() != 1 {
			t.Fatal(string(raw), err, r.queries.Load())
		}
	})
}

func TestResourceWithoutSortableColumns(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE parcels(id INTEGER PRIMARY KEY, region_id INTEGER, payload JSON)")
		defer exec(t, db, "DROP TABLE parcels")
		exec(t, db, "CREATE TABLE regions(id INTEGER PRIMARY KEY, label VARCHAR(20))")
		defer exec(t, db, "DROP TABLE regions")
		exec(t, db, `INSERT INTO regions VALUES(1,'B'),(2,'A')`)
		exec(t, db, `INSERT INTO parcels VALUES(1,1,'{"x":1}'),(2,2,'{"x":2}')`)
		cfg := engine.Config{
			Refresh: time.Second, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Resources: []engine.Resource{{Table: "parcels", Fields: []string{"payload"}, Writable: []string{"payload"}, Operations: []string{"list", "update"}}},
		}
		e := setup(t, db, d, &cfg)
		defer e.Retire()
		const list = `{parcels{payload}}`
		const sub = `subscription{parcels{payload}}`
		checkSpecClient(t, e, map[string][]string{"read": {"", "", list, "{}"}, "live": {"", "", sub, "{}"}}, "read", "live")
		schema, err := e.Introspect(t.Context())
		if err != nil || strings.Contains(string(schema), `"orderBy"`) || strings.Contains(string(schema), "ParcelsOrderBy") {
			t.Fatal("unexpected orderBy", err)
		}
		r := &counting{Runner: db}
		result, err := json.Marshal(success(t, e.ExecuteOn(t.Context(), r, list, "", nil)))
		if err != nil || string(result) != `{"parcels":[{"payload":{"x":1}},{"payload":{"x":2}}]}` || r.queries.Load() != 1 {
			t.Fatal(string(result), err, r.queries.Load())
		}
		if got := e.ExecuteOn(t.Context(), r, `{parcels(orderBy:{id:asc}){payload}}`, "", nil); len(got.Errors) == 0 || r.queries.Load() != 1 {
			t.Fatal(got)
		}
		cfg.Resources[0].Joins = map[string]engine.Join{"region": {Table: "regions", Column: "region_id"}}
		cfg.Resources = append(cfg.Resources, engine.Resource{Table: "regions", Fields: []string{"id", "label"}})
		withRelation := setup(t, db, d, &cfg)
		defer withRelation.Retire()
		const linked = `{parcels(orderBy:{region:{label:asc}}){region{label}}}`
		checkSpecClient(t, withRelation, map[string][]string{"linked": {"", "", linked, "{}"}}, "linked")
		rows, err := db.Query("SELECT r.label FROM parcels p JOIN regions r ON p.region_id=r.id ORDER BY r.label")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var want []string
		for rows.Next() {
			var v string
			if err := rows.Scan(&v); err != nil {
				t.Fatal(err)
			}
			want = append(want, v)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		items := success(t, withRelation.ExecuteOn(t.Context(), r, linked, "", nil))["parcels"].([]any)
		if len(items) != len(want) || len(want) != 2 || r.queries.Load() != 2 {
			t.Fatal(items, want, r.queries.Load())
		}
		for i, item := range items {
			if item.(map[string]any)["region"].(map[string]any)["label"] != want[i] {
				t.Fatal(items, want)
			}
		}
	})
}

func TestDeleteOperations(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE deletable(id INTEGER PRIMARY KEY, title VARCHAR(30))")
		defer exec(t, db, "DROP TABLE deletable")
		exec(t, db, "INSERT INTO deletable VALUES(1,'keep')")
		for _, tc := range []struct {
			auto    bool
			ops     []string
			exposed bool
		}{
			{false, nil, false}, {true, nil, true},
			{true, []string{"get", "list", "update"}, false}, {false, []string{"get", "list", "delete"}, true},
		} {
			called := false
			r := engine.Resource{Table: "deletable", Fields: []string{"id", "title"}, Writable: []string{"title"}, Operations: tc.ops}
			cfg := engine.Config{Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				if a.Action == "delete" {
					called = true
					return engine.Grant{}, engine.ErrFieldDenied
				}
				return engine.Grant{}, nil
			}}
			if tc.auto {
				cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{r}}
			} else {
				cfg.Resources = []engine.Resource{r}
			}
			api := setup(t, db, d, &cfg)
			exposed := slices.Contains(api.Fields(), "Mutation.deletable(delete:)")
			res := api.Execute(t.Context(), `mutation{deletable(id:1,delete:true){id}}`, "", nil)
			if exposed != tc.exposed || called != tc.exposed || len(res.Errors) == 0 || res.Data != nil {
				t.Fatalf("%+v exposed=%v policy=%v result=%v", tc, exposed, called, res)
			}
			var count int
			if err := db.QueryRow("SELECT COUNT(*) FROM deletable WHERE id=1 AND title='keep'").Scan(&count); err != nil || count != 1 {
				t.Fatal(count, err)
			}
		}
	})
}
