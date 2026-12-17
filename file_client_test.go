//go:build graphql_client

package gql2sql_test

import (
	"context"
	"database/sql"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/files"
)

func TestFileClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE reports(id INTEGER PRIMARY KEY,tenant VARCHAR(4),body TEXT,rev VARCHAR(12),kind VARCHAR(30),size INTEGER)")
		defer exec(t, db, "DROP TABLE reports")
		exec(t, db, "INSERT INTO reports VALUES(1,'A','data:text/plain;base64,YWJj','v1','text/plain',3),(2,'B','data:text/plain;base64,eHl6','v2','text/plain',3)")
		var body, rev, kind string
		var size int
		if err := db.QueryRow("SELECT body,rev,kind,size FROM reports WHERE tenant='A' AND id=1").Scan(&body, &rev, &kind, &size); err != nil || size != 3 || kind != "text/plain" || rev != "v1" || body != "data:text/plain;base64,YWJj" {
			t.Fatal(err, body, rev, kind, size)
		}
		cfg := engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "reports", Tenant: "tenant", Fields: []string{"id", "body", "kind", "rev", "size"}}}}
		off := setup(t, db, d, &cfg)
		defer off.Retire()
		store := fstest.MapFS{"A/one": {Data: []byte("abc")}, "A/two": {Data: []byte{255}}, "B/one": {Data: []byte("xyz")}}
		views := map[string]*files.Index{}
		for _, tenant := range []string{"A", "B"} {
			var items []files.Entry
			for key, file := range store {
				if strings.HasPrefix(key, tenant+"/") {
					items = append(items, files.Entry{Key: key, Size: int64(len(file.Data))})
				}
			}
			idx, err := files.NewIndex(tenant, items)
			if err != nil {
				t.Fatal(err)
			}
			views[tenant] = idx
		}
		var opens, denials atomic.Int32
		policies := files.Source{Name: "policies", MaxBytes: 4, MaxLimit: 2, Open: func(ctx context.Context, key string) (fs.File, string, error) {
			if !strings.HasPrefix(key, ctx.Value(identity{}).(string)+"/") {
				denials.Add(1)
				return nil, "", fs.ErrPermission
			}
			opens.Add(1)
			f, err := store.Open(key)
			return f, "/" + key, err
		}}
		cfg.Extensions = []engine.Extension{policies.Register}
		direct := setup(t, db, d, &cfg)
		defer direct.Retire()
		policies.Index = func(ctx context.Context) (*files.Index, error) { return views[ctx.Value(identity{}).(string)], nil }
		chunk := files.Chunks{Table: "reports", Name: "reportPart", Data: "body", Version: "rev", MIME: "kind", Size: "size"}
		cfg.Extensions = []engine.Extension{policies.Register, chunk.Register}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		runClient(t, map[string]*engine.Engine{"/graphql": api, "/direct": direct, "/off": off}, "files", strings.TrimPrefix(body, "data:"+kind+";base64,"), rev, kind)
		if opens.Load() != 5 || denials.Load() != 3 {
			t.Fatal("file opens and denials", opens.Load(), denials.Load())
		}
	})
}
