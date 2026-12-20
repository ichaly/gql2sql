package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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

func TestCMSAccess(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT NOT NULL,private_note TEXT NOT NULL,tenant_id TEXT);CREATE TABLE hidden(id INTEGER PRIMARY KEY)")
	type editor struct{}
	e := setup(t, db, sqlite.Dialect{}, &engine.Config{
		MaxLimit:   3,
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {Display: "title"}}, nil)},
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
		data := success(t, e.ExecuteOn(ctx, counter, "{cms{name maxLimit fields{name writable} canCreate canDelete} __schema{queryType{name}}}", "", nil))
		items := data["cms"].([]any)
		if len(items) != 1 {
			t.Fatal(items)
		}
		item := items[0].(map[string]any)
		if item["name"] != "posts" || item["maxLimit"] != 3 || item["canCreate"] != edit || item["canDelete"] != edit {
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
	exec(t, db, "INSERT INTO posts VALUES(1,'Post','hidden','A')")
	var names []engine.NameHint
	observed := engine.WithQueryObserver(t.Context(), engine.QueryObserver{MissingName: func(h engine.NameHint) { names = append(names, h) }})
	success(t, e.ExecuteOn(observed, counter, "{posts(limit:10){id}}", "", nil))
	if !slices.Equal(names, []engine.NameHint{{Path: "posts", Table: "posts", Key: "id", Name: "title"}}) {
		t.Fatal(names)
	}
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
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"notes": {Display: "body"}}, nil)},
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
		type restricted struct{}
		var records *engine.Table
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error { records = s.Table("records"); return nil }}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(restricted{}) != nil && a.Action == "update" {
				return engine.Grant{MatchAny: []map[string]any{{"size": 10}, {"id": 1}}}, nil
			}
			return engine.Grant{}, nil
		}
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
		limited := context.WithValue(ctx, restricted{}, true)
		if records.Allowed(limited, engine.Access{Action: "update", Inputs: []string{"body"}}) {
			t.Fatal("fixed derived field reported writable")
		}
		access, err := records.ItemAccess(limited, db, 1, engine.ItemSelection{Update: true})
		if err != nil || access == nil || len(access.Update) != 0 {
			t.Fatal(access, err)
		}
		beforeConflict := resolved
		if res := e.Execute(limited, `mutation{records(id:1,update:{body:"new"}){id}}`, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "derived column conflicts with scope" || resolved != beforeConflict {
			t.Fatal(res)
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
		counter := &counting{Runner: tx}
		denied := e.ExecuteOn(ctx, counter, `mutation{records(where:{id:{eq:2}},changes:[{id:1,patch:{body:"skip"}},{id:2,patch:{body:"denied"}}]){id}}`, "", nil)
		if len(denied.Errors) != 1 || denied.Errors[0].Message != "invalid value for body" || counter.queries.Load() != 1 || counter.execs.Load() != 0 {
			t.Fatal(denied)
		}
		if path, _ := json.Marshal(denied.Errors[0].Extensions["inputPath"]); string(path) != `["changes",1,"patch","body"]` {
			t.Fatal(string(path))
		}
		before := resolved
		data := success(t, e.ExecuteOn(ctx, tx, `mutation{records(where:{id:{eq:2}},changes:[{id:1,patch:{body:"denied"}},{id:2,patch:{body:"allowed"}}]){id preview}}`, "", nil))
		changed := data["records"].([]any)
		if resolved != before+1 || len(changed) != 1 || changed[0].(map[string]any)["preview"] != "resolved:allowed!" {
			t.Fatal(data, resolved-before)
		}
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		before = resolved
		conflict := e.Execute(ctx, `mutation{records(changes:[{id:1,patch:{body:"accepted"}},{id:2,expected:{size:{eq:99}},patch:{body:"ignored"}}]){id}}`, "", nil)
		if len(conflict.Errors) != 1 || conflict.Errors[0].Message != "change target unavailable" || resolved != before {
			t.Fatal(conflict, resolved-before)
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
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY);CREATE TABLE files(id INTEGER PRIMARY KEY);CREATE TABLE hidden(id INTEGER PRIMARY KEY);CREATE TABLE attachments(post INTEGER NOT NULL,file INTEGER NOT NULL,PRIMARY KEY(post,file));INSERT INTO posts VALUES(1)")
	counter := &counting{Runner: db}
	calls, checks := 0, 0
	cfg := engine.Config{
		Many: []engine.Many{{Table: "attachments", From: engine.End{Table: "posts", Column: "post"}, To: engine.End{Table: "files", Column: "file"}, Set: "setFiles"}},
		Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "setFiles" {
				checks++
			}
			if a.Resource == "Hidden" {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		},
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {}, "files": {}, "hidden": {}}, func(_ context.Context, r engine.Runner, names []string) (map[string]string, error) {
			calls++
			if r != counter || !slices.Equal(names, []string{"files", "posts"}) {
				t.Errorf("unexpected scope %v", names)
			}
			return map[string]string{"posts": "{}"}, nil
		})},
	}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	for _, show := range []bool{false, true} {
		const query = `query($show:Boolean!){
			cms{name ...Preferences}
			rights:cmsItemPermissions(collection:posts,id:1){delete ...Links}
		}
		fragment Links on CmsItemPermissions{allowed:memberships @include(if:$show)}
		fragment Preferences on CmsCollection {view:defaultView @include(if:$show) relations:memberships @include(if:$show){name}}`
		checks = 0
		counter.queries.Store(0)
		data := success(t, e.ExecuteOn(t.Context(), counter, query, "", map[string]any{"show": show}))
		rows := data["cms"].([]any)
		if len(rows) != 2 || rows[0].(map[string]any)["view"] != nil || show && (calls != 1 || rows[1].(map[string]any)["view"] != "{}") || !show && calls != 0 {
			t.Fatal(calls, rows)
		}
		allowed := data["rights"].(map[string]any)["allowed"]
		links := rows[1].(map[string]any)["relations"]
		if counter.queries.Load() != 1 || !show && (checks != 0 || allowed != nil || links != nil) || show && (checks != 2 || allowed.([]any)[0] != "files" || links.([]any)[0].(map[string]any)["name"] != "files") {
			t.Fatal(checks, data, counter.queries.Load())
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
		cfg.Discovery.Overrides[0].Loaders = map[string]engine.Loader{"preview": {Key: "body", Load: func(_ context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
			if !slices.Equal(keys, []string{"key-a"}) {
				return nil, fmt.Errorf("expected physical keys, got %v", keys)
			}
			return map[string]any{"key-a": "A"}, nil
		}}}
		cfg.Extensions = []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"documents": {Display: "body"}}, nil)}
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
		for _, fields := range []string{"body preview", "preview body"} {
			record := &recordQuery{Runner: db}
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, record, "{documents{"+fields+"}}", "", nil)))
			if string(got) != `{"documents":[{"body":"a","preview":"A"},{"body":"a","preview":"A"}]}` || strings.Count(record.query, d.Quote("body")) != 1 {
				t.Fatal(fields, string(got), record.query)
			}
		}
		for _, tc := range []struct{ filter, sql string }{
			{`and:[{eq:"a"},{not:{neq:"a"}}]`, "body='key-a' AND NOT(body<>'key-a')"},
			{`or:[{eq:"c"},{eq:"a"}]`, "body='key-c' OR body='key-a'"},
			{`not:{eq:"a"}`, "NOT(body='key-a')"},
		} {
			got, _ := json.Marshal(call("{documents(where:{body:{" + tc.filter + "}}){id}}"))
			want := orderedKeys(t, db, "SELECT id FROM documents WHERE "+tc.sql+" ORDER BY id")
			if string(got) != string(want) {
				t.Fatal(tc.filter, string(got), string(want))
			}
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

func TestCMSReverseLinks(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, `CREATE TABLE people(id INTEGER PRIMARY KEY);
 CREATE TABLE papers(id INTEGER PRIMARY KEY,author_id INTEGER REFERENCES people(id),reviewer_id INTEGER REFERENCES people(id));
 INSERT INTO people VALUES(1),(2);
 INSERT INTO papers VALUES(10,1,2),(11,2,1)`)
	type deny struct{}
	cfg := engine.Config{Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"people": {}, "papers": {}}, nil)},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			// The foreign key remains readable even when filtering by it is denied.
			col, _ := ctx.Value(deny{}).(string)
			if col == "author_id" && slices.Contains(a.Filters, col) || col == "papersByAuthor" && slices.Contains(a.Reads, col) {
				return engine.Grant{}, errors.New("restricted")
			}
			return engine.Grant{}, nil
		}}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	counter := &counting{Runner: db}
	const meta = `{cms{name filterRelations{name target} fields{name reverse operators}}}`
	const page = `query($after:ID){people(where:{id:{eq:1}}){papersByAuthor(after:$after){id cursor}}}`
	for _, col := range []string{"", "papersByAuthor", "author_id", ""} {
		ctx := context.WithValue(t.Context(), deny{}, col)
		before := counter.queries.Load()
		fields := map[string]any{}
		for _, collection := range success(t, e.ExecuteOn(ctx, counter, meta, "", nil))["cms"].([]any) {
			item := collection.(map[string]any)
			if item["name"] == "people" {
				links := item["filterRelations"].([]any)
				hasAuthor := slices.ContainsFunc(links, func(v any) bool {
					r := v.(map[string]any)
					return r["name"] == "papersByAuthor" && r["target"] == "papers"
				})
				if hasAuthor != (col != "author_id") {
					t.Fatal("filter and read access differ", col, links)
				}
			}
			for _, v := range item["fields"].([]any) {
				f := v.(map[string]any)
				if f["name"] == "authorId" && (len(f["operators"].([]any)) == 0) != (col == "author_id") {
					t.Fatal(f)
				}
				fields[f["name"].(string)] = f["reverse"]
			}
		}
		want := "papersByAuthor"
		if col != "" {
			want = ""
		}
		if counter.queries.Load() != before || fields["reviewerId"] != "papersByReviewer" || fields["authorId"] != want {
			t.Fatalf("bad metadata %v for %q", fields, col)
		}
		r := e.ExecuteOn(ctx, counter, page, "", nil)
		if col != "" {
			if len(r.Errors) == 0 || counter.queries.Load() != before {
				t.Fatal("forbidden reverse relation reached SQL")
			}
			continue
		}
		item := success(t, r)["people"].([]any)[0].(map[string]any)["papersByAuthor"].([]any)[0].(map[string]any)
		if item["id"] != "10" || counter.queries.Load() != before+1 {
			t.Fatal(item)
		}
		other := strings.Replace(page, "papersByAuthor", "papersByReviewer", 1)
		if len(e.ExecuteOn(ctx, counter, other, "", map[string]any{"after": item["cursor"]}).Errors) == 0 || counter.queries.Load() != before+1 {
			t.Fatal("cursor crossed relationships")
		}
	}
}

func TestItemAccess(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE pages(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20),title TEXT,owner_id VARCHAR(20),secret_note TEXT,state VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE pages") })
		exec(t, db, "INSERT INTO pages VALUES(1,'A','draft','alice',NULL,'draft'),(2,'A','live','bob',NULL,'published'),(3,'B','other','alice',NULL,'draft'),(4,'A','hidden','bob',NULL,'hidden')")
		type deny struct{}
		e := setup(t, db, d, &engine.Config{Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"pages": {Display: "title"}}, nil)}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g := engine.Grant{Tenant: "A"}
			if ctx.Value(deny{}) != nil || slices.Contains(a.Fields, "secret_note") {
				return g, errors.New("denied")
			}
			switch a.Action {
			case "get":
				g.Match = map[string]any{"owner_id": "alice"}
			case "update":
				if slices.Contains(a.Inputs, "state") {
					return g, errors.New("workflow")
				}
				if slices.Contains(a.Inputs, "owner_id") {
					g.Match = map[string]any{"owner_id": "alice"}
				} else {
					g.Match = map[string]any{"state": "draft"}
				}
			case "delete":
				g.Match = map[string]any{"owner_id": "alice"}
			}
			return g, nil
		}})
		counter := &counting{Runner: db}
		const doc = `query Permissions($collection:CmsCollectionName!,$id:ID!){rights:cmsItemPermissions(collection:$collection,id:$id){update delete}}`
		check := func(ctx context.Context, id int, want string, n int64) {
			t.Helper()
			before := counter.queries.Load()
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, counter, doc, "", map[string]any{"collection": "pages", "id": id})))
			if string(got) != want || int64(counter.queries.Load()-before) != n {
				t.Fatalf("id %d: %s / SQL %d", id, got, counter.queries.Load()-before)
			}
		}
		check(t.Context(), 1, `{"rights":{"delete":true,"update":["title"]}}`, 1)
		exec(t, db, "UPDATE pages SET state='published' WHERE id=1")
		check(t.Context(), 1, `{"rights":{"delete":true,"update":[]}}`, 1)
		for _, id := range []int{2, 3, 4, 5} {
			check(t.Context(), id, `{"rights":null}`, 1)
		}
		check(context.WithValue(t.Context(), deny{}, true), 1, `{"rights":null}`, 0)
	})
}

func TestTransitionScopes(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE teams(id INTEGER PRIMARY KEY,region VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE teams") })
		exec(t, db, "CREATE TABLE jobs(id INTEGER PRIMARY KEY,team_id INTEGER,state VARCHAR(16),owner_id INTEGER,title VARCHAR(8),FOREIGN KEY(team_id) REFERENCES teams(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE jobs") })
		exec(t, db, "INSERT INTO teams VALUES(1,'east'),(2,'west')")
		exec(t, db, "INSERT INTO jobs VALUES(1,1,'draft',7,'a'),(2,2,'draft',7,'b'),(3,1,'draft',8,'c'),(4,1,'draft',7,'d'),(5,1,'live',7,'e')")
		type hidden struct{}
		type keyOnly struct{}
		calls := 0
		api := setup(t, db, d, &engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "jobs", Writable: []string{"title"}}}}, Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"jobs": {
			Display: "title", StateField: "state", EditableState: "draft", PublishedValue: "live", Fields: map[string]cmsmeta.Label{"state": {Options: []string{"draft", "live"}}},
			Transitions: []cmsmeta.Transition{{Name: "publishJob", From: "draft", To: "live", Zh: "发布", En: "Publish"}},
		}}, nil)}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName == "teams" {
				return engine.Grant{Match: map[string]any{"region": "east"}}, nil
			}
			if a.Custom {
				calls++
				return engine.Grant{Inherit: true, MatchAny: []map[string]any{{"owner_id": engine.IDSet{7, 9}}, {"owner_id": 10}}}, nil
			}
			if ctx.Value(keyOnly{}) != nil && len(a.Reads) == 1 {
				return engine.Grant{}, errors.New("no key access")
			}
			if ctx.Value(hidden{}) != nil && slices.Contains(a.Reads, "state") {
				return engine.Grant{}, errors.New("hidden state")
			}
			if a.Action == "get" {
				return engine.Grant{Match: map[string]any{"id": engine.IDSet{1, 2, 3, 5}}}, nil
			}
			return engine.Grant{}, nil
		}})
		ctx := t.Context()
		mutate := func(ctx context.Context, id int, want bool) {
			t.Helper()
			writes := &counting{Runner: db}
			res := api.ExecuteOn(ctx, writes, `mutation($id:ID!){publishJob(id:$id)}`, "", map[string]any{"id": id})
			if (len(res.Errors) == 0) != want || writes.queries.Load() != 0 || writes.execs.Load() > 1 || want && writes.execs.Load() != 1 {
				t.Fatal(id, res, writes.queries.Load(), writes.execs.Load())
			}
		}
		mutate(ctx, 2, false)
		counter := &counting{Runner: db}
		check := func(ctx context.Context, id int, want string) {
			t.Helper()
			before := counter.queries.Load()
			data, _ := json.Marshal(success(t, api.ExecuteOn(ctx, counter, `query($id:ID!){rights:cmsItemPermissions(collection:jobs,id:$id){steps:transitions}}`, "", map[string]any{"id": id})))
			if string(data) != want || counter.queries.Load() != before+1 {
				t.Fatal(id, string(data), counter.queries.Load())
			}
		}
		calls = 0
		success(t, api.Execute(ctx, `{cmsItemPermissions(collection:jobs,id:1){delete}}`, "", nil))
		if calls != 0 {
			t.Fatal("unselected transition authorized")
		}
		const none = `{"rights":{"steps":[]}}`
		check(ctx, 1, `{"rights":{"steps":["publishJob"]}}`)
		for _, id := range []int{2, 3, 5} {
			check(ctx, id, none)
			mutate(ctx, id, false)
		}
		check(ctx, 4, `{"rights":null}`)
		mutate(ctx, 4, false)
		restricted := context.WithValue(ctx, hidden{}, true)
		check(restricted, 1, none)
		mutate(restricted, 1, false)
		mutate(context.WithValue(ctx, keyOnly{}, true), 1, false)
		exec(t, db, "UPDATE teams SET region='west' WHERE id=1")
		mutate(ctx, 1, false)
		exec(t, db, "UPDATE teams SET region='east' WHERE id=1")
		mutate(ctx, 1, true)
		check(ctx, 1, none)
		mutate(ctx, 1, false)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM jobs WHERE state=CASE WHEN id IN (1,5) THEN 'live' ELSE 'draft' END").Scan(&n); err != nil || n != 5 {
			t.Fatal(n, err)
		}
	})
}

func TestCMSCreateOnly(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT NOT NULL,note TEXT);CREATE TABLE incomplete(id INTEGER PRIMARY KEY,title TEXT NOT NULL,note TEXT NOT NULL)")
	e := setup(t, db, sqlite.Dialect{}, &engine.Config{
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {}, "incomplete": {}}, nil)},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "create" && slices.Equal(a.Inputs, []string{"title"}) {
				return engine.Grant{}, nil
			}
			return engine.Grant{}, errors.New("denied")
		},
	})
	counter := &counting{Runner: db}
	data := success(t, e.ExecuteOn(t.Context(), counter, "{cms{name canRead canCreate canDelete live count fields{name writable creatable operators sortable} filterRelations{name} defaultView}}", "", nil))
	got, err := json.Marshal(data["cms"])
	if err != nil || string(got) != `[{"canCreate":true,"canDelete":false,"canRead":false,"count":false,"defaultView":null,"fields":[{"creatable":true,"name":"title","operators":[],"sortable":false,"writable":false}],"filterRelations":[],"live":false,"name":"posts"}]` {
		t.Fatalf("%s %v", got, err)
	}
	if rows := success(t, e.ExecuteOn(t.Context(), counter, "{cms{name}}", "", nil))["cms"].([]any); len(rows) != 1 || rows[0].(map[string]any)["name"] != "posts" {
		t.Fatal(rows)
	}
	if counter.queries.Load()+counter.execs.Load() != 0 {
		t.Fatal("metadata queried business tables")
	}
}

func TestCMSMixedFields(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE bids(id "+generatedKeyType(d)+", name VARCHAR(30) NOT NULL, price SMALLINT NOT NULL, note VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE bids") })
		api := setup(t, db, d, &engine.Config{
			Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"bids": {Display: "price"}}, nil)},
			Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
				for _, f := range a.Fields {
					if f == "note" || f == "price" && a.Action != "create" {
						return engine.Grant{}, errors.New("denied")
					}
				}
				return engine.Grant{}, nil
			},
		})
		counter := &counting{Runner: db}
		ctx := t.Context()
		data := success(t, api.ExecuteOn(ctx, counter, `{cms{display canRead canCreate fields{name readable writable creatable sortable groupable operators metrics searchKind}}}`, "", nil))
		item := data["cms"].([]any)[0].(map[string]any)
		if item["display"] != "id" || item["canRead"] != true || item["canCreate"] != true || counter.queries.Load() != 0 {
			t.Fatal(item)
		}
		light := success(t, api.ExecuteOn(ctx, counter, `{cms{display canRead canCreate}}`, "", nil))["cms"].([]any)[0].(map[string]any)
		for k, v := range light {
			if item[k] != v {
				t.Fatal(light, item)
			}
		}
		fields := map[string]map[string]any{}
		for _, raw := range item["fields"].([]any) {
			f := raw.(map[string]any)
			fields[f["name"].(string)] = f
		}
		price := fields["price"]
		if len(fields) != 3 || price["searchKind"] != nil || fields["name"]["readable"] != true || price["creatable"] != true || price["readable"] != false || price["sortable"] != false || price["writable"] != false || price["groupable"] != false || len(price["operators"].([]any))+len(price["metrics"].([]any)) != 0 {
			t.Fatal(fields)
		}
		if res := api.Execute(ctx, `mutation{bids(insert:{name:"test",price:20}){price}}`, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
			t.Fatal(res)
		}
		success(t, api.Execute(ctx, `mutation{bids(insert:{name:"test",price:30}){id name}}`, "", nil))
		var n, sum int
		if err := db.QueryRow("SELECT count(*),sum(price) FROM bids").Scan(&n, &sum); err != nil || n != 1 || sum != 30 {
			t.Fatal(err, n, sum)
		}
	})
}

func TestCMSDeleteAction(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT); CREATE TABLE notes(id INTEGER PRIMARY KEY)")
	type editor struct{}
	calls := 0
	drop := engine.Action{Resource: "Post", Type: gql.NewNonNull(gql.Boolean), Args: gql.FieldConfigArgument{"ids": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(gql.ID)))}}, Run: func(context.Context, engine.Runner, engine.Grant, map[string]any) (any, error) {
		calls++
		return true, nil
	}}
	cfg := engine.Config{Resources: []engine.Resource{{Table: "posts", Name: "Post", Fields: []string{"id", "title"}}, {Table: "notes", Name: "Note", Fields: []string{"id"}}},
		Actions:    map[string]engine.Action{"removePosts": drop, "archivePosts": drop},
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {DeleteAction: "removePosts", Actions: []string{"archivePosts"}}}, nil)},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if (a.Action == "removePosts" || a.Action == "archivePosts") && (!a.Custom || !slices.Equal(a.Inputs, []string{"ids"}) || ctx.Value(editor{}) == nil) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{}, nil
		}}
	for _, ro := range []bool{false, true} {
		cfg.ReadOnly = ro
		api := setup(t, db, sqlite.Dialect{}, &cfg)
		for _, edit := range []bool{false, true, false} {
			ctx := t.Context()
			if edit {
				ctx = context.WithValue(ctx, editor{}, true)
			}
			data := success(t, api.Execute(ctx, `{cms{canDelete deleteAction actions}}`, "", nil))
			row := data["cms"].([]any)[0].(map[string]any)
			allowed := edit && !ro
			action := ""
			if allowed {
				action = "removePosts"
			}
			want := []any{}
			if allowed {
				want = append(want, "archivePosts")
			}
			if !slices.Equal(row["actions"].([]any), want) || row["canDelete"] != allowed || row["deleteAction"] != action {
				t.Fatal(row)
			}
			if r := api.Execute(ctx, `mutation{removePosts(ids:[1])}`, "", nil); (len(r.Errors) == 0) != allowed {
				t.Fatal(r.Errors)
			}
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	cfg.ReadOnly = false
	for _, edit := range []func(*engine.Action){
		func(a *engine.Action) { a.Resource = "Note" },
		func(a *engine.Action) { a.Args = nil },
		func(a *engine.Action) { a.Type = gql.String },
	} {
		bad := drop
		edit(&bad)
		cfg.Actions["removePosts"] = bad
		if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, cfg); err == nil || !strings.Contains(err.Error(), "invalid CMS delete action") {
			t.Fatal(err)
		}
	}
}

func TestCMSSearchKinds(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY, body TEXT, rank SMALLINT, cost DECIMAL, hidden TEXT, restricted TEXT, payload TEXT)")
	api := setup(t, db, sqlite.Dialect{}, &engine.Config{
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"entries": {Fields: map[string]cmsmeta.Label{
			"body": {Control: "textarea"}, "hidden": {NoSearch: true}, "payload": {Control: "file"},
		}}}, nil)},
		Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if slices.Contains(a.Filters, "restricted") {
				return engine.Grant{}, errors.New("restricted")
			}
			return engine.Grant{}, nil
		},
	})
	counter := &counting{Runner: db}
	data := success(t, api.ExecuteOn(t.Context(), counter, `{cms{fields{name searchKind operators}}}`, "", nil))
	fields := data["cms"].([]any)[0].(map[string]any)["fields"].([]any)
	want := map[string]any{"body": "text", "id": "int64", "rank": "int16", "cost": "decimal", "hidden": nil, "restricted": nil, "payload": nil}
	if len(fields) != len(want) || counter.queries.Load() != 0 {
		t.Fatal(fields)
	}
	for _, raw := range fields {
		f := raw.(map[string]any)
		name := f["name"].(string)
		if expected, ok := want[name]; !ok || f["searchKind"] != expected || (len(f["operators"].([]any)) == 0) != (name == "restricted") {
			t.Error(f)
		}
	}
}

func TestCMSSingleton(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE preferences(id "+generatedKeyType(d)+",tenant_id VARCHAR(12) NOT NULL, title VARCHAR(50) NOT NULL, UNIQUE(tenant_id,title))")
		defer db.Exec("DROP TABLE preferences")
		exec(t, db, "INSERT INTO preferences(tenant_id,title) VALUES('A','one'),('B','two')")
		cfg := engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "preferences", Tenant: "tenant_id", Fields: []string{"id", "title"}, Writable: []string{"title"}, Operations: []string{"list", "get", "update"}}}, Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"preferences": {Display: "title", Singleton: true}}, nil)}}
		reject := func(want string) {
			t.Helper()
			if _, err := engine.New(t.Context(), db, d, cfg); err == nil || !strings.Contains(err.Error(), want) {
				t.Fatal(want, err)
			}
		}
		reject("expected a unique key")
		exec(t, db, "CREATE UNIQUE INDEX preferences_tenant ON preferences(tenant_id)")
		cfg.Resources[0].Delete = true
		cfg.Resources[0].Operations = []string{"list", "get", "update", "delete"}
		reject("cannot allow delete")
		cfg.Resources[0].Delete = false
		cfg.Resources[0].Operations = []string{"list", "get", "update"}
		api := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		meta := success(t, api.ExecuteOn(ctx, counter, "{cms{name singleton canCreate canDelete}}", "", nil))
		if got, _ := json.Marshal(meta); string(got) != `{"cms":[{"canCreate":false,"canDelete":false,"name":"preferences","singleton":true}]}` || counter.queries.Load() != 0 {
			t.Fatal(string(got), counter.queries.Load())
		}
		for _, tc := range []struct{ tenant, want string }{{"A", `[{"title":"one"}]`}, {"B", `[{"title":"two"}]`}, {"C", "[]"}} {
			before := counter.queries.Load()
			data := success(t, api.ExecuteOn(context.WithValue(ctx, identity{}, tc.tenant), counter, "{preferences{title}}", "", nil))
			if got, _ := json.Marshal(data["preferences"]); string(got) != tc.want || counter.queries.Load() != before+1 {
				t.Fatal(tc, string(got), counter.queries.Load())
			}
		}
		for _, arg := range []string{`insert:{title:"extra"}`, `id:1,delete:true`} {
			if r := api.Execute(ctx, "mutation{preferences("+arg+"){id}}", "", nil); len(r.Errors) == 0 {
				t.Fatal(arg, r)
			}
		}
		success(t, api.Execute(ctx, `mutation{preferences(id:1,update:{title:"new"}){title}}`, "", nil))
		var a, b string
		if err := db.QueryRow("SELECT a.title,b.title FROM preferences a,preferences b WHERE a.tenant_id='A' AND b.tenant_id='B'").Scan(&a, &b); err != nil || a != "new" || b != "two" {
			t.Fatal(a, b, err)
		}
		cfg.Resources[0].Operations = append(cfg.Resources[0].Operations, "create")
		api = setup(t, db, d, &cfg)
		ctx = context.WithValue(ctx, identity{}, "C")
		const create = `mutation($title:String!){preferences(insert:{title:$title}){title}}`
		// Two stale empty editors must never overwrite each other.
		type outcome struct {
			title  string
			result *gql.Result
		}
		results := make(chan outcome, 2)
		for _, title := range []string{"alpha", "beta"} {
			go func() { results <- outcome{title, api.Execute(ctx, create, "", map[string]any{"title": title})} }()
		}
		winner := ""
		for range 2 {
			r := <-results
			if len(r.result.Errors) == 1 {
				if path, _ := json.Marshal(r.result.Errors[0].Extensions["inputPath"]); string(path) != `["insert",0]` {
					t.Fatal(r.result.Errors, string(path))
				}
				continue
			}
			data := success(t, r.result)
			if got, _ := json.Marshal(data["preferences"]); winner != "" || string(got) != `[{"title":"`+r.title+`"}]` {
				t.Fatal(winner, string(got))
			}
			winner = r.title
		}
		var saved string
		var count int
		if err := db.QueryRow("SELECT count(*),min(title) FROM preferences WHERE tenant_id='C'").Scan(&count, &saved); err != nil || count != 1 || saved != winner {
			t.Fatal(err, count, saved, winner)
		}
	})
}

func BenchmarkCMSProjection(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT NOT NULL,body TEXT,status TEXT,slug TEXT,author TEXT,summary TEXT,notes TEXT,priority INTEGER,score INTEGER)")
	api := setup(b, db, sqlite.Dialect{}, &engine.Config{Policy: policy, Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {Display: "title"}}, nil)}})
	defer api.Retire()
	ctx := context.WithValue(b.Context(), identity{}, "A")
	for _, fields := range []string{"name", "name display canCreate", "name display canCreate fields{name readable writable operators}"} {
		b.Run(fields, func(b *testing.B) {
			doc := "{cms{" + fields + "}}"
			if rows := success(b, api.Execute(ctx, doc, "", nil))["cms"].([]any); len(rows) != 1 {
				b.Fatal(rows)
			}
			b.ReportAllocs()
			for b.Loop() {
				if res := api.Execute(ctx, doc, "", nil); len(res.Errors) > 0 {
					b.Fatal(res.Errors)
				}
			}
		})
	}
}

func TestCMSCollectionProjection(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE posts(id INTEGER PRIMARY KEY,title TEXT NOT NULL,note TEXT)")
	var checks []string
	api := setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		checks = append(checks, a.Action+":"+strings.Join(a.Fields, ","))
		return engine.Grant{}, nil
	}, Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"posts": {Display: "title"}}, nil)}})
	defer api.Retire()
	counter := &counting{Runner: db}
	for _, test := range []struct {
		fields, want string
		checks       []string
	}{
		{"name fields @skip(if:true){name}", `[{"name":"posts"}]`, []string{"list:id"}},
		{"label:display", `[{"label":"title"}]`, []string{"list:id", "list:title"}},
	} {
		checks = nil
		data := success(t, api.ExecuteOn(t.Context(), counter, "{cms{...Card}} fragment Card on CmsCollection{"+test.fields+"}", "", nil))
		got, err := json.Marshal(data["cms"])
		if err != nil || string(got) != test.want || !slices.Equal(checks, test.checks) || counter.queries.Load()+counter.execs.Load() != 0 {
			t.Fatal(string(got), err, checks)
		}
	}
}
