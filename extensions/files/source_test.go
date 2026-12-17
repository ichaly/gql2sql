package files_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"testing"
	"testing/fstest"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/files"
	_ "github.com/mattn/go-sqlite3"
)

type metadataOnly struct{ fs.File }

func (my metadataOnly) Read([]byte) (int, error) { return 0, fs.ErrPermission }

func TestSource(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE notes(id INTEGER PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	cfg := engine.Config{Resources: []engine.Resource{{Table: "notes", Fields: []string{"id"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	build := func() *engine.Engine {
		t.Helper()
		api, err := engine.New(ctx, db, sqlite.Dialect{}, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	const doc = `query($key:String!, $body:Boolean!){ manuals(key:$key){size ...Body @include(if:$body)} } fragment Body on Manuals {text raw:data url}`
	vars := map[string]any{"key": "meta", "body": false}
	if r := build().Execute(ctx, doc, "", vars); len(r.Errors) == 0 {
		t.Fatal("unregistered source visible")
	}
	store := fstest.MapFS{"meta": {Data: []byte("abc")}, "raw": {Data: []byte{255}}}
	src := files.Source{Name: "manuals", MaxBytes: 3, Open: func(_ context.Context, key string) (fs.File, string, error) {
		f, err := store.Open(key)
		if key == "meta" {
			return metadataOnly{f}, "", err
		}
		return f, "/manuals/" + key, err
	}}
	cfg.Extensions = []engine.Extension{src.Register}
	api := build()
	check := func(want string) {
		t.Helper()
		r := api.Execute(ctx, doc, "", vars)
		got, err := json.Marshal(r.Data)
		if err != nil || len(r.Errors) != 0 || string(got) != want {
			t.Fatal(err, r.Errors, string(got))
		}
	}
	check(`{"manuals":[{"size":3}]}`)
	vars["body"] = true
	if r := api.Execute(ctx, doc, "", vars); len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" {
		t.Fatal(r.Errors)
	}
	vars["key"] = "raw"
	check(`{"manuals":[{"raw":"/w==","size":1,"text":null,"url":"/manuals/raw"}]}`)
}
