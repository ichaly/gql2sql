package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestNameHints(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE people(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), full_name VARCHAR(40))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE people") })
		exec(t, db, "CREATE TABLE tasks(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), owner_id INTEGER, editor_id INTEGER, FOREIGN KEY(owner_id) REFERENCES people(id), FOREIGN KEY(editor_id) REFERENCES people(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE tasks") })
		exec(t, db, "INSERT INTO people VALUES(1,'A','Ada'),(2,'A','Lin'),(3,'B','Sam')")
		exec(t, db, "INSERT INTO tasks VALUES(1,'A',1,2),(2,'B',3,3)")
		type denied struct{}
		display := func(column string) engine.Extension {
			return func(s *engine.Schema) error {
				_, err := s.Display("people", column)
				return err
			}
		}
		cfg := engine.Config{Discovery: &engine.Discovery{}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if field, _ := ctx.Value(denied{}).(string); field != "" && slices.Contains(a.Fields(), field) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		c := &counting{Runner: db}
		run := func(e *engine.Engine, user context.Context, doc string, want ...engine.NameHint) {
			t.Helper()
			var got []engine.NameHint
			user = engine.WithQueryObserver(user, engine.QueryObserver{MissingName: func(h engine.NameHint) { got = append(got, h) }})
			n := c.queries.Load()
			success(t, e.ExecuteOn(user, c, doc, "", nil))
			if c.queries.Load() != n+1 || !slices.Equal(got, want) {
				t.Fatalf("%s: got %+v, want %+v, SQL %d", doc, got, want, c.queries.Load()-n)
			}
		}
		run(setup(t, db, d, &cfg), ctx, `{people{id} tasks{ownerId}}`)
		for _, bad := range [][]engine.Extension{{display("tenant_id")}, {display("full_name"), display("full_name")}} {
			cfg.Extensions = bad
			if _, err := engine.New(ctx, db, d, cfg); err == nil {
				t.Fatal("invalid display accepted")
			}
		}
		cfg.Extensions = []engine.Extension{display("full_name")}
		e := setup(t, db, d, &cfg)
		own := engine.NameHint{Table: "people", Path: "who", Key: "id", Name: "fullName"}
		owner := engine.NameHint{Table: "people", Path: "jobs", Key: "ownerId", Name: "fullName", Relationship: "owner"}
		editor := engine.NameHint{Table: "people", Path: "jobs", Key: "editorId", Name: "fullName", Relationship: "editor"}
		run(e, ctx, `{who:people{ref:id fullName @skip(if:true)}}`, own)
		run(e, ctx, `{who:people(orderBy:{fullName:asc}){id}}`, own)
		run(e, ctx, `{people(where:{and:[{not:{fullName:{eq:"Lin"}}}]}){id}}`)
		run(e, ctx, `{people(where:{id:{eq:3}}){id} jobs:tasks(limit:0){ownerId}}`)
		run(e, ctx, `{people{countRows} jobs:tasks{ownerId editorId}}`, editor, owner)
		run(e, ctx, `{jobs:tasks{ownerId editorId user:owner{id label:fullName}}}`, editor)
		run(e, ctx, `{jobs:tasks{ownerId} people{id fullName}}`)
		run(e, ctx, `{jobs:tasks{ownerId} people(limit:0){id fullName}}`, owner)
		run(e, ctx, `{people{id fullName jobs:tasksByOwner{ownerId editorId}}}`, engine.NameHint{Path: "people.jobs", Table: "people", Key: "editorId", Name: "fullName", Relationship: "editor"})
		run(e, ctx, `{all:people{jobs:tasksByOwner{ownerId}}}`, engine.NameHint{Path: "all.jobs", Table: "people", Key: "ownerId", Name: "fullName", Relationship: "owner"})
		run(e, context.WithValue(ctx, denied{}, "owner"), `{jobs:tasks{ownerId}}`)
		run(e, context.WithValue(ctx, denied{}, "full_name"), `{who:people{id} jobs:tasks{ownerId}}`)
	})
}
