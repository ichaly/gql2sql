package graphjintest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"mime"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/files"
)

func checkFileRoots(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	root := t.TempDir()
	dir, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	const sla = "support/sla-policy.md"
	const legal = "legal/refunds.md"
	const urgent = "Urgent tickets: resolve within 4 hours.\n"
	const full = urgent + "High tickets: resolve within 24 hours.\n"
	const refund = "Refunds allowed within 30 days.\n"
	put := func(t *testing.T, key, body string) fs.FileInfo {
		t.Helper()
		file := filepath.Join(root, key)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(file)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	put(t, legal, refund)
	var opens atomic.Int32
	source := files.Source{Name: "policies", MaxBytes: int32(len(full)), Open: func(ctx context.Context, key string) (fs.File, string, error) {
		opens.Add(1)
		if key == "private.md" {
			return nil, "", fs.ErrPermission
		}
		f, err := dir.Open(key)
		return f, "", err
	}}
	entries := []files.Entry{}
	for key, body := range map[string]string{"a/1.txt": "one", "a/2.txt": "two", "a/3.txt": "three", "b/1.txt": "nope"} {
		info := put(t, key, body)
		entries = append(entries, files.Entry{Key: key, Size: info.Size(), ModifiedAt: info.ModTime()})
	}
	index, err := files.NewIndex("public-avatars", entries)
	if err != nil {
		t.Fatal(err)
	}
	avatars := source
	avatars.Name, avatars.MaxLimit = "avatars", 2
	avatars.Index = func(context.Context) (*files.Index, error) { return index, nil }
	cfg := engine.Config{
		NumericScalars: true,
		Policy:         func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
		Resources:      []engine.Resource{{Table: "users", Fields: []string{"id", "email"}, Groups: []string{"id", "email"}}},
		Extensions:     []engine.Extension{source.Register, avatars.Register},
	}
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("indexed", func(t *testing.T) { checkFilePages(t, db, api, schema, cases, &opens) })
	type row = map[string]any
	check := func(t *testing.T, q string, want []row) {
		t.Helper()
		r := api.Execute(ctx, q, "", nil)
		got, err := json.Marshal(r.Data)
		expected, _ := json.Marshal(row{"policies": want})
		if len(r.Errors) > 0 || result(got, err, expected).status != "matched" {
			t.Fatal(q, r.Errors, string(got), string(expected))
		}
	}
	kind := mime.TypeByExtension(".md")
	if kind == "" {
		kind = "application/octet-stream"
	}
	count := 0
	for _, s := range cases.samples {
		if !strings.HasSuffix(s.path, "fstable_toplevel_test.go") {
			continue
		}
		count++
		t.Run(s.function, func(t *testing.T) {
			if strings.Contains(s.query, "severity") {
				before := opens.Load()
				r := api.Execute(ctx, s.query, "", nil)
				msg := fmt.Sprint(r.Errors)
				if opens.Load() != before || r.Data != nil || !strings.Contains(msg, "severity") || !strings.Contains(strings.ToLower(msg), "policies") || strings.Contains(s.query, "{ id ") && !strings.Contains(msg, "id") {
					t.Fatal(msg, r.Data)
				}
				return
			}
			doc, err := schema.translate(s.query, s.vars, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			switch s.function {
			case "TestMixedRootDBPlusFilesystemContent":
				put(t, sla, full)
				var id, n int
				var email string
				if err := db.QueryRowContext(ctx, "SELECT id,email,count(id) FROM users WHERE id=1 GROUP BY id,email").Scan(&id, &email, &n); err != nil || id != 1 || n != 1 {
					t.Fatal(err, id, n)
				}
				checkListResult(t, db, api, s.location(), doc, nil, row{"users": []row{{"id": id, "email": email, "count_id": n}}, "policies": []row{{"key": sla, "text": full, "content_type": kind, "data": base64.StdEncoding.EncodeToString([]byte(full))}}})
			case "TestFilesystemTableFieldAliases":
				check(t, doc, []row{{"key": legal, "name": legal, "kind": kind, "body": refund}})
			case "TestFilesystemUnknownColumnErrors":
				info := put(t, sla, urgent)
				check(t, doc, []row{{"key": sla, "text": urgent, "content_type": kind, "size": len(urgent), "url": nil, "modified_at": info.ModTime().UTC().Format(time.RFC3339Nano), "etag": fmt.Sprintf("%x", sha256.Sum256([]byte(urgent)))}})
			default:
				t.Fatal(s.function)
			}
		})
	}
	if count != 5 {
		t.Fatal(count)
	}
	t.Run("bridge_text", func(t *testing.T) {
		const text = "a/policy.md"
		const binary = "a/blob.bin"
		put(t, text, strings.TrimSpace(urgent))
		put(t, binary, string([]byte{0xff, 0xfe, 0, 0x91}))
		docs := compilerDocuments(t, cases, "core/fstable_bridge_test.go", 7)
		for _, line := range []int{600, 616, 631} {
			key := text
			if line == 631 {
				key = binary
			}
			raw, err := os.ReadFile(filepath.Join(root, key))
			if err != nil {
				t.Fatal(err)
			}
			item := row{"key": key, "text": nil}
			if key == text {
				item["text"] = string(raw)
			}
			if line != 600 {
				item["data"] = base64.StdEncoding.EncodeToString(raw)
			}
			// File resources publish only an exact key argument. Preserve
			// the upstream selection and reject accidental filter aliases.
			before := opens.Load()
			if msg := rejectDocument(t, db, api, docs[line]); !strings.Contains(msg, "where") {
				t.Fatal(msg)
			}
			doc := strings.Replace(docs[line], fmt.Sprintf(`where: { key: { eq: %q } }`, key), fmt.Sprintf("key: %q", key), 1)
			check(t, doc, []row{item})
			if opens.Load() != before+1 {
				t.Fatal(doc, "expected one file open")
			}
		}
	})
	check(t, `{policies(key:"missing.md"){key}}`, []row{})
	put(t, "support/long.md", full+"x")
	for _, key := range []string{"private.md", "support/long.md", "../other.md", "support"} {
		r := api.Execute(ctx, fmt.Sprintf(`{policies(key:%q){text}}`, key), "", nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" {
			t.Fatal(key, r.Errors)
		}
	}
}

// Keep exact-key and indexed sources in the same schema. The reference
// table is read only by the test, never by the file resolver.
func checkFilePages(t *testing.T, db *sql.DB, api *engine.Engine, schema clientSchema, cases inventory, opens *atomic.Int32) {
	docs := compilerDocuments(t, cases, "core/fstable_bridge_test.go", 7)
	for _, name := range []string{"policies", "avatars"} {
		field, ok := findField(schema["Query"].Fields, name)
		if !ok {
			t.Fatal(name)
		}
		_, cursor := findField(schema[field.Type.base()].Fields, "cursor")
		if cursor != (name == "avatars") {
			t.Fatal(name, cursor)
		}
		for _, arg := range []string{"key", "limit", "prefix", "orderBy", "before", "after"} {
			a, ok := findField(field.Args, arg)
			if ok != (name == "avatars" || arg == "key") || arg == "key" && (a.Type.Kind == "NON_NULL") != (name == "policies") {
				t.Fatal(name, arg, a)
			}
		}
	}
	if _, err := db.Exec("CREATE TABLE gj_file_entries(filename VARCHAR(64) PRIMARY KEY,bytes_count INTEGER NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE gj_file_entries")
	if _, err := db.Exec("INSERT INTO gj_file_entries VALUES ('a/1.txt',3),('a/2.txt',3),('a/3.txt',5),('b/1.txt',4)"); err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	run := func(line int, q string, vars row) []any {
		t.Helper()
		counter := &queryCounter{Runner: db}
		res := api.ExecuteOn(t.Context(), counter, q, "", vars)
		if len(res.Errors) != 0 || counter.statements != 0 {
			t.Fatal(docs[line], res.Errors, counter.statements)
		}
		return res.Data.(row)["avatars"].([]any)
	}
	start := opens.Load()
	for _, line := range []int{294, 316, 338, 363} {
		if msg := rejectDocument(t, db, api, docs[line]); msg == "" {
			t.Fatal(line)
		}
	}
	var pos any
	for _, tc := range []struct {
		line, count int
		doc, sql    string
	}{
		{294, 2, `query Avatars($prefix:String!,$limit:Int!){avatars(prefix:$prefix,orderBy:{key:desc},limit:$limit){key size}}`, "WHERE filename LIKE 'a/%' ORDER BY filename DESC LIMIT 2"},
		{338, 2, `query AvatarsPage1{avatars(limit:2,orderBy:{key:asc}){key cursor}}`, "ORDER BY filename LIMIT 2"},
		{363, 1, `query AvatarsPage2($cursor:String!){avatars(limit:1,after:$cursor,orderBy:{key:asc}){key cursor}}`, "ORDER BY filename LIMIT 1 OFFSET 2"},
	} {
		got := run(tc.line, tc.doc, row{"prefix": "a/", "limit": 2, "cursor": pos})
		if len(got) != tc.count {
			t.Fatal(tc.line, got)
		}
		oracle, err := db.Query("SELECT filename,bytes_count FROM gj_file_entries " + tc.sql)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range got {
			item := v.(row)
			var name string
			var size int
			if !oracle.Next() || oracle.Scan(&name, &size) != nil || item["key"] != name || len(item) != 2 {
				t.Fatal(item, name, oracle.Err())
			}
			if tc.line == 294 {
				if item["size"] != size {
					t.Fatal(item, size)
				}
			} else {
				token, ok := item["cursor"].(string)
				if !ok || !strings.HasPrefix(token, "g2.") || token == pos {
					t.Fatal(item)
				}
				pos = token
			}
		}
		if oracle.Next() || oracle.Err() != nil {
			t.Fatal("unexpected oracle tail", oracle.Err())
		}
		oracle.Close()
	}
	if opens.Load() != start {
		t.Fatal("metadata opened file")
	}
	single := run(316, `query Avatar($key:String!){avatars(key:$key){key data}}`, row{"key": "a/1.txt"})
	got, err := json.Marshal(single)
	if err != nil || string(got) != `[{"data":"b25l","key":"a/1.txt"}]` || opens.Load() != start+1 {
		t.Fatal(string(got), err, opens.Load()-start)
	}
}

func TestCompilerFileCatalog(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/catalog/build_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := documentConfig(t, db, map[string]int{"users": 9})
		const key = "guide.txt"
		stamp := time.Date(2026, 12, 17, 1, 0, 0, 0, time.UTC)
		store := fstest.MapFS{key: {Data: []byte("abc"), ModTime: stamp}}
		index, err := files.NewIndex("public", []files.Entry{{Key: key, Size: 3, ModifiedAt: stamp}})
		if err != nil {
			t.Fatal(err)
		}
		var opens atomic.Int32
		source := files.Source{Name: "slaPolicies", MaxBytes: 3, Open: func(_ context.Context, key string) (fs.File, string, error) {
			opens.Add(1)
			f, err := store.Open(key)
			return f, "", err
		}}
		direct := source
		direct.Name = "direct"
		source.Index = func(context.Context) (*files.Index, error) { return index, nil }
		cfg.Extensions = []engine.Extension{source.Register, direct.Register}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		type row = map[string]any
		fields := api.Execute(t.Context(), `{__type(name:"Query"){fields{name description}}}`, "", nil)
		if len(fields.Errors) != 0 {
			t.Fatal(fields.Errors)
		}
		desc := map[string]string{}
		for _, field := range fields.Data.(row)["__type"].(row)["fields"].([]any) {
			f := field.(row)
			if text, ok := f["description"].(string); ok {
				desc[f["name"].(string)] = text
			}
		}
		names := strings.NewReplacer("sla_policies", "slaPolicies", "content_type", "contentType", "modified_at", "modifiedAt", `key: "<key>", inline_data: true`, `key: $key`)
		list := names.Replace(docs[982])
		one := "query($key: String!) " + names.Replace(docs[983])
		if !strings.HasSuffix(desc[source.Name], "`"+list+"`\n\n`"+one+"`") || strings.Contains(desc[direct.Name], "prefix:") || !strings.HasSuffix(desc[direct.Name], "`"+strings.Replace(one, source.Name, direct.Name, 1)+"`") {
			t.Fatal(desc[source.Name], desc[direct.Name])
		}
		check := func(doc string, vars row, want []row, reads int32) {
			t.Helper()
			c := &queryCounter{Runner: db}
			res := api.ExecuteOn(t.Context(), c, doc, "", vars)
			got, err := json.Marshal(res.Data)
			expected, _ := json.Marshal(row{source.Name: want})
			if len(res.Errors) != 0 || result(got, err, expected).status != "matched" || c.statements != 0 || opens.Load() != reads {
				t.Fatal(doc, string(got), res.Errors, c.statements, opens.Load())
			}
		}
		check(list, nil, []row{{"key": key, "size": 3, "contentType": "text/plain; charset=utf-8", "modifiedAt": "2026-12-17T01:00:00Z"}}, 0)
		check(one, row{"key": key}, []row{{"key": key, "contentType": "text/plain; charset=utf-8", "text": "abc", "data": "YWJj"}}, 1)
		check(one, row{"key": "missing.txt"}, []row{}, 2)
	})
}
