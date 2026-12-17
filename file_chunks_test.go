package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/files"
)

func TestFileChunks(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		text := "TEXT"
		if _, ok := d.(mysql.Dialect); ok {
			text = "MEDIUMTEXT"
		}
		exec(t, db, "CREATE TABLE reports (num INTEGER PRIMARY KEY,org VARCHAR(20),owner_id INTEGER,body "+text+",rev VARCHAR(20),kind VARCHAR(30),bytes_total INT)")
		defer exec(t, db, "DROP TABLE reports")
		const block = 768 << 10
		encoded := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", block) + "ok"))
		if _, err := db.ExecContext(ctx, "INSERT INTO reports VALUES(7,'east',23,"+d.Bind(1)+",'v1','text/plain',786434)", "data:text/plain;base64,"+encoded); err != nil {
			t.Fatal(err)
		}
		chunks := files.Chunks{Table: "reports", Name: "reportPart", Data: "body", Version: "rev", MIME: "kind", Size: "bytes_total"}
		tenant, owner, deny := "east", 23, false
		cfg := engine.Config{Resources: []engine.Resource{{Table: "reports", Tenant: "org", Fields: []string{"num", "body", "rev", "kind", "bytes_total"}}}, Extensions: []engine.Extension{chunks.Register}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action != "get" || !slices.Contains(a.Filters, "rev") || deny && slices.Contains(a.Reads, "body") {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: tenant, Match: map[string]any{"owner_id": owner}}, nil
		}}
		e := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		read := func(offset int, ver string) any {
			t.Helper()
			before := counter.queries.Load()
			data := success(t, e.ExecuteOn(ctx, counter, fmt.Sprintf(`{reportPart(id:7,version:%q,offset:%d){data size nextOffset mimeType}}`, ver, offset), "", nil))["reportPart"]
			if counter.queries.Load() != before+1 || counter.execs.Load() != 0 {
				t.Fatal("unexpected range SQL count")
			}
			return data
		}
		first := read(0, "v1").(map[string]any)
		last := read(block, "v1").(map[string]any)
		if first["data"] != encoded[:1<<20] || last["data"] != encoded[1<<20:] || first["nextOffset"] != block || last["nextOffset"] != last["size"] || first["mimeType"] != "text/plain" {
			t.Fatal("range mismatch")
		}
		tenant = "west"
		if read(0, "v1") != nil {
			t.Fatal("cross tenant")
		}
		tenant, owner = "east", 24
		if read(block, "v1") != nil {
			t.Fatal("row restriction ignored")
		}
		owner = 23
		if read(block, "v2") != nil || read(block, "V1") != nil {
			t.Fatal("stale version")
		}
		for _, offset := range []int{-1, 1, block * 2, 0} {
			deny = offset == 0
			before := counter.queries.Load()
			if len(e.ExecuteOn(ctx, counter, fmt.Sprintf(`{reportPart(id:7,version:"v1",offset:%d){data}}`, offset), "", nil).Errors) == 0 {
				t.Fatal("unexpected success", offset)
			}
			if offset < block && counter.queries.Load() != before {
				t.Fatal("invalid or unauthorized range reached database")
			}
		}
		chunks.Data = "org"
		cfg.Extensions = []engine.Extension{chunks.Register}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("hidden column accepted")
		}
	})
}

func TestSQLiteFileEncoding(t *testing.T) {
	for _, encoding := range []string{"UTF-8", "UTF-16le", "UTF-16be"} {
		t.Run(encoding, func(t *testing.T) {
			db := sqliteDB(t)
			exec(t, db, "PRAGMA encoding='"+encoding+"'")
			exec(t, db, "CREATE TABLE files(id INTEGER PRIMARY KEY,body TEXT,kind TEXT,rev TEXT,size INTEGER)")
			exec(t, db, "INSERT INTO files VALUES(1,'data:text/plain;base64,YWJj','text/plain','v',3)")
			var enc string
			if err := db.QueryRow("PRAGMA encoding").Scan(&enc); err != nil || !strings.EqualFold(enc, encoding) {
				t.Fatal(enc, err)
			}
			chunks := files.Chunks{Table: "files", Name: "part", Data: "body", Version: "rev", MIME: "kind", Size: "size"}
			cfg := engine.Config{Resources: []engine.Resource{{Table: "files", Fields: []string{"id", "body", "kind", "rev", "size"}}}, Extensions: []engine.Extension{chunks.Register}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
			api := setup(t, db, sqlite.Dialect{}, &cfg)
			data := success(t, api.Execute(t.Context(), `{part(id:1,version:"v",offset:0){data}}`, "", nil))
			if data["part"].(map[string]any)["data"] != "YWJj" {
				t.Fatal(data)
			}
		})
	}
}
