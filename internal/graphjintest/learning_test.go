package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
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
	compilerDatabases(t, checkedInventory(t), "core/learning_mode_test.go", 2, checkLearning)
}

func checkLearning(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	for _, mode := range []string{"dev", "agentic"} {
		t.Run(mode, func(t *testing.T) {
			cfg := documentConfig(t, db, map[string]int{"records": 1})
			cfg.NumericScalars = false
			cfg.Refresh = 10 * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			api, err := engine.New(ctx, db, d.dialect, cfg)
			if err != nil {
				t.Fatal(err)
			}
			c := candidate{api: api, life: ctx}
			fs := &learnedFiles{FS: up.NewOsFS(t.TempDir())}
			files := documentFiles{fs: fs, namespace: "demo"}
			if mode == "dev" {
				c.record = &files
			}
			expected := func(count int) map[string]any {
				t.Helper()
				rows, err := db.QueryContext(ctx, "SELECT id FROM registered_records ORDER BY id")
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				want := make([]map[string]string, 0, count)
				for rows.Next() {
					var id string
					if err := rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					want = append(want, map[string]string{"id": id})
				}
				if rows.Err() != nil || len(want) != count {
					t.Fatal(rows.Err(), want)
				}
				return map[string]any{"records": want}
			}
			check := func(raw []byte, count int) {
				t.Helper()
				want, _ := json.Marshal(expected(count))
				if v := result(raw, nil, want); v.status != "matched" {
					t.Fatal(v, string(raw), string(want))
				}
			}
			res, err := c.GraphQL(ctx, docs[45], nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			check(res.Data, 1)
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
					if _, err := db.Exec("INSERT INTO registered_records VALUES(2)"); err != nil {
						t.Fatal(err)
					}
				}
				item := <-stream.Result
				if item == nil {
					t.Fatal("missing snapshot", ctx.Err())
				}
				check(item.Data, i+1)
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
			checkOperationResult(t, db, view, "learned query", "", "learned_query", nil, expected(2))
			replay, err := view.Subscribe(ctx, "", "learned_subscription", nil)
			if err != nil {
				t.Fatal(err)
			}
			checkFrame(t, ctx, replay, expected(2))
			stopStream(t, cancel, replay)
		})
	}
}
