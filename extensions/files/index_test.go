package files_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/files"
)

func TestFileIndex(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, entries := range [][]files.Entry{{{Key: "."}}, {{Key: "../x"}}, {{Key: "x", Size: -1}}, {{Key: "x"}, {Key: "x"}}} {
		if _, err := files.NewIndex("public", entries); err == nil {
			t.Fatal(entries)
		}
	}
	store := fstest.MapFS{}
	entries := []files.Entry{}
	for _, key := range []string{"a/3", "a/1", "a/4", "a/2", "b/1", "a%"} {
		store[key] = &fstest.MapFile{Data: []byte(key)}
		entries = append(entries, files.Entry{Key: key, Size: int64(len(key))})
	}
	build := func(scope string, items []files.Entry) *files.Index {
		t.Helper()
		index, err := files.NewIndex(scope, items)
		if err != nil {
			t.Fatal(err)
		}
		return index
	}
	index := build("user1", entries)
	if entries[0].Key != "a/3" {
		t.Fatal("mutated caller index")
	}
	opens, lists := 0, 0
	src := files.Source{Name: "docs", MaxBytes: 6, MaxLimit: 3, Index: func(context.Context) (*files.Index, error) { lists++; return index, nil }, Open: func(_ context.Context, k string) (fs.File, string, error) {
		opens++
		f, err := store.Open(k)
		return f, "/" + k, err
	}}
	api, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, fs.ErrPermission }, Extensions: []engine.Extension{src.Register}})
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	query := func(args string, ids ...string) []string {
		t.Helper()
		res := api.Execute(t.Context(), "{docs("+args+"){key cursor}}", "", nil)
		if len(res.Errors) != 0 {
			t.Fatal(args, res.Errors)
		}
		got := res.Data.(row)["docs"].([]any)
		if len(got) != len(ids) {
			t.Fatal(args, got)
		}
		tokens := make([]string, len(ids))
		for i, id := range ids {
			r := got[i].(row)
			token, _ := r["cursor"].(string)
			if r["key"] != id || !strings.HasPrefix(token, "g2.") {
				t.Fatal(args, r)
			}
			tokens[i] = fmt.Sprintf("%q", token)
		}
		return tokens
	}
	const asc = `prefix:"a/",limit:2`
	const desc = asc + ",orderBy:{key:desc}"
	first := query(asc, "a/1", "a/2")
	second := query(asc+",after:"+first[1], "a/3", "a/4")
	query(asc+",before:"+second[1], "a/2", "a/3")
	query(asc + ",after:" + second[1])
	reverse := query(desc, "a/4", "a/3")
	tail := query(desc+",after:"+reverse[1], "a/2", "a/1")
	query(desc+",before:"+tail[1], "a/3", "a/2")
	query(`prefix:"a%"`, "a%")
	query("limit:0")
	if opens != 0 {
		t.Fatal(opens)
	}
	check := func(doc, want string) {
		t.Helper()
		res := api.Execute(t.Context(), doc, "", nil)
		got, err := json.Marshal(res.Data)
		if want == "" {
			if len(res.Errors) != 1 || res.Errors[0].Message != "operation failed" || string(got) != `{"docs":null}` {
				t.Fatal(doc, string(got), res.Errors)
			}
		} else if err != nil || len(res.Errors) != 0 || string(got) != want {
			t.Fatal(doc, string(got), res.Errors)
		}
	}
	n := lists
	check(`{docs(key:"a/1"){key cursor}}`, `{"docs":[{"cursor":null,"key":"a/1"}]}`)
	check(`{docs(key:"unknown"){key}}`, `{"docs":[]}`)
	check(`query($k:String){docs(key:$k){key}}`, "")
	check(`{docs(key:null){key}}`, "")
	check(`{docs(prefix:null){key}}`, "")
	if lists != n || opens != 2 {
		t.Fatal(lists, opens)
	}
	for _, args := range []string{"limit:4", "limit:-1", `key:"a/2",limit:1`, `after:"bad"`, asc + ",before:" + first[0] + ",after:" + first[1], desc + ",after:" + first[0], "after:" + first[0]} {
		check("{docs("+args+"){text}}", "")
	}
	index = build("user2", entries)
	check("{docs("+asc+",after:"+first[1]+"){text}}", "")
	if opens != 2 {
		t.Fatal(opens)
	}
	index = build("user1", append(entries[:3:3], entries[4:]...))
	query(asc+",after:"+first[1], "a/3", "a/4")
	check(`{docs(prefix:"a/",limit:2){key text data}}`, `{"docs":[{"data":"YS8x","key":"a/1","text":"a/1"},{"data":"YS8z","key":"a/3","text":"a/3"}]}`)
	if opens != 4 {
		t.Fatal(opens)
	}
	check(`{docs(prefix:"a/",limit:3){data}}`, "")
	delete(store, "a/1")
	check(`{docs(prefix:"a/",limit:1){data}}`, "")
}

func BenchmarkFilePage(b *testing.B) {
	for _, n := range []int{1000, 100000} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			entries := make([]files.Entry, n)
			for i := range entries {
				entries[i] = files.Entry{Key: fmt.Sprintf("%05d/%03d", i/100, i%100), Size: 100}
			}
			index, err := files.NewIndex("public", entries)
			if err != nil {
				b.Fatal(err)
			}
			db, err := sql.Open("sqlite3", ":memory:")
			if err != nil {
				b.Fatal(err)
			}
			defer db.Close()
			src := files.Source{Name: "files", MaxBytes: 100, Index: func(context.Context) (*files.Index, error) { return index, nil }, Open: func(context.Context, string) (fs.File, string, error) { b.Fatal("opened file"); return nil, "", nil }}
			api, err := engine.New(b.Context(), db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, fs.ErrPermission }, Extensions: []engine.Extension{src.Register}})
			if err != nil {
				b.Fatal(err)
			}
			doc := fmt.Sprintf(`{files(prefix:"%05d/",limit:20,orderBy:{key:desc}){key size cursor}}`, n/200)
			b.ReportAllocs()
			for b.Loop() {
				r := api.Execute(b.Context(), doc, "", nil)
				if len(r.Errors) > 0 || len(r.Data.(map[string]any)["files"].([]any)) != 20 {
					b.Fatal(r.Errors)
				}
			}
		})
	}
}
