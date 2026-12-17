package main

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
)

func TestBookmarkBatch(t *testing.T) {
	db, d := storageDB(t)
	if driver := os.Getenv("CMS_QUOTA_TEST_DRIVER"); driver != "" && driver != "sqlite3" {
		if err := seed(db, driver); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor", tenant: "A", edit: true})
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	counter := &queryCounter{Runner: tx}
	write := func(items []any, remove bool) []string {
		t.Helper()
		counter.writes = 0
		ids, err := writeBookmarks(ctx, counter, d, "A", "articles", items, remove)
		if err != nil || counter.writes != 1 || len(ids) != len(items) {
			t.Fatal(err, counter.writes, len(ids))
		}
		return ids
	}
	items := make([]any, 200)
	for i := range items {
		items[i] = map[string]any{"name": fmt.Sprintf("before-%03d", i), "settings": "{}", "audience": "private"}
	}
	if _, err = writeBookmarks(ctx, counter, d, "A", "articles", append(items, items[0]), false); err == nil || counter.writes != 0 {
		t.Fatal(err, counter.writes)
	}
	ids := write(items, false)
	for i, id := range ids {
		items[i] = map[string]any{"id": id, "revision": 1, "name": fmt.Sprintf("after-%03d", i), "settings": fmt.Sprintf(`{"position":%d}`, i), "audience": "reader"}
	}
	if !slices.Equal(write(items, false), ids) {
		t.Fatal("update order")
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,name,settings,revision FROM app_bookmarks WHERE tenant_id='A' AND collection='articles' AND owner_id='editor' AND audience='reader' ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for i, id := range ids {
		var got, name, settings string
		var rev int
		if !rows.Next() {
			t.Fatal(i, rows.Err())
		}
		if err := rows.Scan(&got, &name, &settings, &rev); err != nil || id != got || rev != 2 || name != fmt.Sprintf("after-%03d", i) || settings != fmt.Sprintf(`{"position":%d}`, i) {
			t.Fatal(err, i, got, name, settings, rev)
		}
		items[i] = map[string]any{"id": id, "revision": rev}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatal("additional row", rows.Err())
	}
	if !slices.Equal(write(items, true), ids) {
		t.Fatal("delete order")
	}
	var count int
	if err := tx.QueryRow("SELECT count(*) FROM app_bookmarks WHERE tenant_id='A' AND collection='articles' AND owner_id='editor' AND audience='reader'").Scan(&count); err != nil || count != 0 {
		t.Fatal(err, count)
	}
}
