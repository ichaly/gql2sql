//go:build graphql_client

package console

import (
	"context"
	"database/sql"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/tests/client"
)

type managementCache struct{ ttl atomic.Int64 }

func (my *managementCache) Get(context.Context, string) (string, error) { return "", nil }
func (my *managementCache) Set(_ context.Context, _, _ string, ttl time.Duration) error {
	my.ttl.Store(int64(ttl))
	return nil
}

func TestManagementClient(t *testing.T) {
	type identity struct{}
	for _, tc := range stores {
		if tc.name == "file" {
			continue
		}
		t.Run(tc.name, func(t *testing.T) {
			d := tc.d
			dsn := os.Getenv(tc.env)
			if tc.env == "" {
				dsn = ":memory:"
			} else if dsn == "" {
				t.Skip("disposable database required")
			}
			db, err := sql.Open(tc.driver, dsn)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if tc.env == "" {
				db.SetMaxOpenConns(1)
			}
			exec := func(q string) {
				t.Helper()
				if _, err := db.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			if cols, err := catalog.TableColumns(t.Context(), db, d, "__gql2sql_config"); err != nil || len(cols) != 0 {
				t.Fatal("requires an empty workspace", err)
			}
			exec("CREATE TABLE __gql2sql_revisions(resource VARCHAR(63) PRIMARY KEY)")
			defer exec("DROP TABLE __gql2sql_revisions")
			exec("CREATE TABLE labels(id INTEGER PRIMARY KEY)")
			defer exec("DROP TABLE labels")
			exec("CREATE TABLE items(id INTEGER PRIMARY KEY,label_id INTEGER,secondary_id INTEGER,FOREIGN KEY(secondary_id) REFERENCES labels(id))")
			defer exec("DROP TABLE items")
			exec("INSERT INTO labels VALUES(5)")
			exec("INSERT INTO items VALUES(1,5,NULL)")
			storage := new(managementCache)
			var versions atomic.Int32
			reg := Registry{Caches: map[string]engine.Cache{"shared": storage}, Revisions: map[string]engine.Revision{
				"db": func(_ context.Context, _ engine.Runner, deps ...engine.Dependency) (string, error) {
					if len(deps) != 2 {
						t.Errorf("unexpected dependencies: %v", deps)
					}
					versions.Add(1)
					return "snapshot", nil
				},
			}}
			w, err := Open(t.Context(), db, d, Options{Enabled: true, Module: "shop", Registry: reg, Base: engine.Config{CacheNamespace: "test", CacheTables: []string{"items"}, Refresh: 20 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}, Identify: func(ctx context.Context) (string, error) {
				if ctx.Value(identity{}) != "A" {
					return "", engine.ErrFieldDenied
				}
				return "editor", nil
			}})
			if err != nil {
				t.Fatal(err)
			}
			defer exec("DROP TABLE __gql2sql_config")
			client.Run(t, http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				tenant := r.Header.Get("X-Tenant")
				if r.URL.Path != "/graphql" || tenant != "A" && tenant != "B" {
					http.NotFound(out, r)
					return
				}
				w.ServeHTTP(out, r.WithContext(context.WithValue(r.Context(), identity{}, tenant)))
			}), "management")
			if ttl := time.Duration(storage.ttl.Load()); ttl < 55*time.Second || ttl > time.Minute || versions.Load() != 2 {
				t.Fatalf("unexpected published cache settings %v, versions %d", ttl, versions.Load())
			}
			var total, matched int
			err = db.QueryRow(`SELECT COUNT(*),COUNT(CASE WHEN actor='editor' AND module='shop' AND (
 (kind='draft' AND revision IN (1,3) AND source_revision IS NULL) OR
 (kind='publish' AND (revision=2 AND source_revision=1 OR revision=4 AND source_revision=3 OR revision=5 AND source_revision=2)))
 THEN 1 END) FROM __gql2sql_config`).Scan(&total, &matched)
			if err != nil || total != 5 || matched != 5 {
				t.Fatal(total, matched, err)
			}
			var label int
			if err = db.QueryRow("SELECT l.id FROM items i JOIN labels l ON l.id=i.label_id WHERE i.id=1 AND i.secondary_id IS NULL").Scan(&label); err != nil || label != 5 {
				t.Fatal(label, err)
			}
		})
	}
}
