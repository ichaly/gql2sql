package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	up "github.com/dosco/graphjin/core/v3"
)

type learnedFiles struct {
	up.FS
	saved []string
}

func (my *learnedFiles) Put(path string, data []byte) error {
	my.saved = append(my.saved, string(data))
	return my.FS.Put(path, data)
}

// Learning is an explicit host choice. A subscription is saved only after
// its first successful snapshot, regardless of how often it refreshes.
func TestCompilerLearning(t *testing.T) {
	docs := compilerDocuments(t, checkedInventory(t), "core/learning_mode_test.go", 2)
	for _, mode := range []string{"dev", "agentic"} {
		t.Run(mode, func(t *testing.T) {
			db, err := sql.Open("sqlite3", ":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			db.SetMaxOpenConns(1)
			if _, err := db.Exec("CREATE TABLE records(id INTEGER PRIMARY KEY);INSERT INTO records VALUES(1)"); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			api, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{Refresh: 10 * time.Millisecond, Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
			if err != nil {
				t.Fatal(err)
			}
			c := candidate{api: api, life: ctx}
			fs := &learnedFiles{FS: up.NewOsFS(t.TempDir())}
			files := documentFiles{fs: fs, namespace: "demo"}
			if mode == "dev" {
				c.record = &files
			}
			check := func(raw []byte) {
				t.Helper()
				var expected string
				if err := db.QueryRow("SELECT json_group_array(json_object('id',CAST(id AS TEXT))) FROM (SELECT id FROM records ORDER BY id)").Scan(&expected); err != nil {
					t.Fatal(err)
				}
				got, err := json.Marshal(json.RawMessage(raw))
				if err != nil || string(got) != `{"records":`+expected+"}" {
					t.Fatal(string(got), expected, err)
				}
			}
			res, err := c.GraphQL(ctx, docs[45], nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			check(res.Data)
			if _, err := c.GraphQL(ctx, `query Invalid {records{missing}}`, nil, nil); err == nil {
				t.Fatal("invalid selection")
			}
			if bad, err := c.Subscribe(ctx, `subscription Invalid {records{missing}}`, nil, nil); err == nil {
				bad.Unsubscribe()
				t.Fatal("invalid subscription")
			}
			stream, err := c.Subscribe(ctx, docs[49], nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer stream.Unsubscribe()
			for i := range 2 {
				if i == 1 {
					if _, err := db.Exec("INSERT INTO records VALUES(2)"); err != nil {
						t.Fatal(err)
					}
				}
				item := <-stream.Result
				if item == nil {
					t.Fatal("missing snapshot", ctx.Err())
				}
				check(item.Data)
			}
			stream.Unsubscribe()
			for range stream.Result {
			}
			if mode == "agentic" {
				if len(fs.saved) != 0 {
					t.Fatal(fs.saved)
				}
				return
			}
			if !reflect.DeepEqual(fs.saved, []string{docs[45], docs[49]}) {
				t.Fatal(fs.saved)
			}
			views, err := files.load(api)
			if err != nil {
				t.Fatal(err)
			}
			view := views["demo"]
			result := view.Execute(ctx, "", "learned_query", nil)
			if len(result.Errors) != 0 {
				t.Fatal(result.Errors)
			}
			raw, err := json.Marshal(result.Data)
			if err != nil {
				t.Fatal(err)
			}
			check(raw)
			replay, err := view.Subscribe(ctx, "", "learned_subscription", nil)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := <-replay
			if snapshot == nil || len(snapshot.Errors) != 0 {
				t.Fatal(snapshot)
			}
			raw, err = json.Marshal(snapshot.Data)
			if err != nil {
				t.Fatal(err)
			}
			check(raw)
		})
	}
}
