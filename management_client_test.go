//go:build graphql_client

package gql2sql_test

import (
	"context"
	"database/sql"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/admin"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestManagementClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		if cols, err := d.Columns(t.Context(), db, "__gql2sql_config"); err != nil || len(cols) != 0 {
			t.Fatal("requires an empty workspace", err)
		}
		exec(t, db, "CREATE TABLE labels(id INTEGER PRIMARY KEY)")
		defer exec(t, db, "DROP TABLE labels")
		exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY,label_id INTEGER,secondary_id INTEGER,FOREIGN KEY(secondary_id) REFERENCES labels(id))")
		defer exec(t, db, "DROP TABLE items")
		exec(t, db, "INSERT INTO labels VALUES(5)")
		exec(t, db, "INSERT INTO items VALUES(1,5,NULL)")
		w, err := admin.OpenWorkspace(t.Context(), db, d, admin.Options{Module: "shop", Base: engine.Config{Refresh: 20 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}, Identify: func(ctx context.Context) (string, error) {
			if ctx.Value(identity{}) != "A" {
				return "", engine.ErrFieldDenied
			}
			return "editor", nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		defer exec(t, db, "DROP TABLE __gql2sql_config")
		runClient(t, map[string]*admin.Workspace{"/graphql": w}, "management")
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
