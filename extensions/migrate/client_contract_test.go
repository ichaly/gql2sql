//go:build graphql_client

package migrate_test

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/migrate"
	"gitee.com/ichaly/gql2sql/internal/testclient"
)

func TestMigrationClient(t *testing.T) {
	for _, c := range databases() {
		t.Run(c.dialect, func(t *testing.T) {
			db, exec := c.open(t)
			exec("CREATE TABLE untouched(id INTEGER PRIMARY KEY)")
			defer exec("DROP TABLE untouched")
			exec("INSERT INTO untouched VALUES(7)")
			exec("CREATE TABLE authors(id INTEGER PRIMARY KEY,name VARCHAR(40) NOT NULL,rating INTEGER NOT NULL DEFAULT 9)")
			defer exec("DROP TABLE authors")
			exec("INSERT INTO authors(id,name) VALUES(1,'Ada')")
			type actor struct{}
			var denied atomic.Int32
			scope := migrate.Config{DB: db, Dialect: c.dialect, Schema: c.name, Tables: []string{"authors"}, Authorize: func(ctx context.Context, op, version string) error {
				user := ctx.Value(actor{})
				if user == "A" || user == "B" && op != "schemaApply" {
					return nil
				}
				denied.Add(1)
				return errors.New("private authorization detail")
			}}
			build := func(ops *engine.Management, ro bool) *engine.Engine {
				t.Helper()
				api, err := engine.New(t.Context(), db, c.d, engine.Config{ReadOnly: ro, Management: ops, Resources: []engine.Resource{{Table: "untouched", Fields: []string{"id"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(api.Retire)
				return api
			}
			management := func() *engine.Management {
				t.Helper()
				m, err := (migrate.Sources{"store": scope}).Management()
				if err != nil {
					t.Fatal(err)
				}
				return m
			}
			// Use the vendor's own snapshot as the host-approved target.
			snapshot := build(management(), true).Execute(context.WithValue(t.Context(), actor{}, "A"), "{schemaSnapshot(source:store){document hash}}", "", nil)
			if len(snapshot.Errors) != 0 {
				t.Fatal(snapshot.Errors)
			}
			target := snapshot.Data.(map[string]any)["schemaSnapshot"].(map[string]any)
			scope.Versions = map[string]migrate.Version{"v2": {Document: target["document"].(string)}}
			exec("ALTER TABLE authors DROP COLUMN rating")
			ops := management()
			mux := http.NewServeMux()
			mux.Handle("/off", build(nil, false))
			mux.Handle("/read", build(ops, true))
			mux.Handle("/graphql", build(ops, false))
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mux.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), actor{}, r.Header.Get("X-Tenant"))))
			})
			testclient.Run(t, handler, "../../cms/tests/migrate.mjs", c.dialect, target["hash"].(string))
			if denied.Load() != 4 {
				t.Fatal("unexpected permission checks", denied.Load())
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM authors,untouched WHERE authors.id=1 AND name='Ada' AND rating=9 AND untouched.id=7").Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}
