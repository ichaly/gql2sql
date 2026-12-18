package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"

	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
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
