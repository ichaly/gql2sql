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

func TestValidateInput(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(40))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE folders") })
		exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),folder_id INTEGER,title VARCHAR(40),body VARCHAR(80),FOREIGN KEY(folder_id) REFERENCES folders(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE entries") })
		const rule = "Provide a title with new entries and nonempty bodies."
		invalid := errors.New("missing title")
		type verified struct{}
		validate := func(s *engine.Schema) error {
			return s.OnWrite("entries", rule, engine.WriteHooks{ValidateInput: func(ctx context.Context, in engine.WriteInput) error {
				if ctx.Value(verified{}) != "A" {
					return errors.New("missing authenticated identity")
				}
				title, supplied := in.Value("title")
				body, _ := in.Value("body")
				if (in.Creating || supplied || body != nil) && (title == nil || title == "") {
					return invalid
				}
				return nil
			}})
		}
		cfg := engine.Config{Policy: policy, Extensions: []engine.Extension{validate}, Authenticate: func(ctx context.Context, _ engine.Runner) (context.Context, error) {
			return context.WithValue(ctx, verified{}, ctx.Value(identity{})), nil
		}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api := setup(t, db, d, &cfg)
		const schema = `{__type(name:"Mutation"){fields{name description}}}`
		check := func(e *engine.Engine, want bool) {
			b, _ := json.Marshal(success(t, e.Execute(ctx, schema, "", nil)))
			if strings.Contains(string(b), rule) != want {
				t.Fatal(string(b))
			}
		}
		check(api, true)
		check(setup(t, db, d, &engine.Config{Policy: policy}), false)
		cfg.Extensions = append(cfg.Extensions, validate)
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("duplicate validation")
		}
		doc := `mutation{entries(insert:[{id:1,title:"A"},{id:2,title:"B"}]){id}}`
		c := &counting{Runner: db}
		bad := strings.Replace(doc, `title:"B"`, `title:""`, 1)
		if res := api.ExecuteOn(ctx, c, bad, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != invalid.Error() || c.queries.Load() != 0 || c.execs.Load() != 0 {
			t.Fatal(res, c.queries.Load(), c.execs.Load())
		}
		success(t, api.Execute(ctx, doc, "", nil))
		success(t, api.Execute(ctx, `mutation{entries(id:1,update:{body:null}){id}}`, "", nil))
		for _, query := range []string{
			`mutation{entries(id:1,update:{title:null}){id}}`,
			`mutation{entries(changes:[{id:1,patch:{title:"changed"}},{id:2,patch:{body:"text"}}]){id}}`,
			`mutation{entries(upsert:{id:1,title:""}){id}}`,
			`mutation{entries(upsert:{id:3,title:""}){id}}`,
			`mutation{folders(insert:{id:9,name:"nested",entries:[{id:4,title:""}]}){id}}`,
			`mutation{a:entries(id:1,update:{title:"changed"}){id} b:entries(id:2,update:{title:""}){id}}`,
		} {
			if res := api.Execute(ctx, query, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != invalid.Error() {
				t.Fatal(query, res.Errors)
			}
		}
		var n int
		if err := db.QueryRow("SELECT (SELECT count(*) FROM folders)+(SELECT count(*) FROM entries WHERE title NOT IN ('A','B') OR title IS NULL OR body IS NOT NULL OR id>2)").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
	})
}

func TestInsertDefaults(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE folders") })
		exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),folder_id INTEGER,title VARCHAR(40) NOT NULL,body TEXT,score SMALLINT DEFAULT 0,FOREIGN KEY(folder_id) REFERENCES folders(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE entries") })
		type source struct{}
		var calls int
		defaults := func(s *engine.Schema) error {
			return s.OnWrite("entries", "Policy defaults.", engine.WriteHooks{InsertDefaults: func(ctx context.Context) map[string]any {
				calls++
				values, _ := ctx.Value(source{}).(map[string]any)
				return values
			}})
		}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "create" && ctx.Value(identity{}) == "B" && slices.Contains(a.Inputs, "score") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}, Extensions: []engine.Extension{defaults, func(s *engine.Schema) error {
			return s.OnWrite("entries", "No negative score.", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
				if n, _ := in.Value("score"); n != nil && n.(int) < 0 {
					return errors.New("negative score")
				}
				return nil
			}})
		}}}
		e := setup(t, db, d, &cfg)
		base := context.WithValue(t.Context(), identity{}, "A")
		ctx := context.WithValue(base, source{}, map[string]any{"score": 7, "body": "default"})
		const doc = `mutation{entries(insert:[{id:1,title:"A",body:null},{id:2,title:"B",score:0}]){id}}`
		success(t, e.Execute(ctx, doc, "", nil))
		if calls != 1 {
			t.Fatal(calls)
		}
		success(t, e.Execute(ctx, `mutation{entries(upsert:{id:2,title:"C"}){id}}`, "", nil))
		success(t, e.Execute(ctx, `mutation{entries(upsert:{id:3,title:"D"}){id}}`, "", nil))
		success(t, e.Execute(ctx, `mutation{folders(insert:{id:1,entries:[{id:4,title:"E"}]}){id}}`, "", nil))
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM entries WHERE tenant_id='A' AND ((id=1 AND body IS NULL AND score=7) OR (id=2 AND score=0 AND body='default' AND title='C') OR (id=3 AND score=7 AND body='default') OR (id=4 AND folder_id=1 AND score=7 AND body='default'))").Scan(&n); err != nil || n != 4 {
			t.Fatal(n, err)
		}
		exec(t, db, "INSERT INTO folders(id,tenant_id) VALUES(2,'A'),(3,'B')")
		link := context.WithValue(base, source{}, map[string]any{"folder_id": int64(2)})
		success(t, e.Execute(link, `mutation{entries(insert:[{id:5,title:"default"},{id:6,title:"explicit",folder:{connect:1}},{id:7,title:"clear",folder:null}]){id}}`, "", nil))
		success(t, e.Execute(link, `mutation{entries(upsert:{id:6,title:"updated"}){id}}`, "", nil))
		foreign := context.WithValue(base, source{}, map[string]any{"folder_id": 3})
		if res := e.Execute(foreign, `mutation{entries(insert:{id:8,title:"foreign"}){id}}`, "", nil); len(res.Errors) == 0 {
			t.Fatal("accepted foreign default")
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM entries WHERE (id=5 AND folder_id=2) OR (id=6 AND folder_id=1 AND title='updated') OR (id=7 AND folder_id IS NULL)").Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM entries WHERE id=8").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		for _, values := range []map[string]any{{"tenant_id": "B"}, {"folder_id": map[string]any{"insert": 1}}, {"title": "override"}, {"id": 123}, {"score": -1}, {"body": nil}, {"unknown": 1}} {
			c := &counting{Runner: db}
			if res := e.ExecuteOn(context.WithValue(base, source{}, values), c, `mutation{entries(insert:{id:8,title:"X"}){id}}`, "", nil); len(res.Errors) == 0 || c.execs.Load() != 0 || c.queries.Load() != 0 {
				t.Fatal(values, res.Errors)
			}
		}
		if res := e.Execute(context.WithValue(ctx, identity{}, "B"), doc, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
			t.Fatal(res.Errors)
		}
		cfg.Extensions = append(cfg.Extensions, defaults)
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("duplicate resolver")
		}
	})
}

func TestChangeInputPath(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE stories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),title VARCHAR(40) NOT NULL CHECK(title <> 'blocked'))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE stories") })
		exec(t, db, "INSERT INTO stories VALUES(1,'A','one'),(2,'A','two'),(3,'A','three'),(4,'B','other')")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api := setup(t, db, d, &engine.Config{Policy: policy, Extensions: []engine.Extension{func(s *engine.Schema) error {
			return s.OnWrite("stories", "Check title.", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
				if v, _ := in.Value("title"); v == "invalid" {
					return invalidStory{}
				}
				return nil
			}})
		}}})
		for _, tc := range []struct{ args, path string }{
			{`changes:[{id:2,patch:{title:"ok"}},{id:2,patch:{title:"other"}}]`, `["changes",1,"id"]`},
			{`changes:[{id:2,patch:{title:"ok"}},{id:1,patch:{}}]`, `["changes",1,"patch"]`},
			{`changes:[{id:2,patch:{title:"ok"}},{id:1,patch:{title:null}}]`, `["changes",1,"patch"]`},
			{`where:{id:{lt:3}},changes:[{id:3,patch:{title:"invalid"}},{id:2,patch:{title:"ok"}},{id:1,patch:{title:"invalid"}}]`, `["changes",2,"patch"]`},
			{`changes:[{id:1,expected:{title:{}},patch:{title:"ok"}}]`, `["changes",0,"expected"]`},
			{`changes:[{id:1,expected:{title:{eq:"stale"}},patch:{title:"ok"}}]`, "null"},
			{`changes:[{id:4,patch:{title:"ok"}}]`, "null"},
			{`changes:[{id:2,patch:{title:"ok"}},{id:1,patch:{title:"blocked"}}]`, "null"},
		} {
			res := api.Execute(ctx, `mutation{first:stories(id:3,update:{title:"changed"}){id} result:stories(`+tc.args+`){id}}`, "", nil)
			if len(res.Errors) != 1 {
				t.Fatal(tc.args, res.Errors)
			}
			issue := res.Errors[0]
			path, _ := json.Marshal(issue.Extensions["inputPath"])
			if string(path) != tc.path || len(issue.Path) != 1 || issue.Path[0] != "result" {
				t.Fatal(tc.args, issue, issue.Path, issue.Extensions)
			}
			if strings.Contains(tc.args, "invalid") && (issue.Extensions["code"] != "INVALID_STORY" || !errors.Is(issue.Cause(), invalidStory{})) {
				t.Fatal(issue)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM stories WHERE title IN ('one','two','three','other')").Scan(&n); err != nil || n != 4 {
				t.Fatal(n, err)
			}
		}
	})
}
