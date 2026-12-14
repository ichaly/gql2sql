package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/cms"
	gql "github.com/gql-go/graphql"
)

func TestCMSAccess(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT NOT NULL,private_note TEXT NOT NULL,tenant_id TEXT);CREATE TABLE hidden(id INTEGER PRIMARY KEY)")
	type editor struct{}
	e := setup(t, db, sqlite.Dialect{}, &engine.Config{
		Extensions: []engine.Extension{cms.Register(map[string]cms.Collection{"posts": {Display: "title"}}, nil)},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(editor{}) == nil && (a.Action != "list" && a.Action != "get" || slices.Contains(a.Fields, "private_note")) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		},
	})
	counter := &counting{Runner: db}
	for _, edit := range []bool{false, true, false} {
		ctx := t.Context()
		if edit {
			ctx = context.WithValue(ctx, editor{}, true)
		}
		data := success(t, e.ExecuteOn(ctx, counter, "{cms{name fields{name writable} canCreate canDelete} __schema{queryType{name}}}", "", nil))
		items := data["cms"].([]any)
		if len(items) != 1 {
			t.Fatal(items)
		}
		item := items[0].(map[string]any)
		if item["name"] != "posts" || item["canCreate"] != edit || item["canDelete"] != edit {
			t.Fatal(item)
		}
		found := map[string]any{}
		for _, raw := range item["fields"].([]any) {
			f := raw.(map[string]any)
			found[f["name"].(string)] = f["writable"]
		}
		if found["title"] != edit || found["tenantId"] != nil || (found["privateNote"] != nil) != edit {
			t.Fatal(found)
		}
	}
	if counter.queries.Load()+counter.execs.Load() != 0 {
		t.Fatal("CMS metadata queried business tables")
	}
	success(t, e.ExecuteOn(t.Context(), counter, "{posts(limit:10){id title}}", "", nil))
	if counter.queries.Load() != 1 {
		t.Fatal("list SQL budget")
	}
}

func TestAuthenticatedPresets(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE notes(id INTEGER PRIMARY KEY,author TEXT NOT NULL,body TEXT NOT NULL)")
	type actor struct{}
	var calls int
	cfg := &engine.Config{
		Discovery:  &engine.Discovery{Overrides: []engine.Resource{{Table: "notes", Presets: []string{"author"}}}},
		Extensions: []engine.Extension{cms.Register(map[string]cms.Collection{"notes": {Display: "body"}}, nil)},
		Authenticate: func(ctx context.Context, r engine.Runner) (context.Context, error) {
			calls++
			if _, ok := r.(*sql.Tx); ok {
				return context.WithValue(ctx, actor{}, "author1"), nil
			}
			return ctx, nil
		},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "create" {
				return engine.Grant{Match: map[string]any{"author": ctx.Value(actor{})}}, nil
			}
			return engine.Grant{}, nil
		},
	}
	e := setup(t, db, sqlite.Dialect{}, cfg)
	ctx := t.Context()
	doc := "mutation {a:notes(insert:{body:\"one\"}){author} b:notes(insert:{body:\"two\"}){author}}"
	got := success(t, e.Execute(ctx, doc, "", nil))
	if calls != 1 || got["b"].([]any)[0].(map[string]any)["author"] != "author1" {
		t.Fatal(got, calls)
	}
	counter := &counting{Runner: db}
	for _, doc := range []string{doc, `mutation{notes(insert:{author:"spoof",body:"three"}){id}}`, `mutation{notes(id:1,update:{author:"spoof"}){id}}`} {
		if len(e.ExecuteOn(ctx, counter, doc, "", nil).Errors) == 0 {
			t.Fatal("missing or forged preset accepted")
		}
	}
	if counter.queries.Load()+counter.execs.Load() != 0 {
		t.Fatal("invalid input executed SQL")
	}
	cfg.Authenticate = func(context.Context, engine.Runner) (context.Context, error) { return nil, nil }
	e = setup(t, db, sqlite.Dialect{}, cfg)
	if r := e.ExecuteOn(ctx, counter, "{notes{id}}", "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "session expired" || counter.queries.Load() != 0 {
		t.Fatal(r)
	}
	cfg.Discovery.Overrides[0].Writable = []string{"author"}
	if _, err := engine.New(ctx, db, sqlite.Dialect{}, *cfg); err == nil {
		t.Fatal("writable preset accepted")
	}
}

func TestDerivedWritePaths(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		t.Cleanup(func() { exec(t, db, "DROP TABLE records") })
		exec(t, db, "CREATE TABLE records(id INTEGER PRIMARY KEY,body TEXT NOT NULL,preview TEXT,size SMALLINT NOT NULL)")
		cfg := &engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "records", Derived: map[string]engine.Derived{"body": {Columns: []string{"preview", "size"}, Compute: func(v any) (map[string]any, error) {
			if v == "resolved:invalid" {
				return nil, errors.New("private host detail")
			}
			if v == "resolved:unexpected" {
				return map[string]any{"preview": "x", "id": 1}, nil
			}
			return map[string]any{"preview": v.(string) + "!", "size": len(v.(string))}, nil
		}}}}}}}
		resolved := 0
		cfg.Discovery.Overrides[0].TextInputs = map[string]engine.TextInput{"body": {Description: "输入引用。", Resolve: func(ctx context.Context, r engine.Runner, value string) (string, error) {
			resolved++
			if value == "denied" {
				return "", errors.New("private host detail")
			}
			return "resolved:" + value, nil
		}}}
		ctx := t.Context()
		def := cfg.Discovery.Overrides[0].Derived["body"]
		for _, bad := range [][]string{nil, {"id"}, {"missing"}, {"preview", "preview"}, {"body"}} {
			invalid := def
			invalid.Columns = bad
			cfg.Discovery.Overrides[0].Derived["body"] = invalid
			if _, err := engine.New(ctx, db, d, *cfg); err == nil {
				t.Fatalf("accepted invalid derived columns %v", bad)
			}
		}
		cfg.Discovery.Overrides[0].Derived["body"] = def
		e := setup(t, db, d, cfg)
		def.Columns[0] = "id"
		for _, input := range []string{`id:77,update:{body:"denied"}`, `where:{id:{eq:77}},update:{body:"denied"}`} {
			data := success(t, e.Execute(ctx, "mutation{records("+input+"){id}}", "", nil))
			if len(data["records"].([]any)) != 0 || resolved != 0 {
				t.Fatal("missing target consumed input", input)
			}
		}
		if result := e.Execute(ctx, `mutation{records(changes:[{id:77,patch:{body:"new"}}]){id}}`, "", nil); len(result.Errors) == 0 || resolved != 0 {
			t.Fatal("missing batch target consumed input")
		}
		for _, input := range []string{`insert:[{id:1,body:"first"},{id:2,body:"second"}]`, `id:1,update:{body:"changed"}`, `upsert:{id:2,body:"upsert"}`, `changes:[{id:1,patch:{body:"a"}},{id:2,patch:{body:"b"}}]`} {
			data := success(t, e.Execute(ctx, "mutation{records("+input+"){body preview size}}", "", nil))
			rows := data["records"].([]any)
			if len(rows) == 0 {
				t.Fatal(input)
			}
			for _, raw := range rows {
				row := raw.(map[string]any)
				if row["size"] != len(row["body"].(string)) || !strings.HasPrefix(row["body"].(string), "resolved:") || row["preview"] != row["body"].(string)+"!" {
					t.Fatal(input, row)
				}
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, match := range []bool{false, true} {
			wantQueries, wantExecs, size := int32(1), int32(0), "42"
			wantRows, wantResolves := 0, 0
			if match {
				size = "10"
				wantRows, wantResolves = 2, 1
				wantQueries++
				if _, ok := d.(interface{ ReturningKey(string) string }); !ok {
					wantExecs++
				}
			}
			counter := &counting{Runner: tx}
			before := resolved
			data := success(t, e.ExecuteOn(ctx, counter, `mutation{records(where:{size:{eq:`+size+`}},update:{body:"both"}){id}}`, "", nil))
			n := len(data["records"].([]any))
			if n != wantRows || resolved-before != wantResolves || counter.queries.Load() != wantQueries || counter.execs.Load() != wantExecs {
				t.Fatalf("match=%v rows=%d resolves=%d queries=%d execs=%d", match, n, resolved-before, counter.queries.Load(), counter.execs.Load())
			}
		}
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		for _, input := range []string{`id:1,update:{preview:"forged"}`, `id:1,update:{size:9}`, `id:1,update:{body:"unexpected"}`, `id:1,update:{body:"denied"}`, `changes:[{id:1,patch:{body:"x"}},{id:2,patch:{body:"invalid"}}]`} {
			result := e.Execute(ctx, "mutation{records("+input+"){id}}", "", nil)
			if len(result.Errors) == 0 || strings.Contains(result.Errors[0].Message, "private host detail") {
				t.Fatal(result)
			}
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM records WHERE size=10 AND ((id=1 AND preview='resolved:a!') OR (id=2 AND preview='resolved:b!'))").Scan(&count); err != nil || count != 2 {
			t.Fatal(count, err)
		}
	})
}

func TestAuthenticatedCustomRead(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE notes(id INTEGER PRIMARY KEY,body TEXT)")
	var authenticated, executed int
	cfg := engine.Config{
		Refresh: 10 * time.Millisecond,
		Authenticate: func(ctx context.Context, _ engine.Runner) (context.Context, error) {
			authenticated++
			if authenticated > 2 {
				return nil, nil
			}
			return ctx, nil
		},
		Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if !a.Custom || a.Action != "viewer" || a.Resource != "Note" {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		},
		Queries: map[string]engine.Action{"viewer": {Resource: "Note", Type: gql.String, Run: func(_ context.Context, _ engine.Runner, g engine.Grant, _ map[string]any) (any, error) {
			executed++
			return g.Tenant, nil
		}}},
	}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if data := success(t, e.Execute(ctx, "{viewer}", "", nil)); data["viewer"] != "A" {
		t.Fatal(data)
	}
	results, err := e.Subscribe(ctx, "subscription{viewer}", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if first := <-results; first == nil || success(t, first)["viewer"] != "A" {
		t.Fatal(first)
	}
	if next := <-results; next == nil || next.Data != nil || len(next.Errors) != 1 || next.Errors[0].Message != "session expired" {
		t.Fatal(next)
	}
	if _, open := <-results; open || ctx.Err() != nil || authenticated != 3 || executed != 2 {
		t.Fatal("incorrect subscription lifecycle")
	}
	cfg.Actions = cfg.Queries
	if _, err := engine.New(ctx, db, sqlite.Dialect{}, cfg); err == nil {
		t.Fatal("ambiguous policy action accepted")
	}
}

func TestCMSDefaultsProjection(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY);CREATE TABLE files(id INTEGER PRIMARY KEY);CREATE TABLE hidden(id INTEGER PRIMARY KEY)")
	counter := &counting{Runner: db}
	calls := 0
	cfg := engine.Config{

		Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if a.Resource == "Hidden" {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		},
		Extensions: []engine.Extension{cms.Register(map[string]cms.Collection{"posts": {}, "files": {}, "hidden": {}}, func(_ context.Context, r engine.Runner, names []string) (map[string]string, error) {
			calls++
			if r != counter || !slices.Equal(names, []string{"files", "posts"}) {
				t.Errorf("unexpected scope %v", names)
			}
			return map[string]string{"posts": "{}"}, nil
		})},
	}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	for _, show := range []bool{false, true} {
		data := success(t, e.ExecuteOn(t.Context(), counter, "query($show:Boolean!){cms{name ...Preferences}} fragment Preferences on CmsCollection {view:defaultView @include(if:$show)}", "", map[string]any{"show": show}))
		rows := data["cms"].([]any)
		if len(rows) != 2 || rows[0].(map[string]any)["view"] != nil || show && (calls != 1 || rows[1].(map[string]any)["view"] != "{}") || !show && calls != 0 {
			t.Fatal(calls, rows)
		}
	}
}

func TestExternalText(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE documents(id INTEGER PRIMARY KEY,body TEXT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE documents") })
		ctx := t.Context()
		loads := 0
		input := engine.TextInput{Description: "上传引用", Resolve: func(_ context.Context, _ engine.Runner, s string) (string, error) { return s, nil }, Key: func(s string) string { return "key-" + s }}
		fields := map[string]engine.TextInput{"body": input}
		cfg := engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "documents", Writable: []string{"body"}, TextInputs: fields}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("missing loader accepted")
		}
		input.Load = func(_ context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
			loads++
			values := map[string]any{}
			for _, k := range keys {
				if k != "key-missing" {
					values[k] = strings.TrimPrefix(k, "key-")
				}
			}
			return values, nil
		}
		fields["body"] = input
		cfg.Extensions = []engine.Extension{cms.Register(map[string]cms.Collection{"documents": {Display: "body"}}, nil)}
		e := setup(t, db, d, &cfg)
		meta := success(t, e.Execute(ctx, "{cms{fields{name sortable operators}}}", "", nil))["cms"].([]any)[0].(map[string]any)
		for _, row := range meta["fields"].([]any) {
			f := row.(map[string]any)
			if f["name"] == "body" && (f["sortable"] != false || len(f["operators"].([]any)) != 3) {
				t.Fatal(f)
			}
		}
		call := func(q string) []any { t.Helper(); return success(t, e.Execute(ctx, q, "", nil))["documents"].([]any) }
		call(`mutation{documents(insert:[{id:1,body:"a"},{id:2,body:"a"}]){id}}`)
		if loads != 0 {
			t.Fatal("loaded an unselected field")
		}
		rows := call(`{documents(where:{body:{eq:"a"}}){body}}`)
		if len(rows) != 2 || loads != 1 || rows[0].(map[string]any)["body"] != "a" {
			t.Fatal(rows, loads)
		}
		for _, patch := range []string{`id:1,update:{body:"b"}`, `changes:[{id:1,patch:{body:"b"}},{id:2,patch:{body:"b"}}]`, `upsert:{id:1,body:"b"}`} {
			rows = call("mutation{documents(" + patch + "){body}}")
			if rows[0].(map[string]any)["body"] != "b" {
				t.Fatal(rows)
			}
		}
		for _, doc := range []string{`{documents(where:{body:{contains:"key"}}){id}}`, `{documents(orderBy:{body:asc}){id}}`, `mutation{documents(id:1,update:{body:"missing"}){body}}`} {
			if res := e.Execute(ctx, doc, "", nil); len(res.Errors) == 0 {
				t.Fatal(doc, res)
			}
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM documents WHERE body='key-b'").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}
