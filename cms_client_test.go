//go:build graphql_client

package gql2sql_test

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
)

func TestCMSClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE app_posts(id INTEGER PRIMARY KEY,tenant VARCHAR(4) NOT NULL,post_title VARCHAR(32) NOT NULL,workflow_state VARCHAR(16) NOT NULL,private_note VARCHAR(32))")
		defer exec(t, db, "DROP TABLE app_posts")
		exec(t, db, "INSERT INTO app_posts VALUES (1,'A','first','draft','note'),(2,'A','second','live',NULL),(3,'B','third','draft','internal'),(4,'A','fourth','draft',NULL)")
		cfg := engine.Config{StripTablePrefixes: []string{"app_"}, Resources: []engine.Resource{{Table: "app_posts", Tenant: "tenant", Fields: []string{"id", "post_title", "workflow_state", "private_note"}, Writable: []string{"post_title"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if g.Tenant == "B" && (a.Action != "list" && a.Action != "get" || slices.Contains(a.Fields(), "private_note")) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			if a.Action == "update" || a.Action == "delete" {
				g.Match = map[string]any{"workflow_state": "draft"}
			}
			return g, err
		}}
		off := setup(t, db, d, &cfg)
		defer off.Retire()
		cfg.Extensions = []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{"app_posts": {
			Zh: "文章", En: "Posts", Display: "post_title", StateField: "workflow_state", EditableState: "draft", PublishedValue: "live",
			Fields:      map[string]cmsmeta.Label{"workflow_state": {Options: []string{"draft", "live"}}},
			Transitions: []cmsmeta.Transition{{Name: "publishPost", From: "draft", To: "live", Zh: "发布", En: "Publish"}},
		}}, nil)}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		cfg.ReadOnly = true
		read := setup(t, db, d, &cfg)
		defer read.Retire()
		runClient(t, map[string]*engine.Engine{"/graphql": api, "/read": read, "/off": off}, "metadata")
		var total, matched int
		err := db.QueryRow(`SELECT COUNT(*),COUNT(CASE WHEN
 (id=1 AND tenant='A' AND post_title='edited' AND workflow_state='live' AND private_note='note') OR
 (id=2 AND tenant='A' AND post_title='second' AND workflow_state='live' AND private_note IS NULL) OR
 (id=3 AND tenant='B' AND post_title='third' AND workflow_state='draft' AND private_note='internal')
 THEN 1 END) FROM app_posts`).Scan(&total, &matched)
		if err != nil || total != 3 || matched != 3 {
			t.Fatal(total, matched, err)
		}
	})
}
