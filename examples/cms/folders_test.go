package main

import (
	"context"
	"strconv"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestFolderBatch(t *testing.T) {
	t.Run("crossed_moves", testCrossedMoves)
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	const tenant = "A"
	// Keep test keys away from the host's generated sequence.
	values := []string{"(-1,'A','root',NULL)"}
	for i := 2; i <= 202; i++ {
		id := strconv.Itoa(-i)
		values = append(values, "("+id+",'A','"+id+"',-1)")
	}
	if _, err = tx.Exec("INSERT INTO app_folders(id,tenant_id,name,parent_id) VALUES " + strings.Join(values, ",")); err != nil {
		t.Fatal(err)
	}
	cfg := engine.Config{Actions: map[string]engine.Action{}}
	registerFolders(&cfg, d)
	move := cfg.Actions["moveFolders"].Run
	items := make([]any, 201)
	for i := range items {
		items[i] = map[string]any{"id": strconv.Itoa(-i - 2), "previous": "-1"}
	}
	if res := api.ExecuteOn(ctx, tx, "mutation($items:[ParentChange!]!){moveFolders(items:$items)}", "", map[string]any{"items": items}); len(res.Errors) != 1 || res.Errors[0].Message != "action requires 1 to 200 targets" {
		t.Fatal(res.Errors, res.Data)
	}
	for _, size := range []int{1, 200} {
		if _, err = tx.Exec("SAVEPOINT before_move"); err != nil {
			t.Fatal(err)
		}
		counter := &queryCounter{Runner: tx, match: []string{""}}
		_, err = move(t.Context(), counter, engine.Grant{Tenant: tenant}, map[string]any{"items": items[:size], "parent": "-202"})
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err = tx.QueryRow("SELECT count(*) FROM app_folders WHERE tenant_id='A' AND id<0 AND parent_id=-202").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != size || counter.queries != 1 || counter.writes != 1 {
			t.Fatal(size, n, counter.queries, counter.writes)
		}
		if _, err = tx.Exec("ROLLBACK TO SAVEPOINT before_move"); err != nil {
			t.Fatal(err)
		}
	}
	remove := cfg.Actions["removeFolders"].Run
	for _, item := range items {
		input := item.(map[string]any)
		input["name"] = input["id"]
	}
	if res := api.ExecuteOn(ctx, tx, "mutation($items:[FolderRemovalInput!]!){removeFolders(items:$items)}", "", map[string]any{"items": items}); len(res.Errors) != 1 || res.Errors[0].Message != "action requires 1 to 200 targets" {
		t.Fatal(res.Errors, res.Data)
	}
	root := []any{map[string]any{"id": "-1", "name": "root"}}
	for _, tc := range []struct {
		keys              []any
		recursive         bool
		writes, remaining int
	}{
		{root, false, 3, 201},
		{root, true, 5, 0},
		{items[:200], false, 3, 2},
		{items[:200], true, 2, 2},
		{append(root, items[:199]...), true, 5, 0},
	} {
		if _, err = tx.Exec("SAVEPOINT before_delete"); err != nil {
			t.Fatal(err)
		}
		counter := &queryCounter{Runner: tx, match: []string{""}}
		_, err = remove(t.Context(), counter, engine.Grant{Tenant: tenant}, map[string]any{"items": tc.keys, "recursive": tc.recursive})
		if err != nil {
			t.Fatal(err)
		}
		var n int
		if err = tx.QueryRow("SELECT count(*) FROM app_folders WHERE tenant_id='A' AND id<0").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if counter.queries != 1 || counter.writes != tc.writes || n != tc.remaining {
			t.Fatal(len(tc.keys), tc.recursive, counter.queries, counter.writes, n)
		}
		if _, err = tx.Exec("ROLLBACK TO SAVEPOINT before_delete"); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		args             string
		remaining, roots int
	}{
		{"moveFolders(where:{id:{lt:-1}},expectedCount:201,parent:null)", 202, 202},
		{"removeFolders(where:{id:{lt:0}},expectedCount:202,recursive:true,orderBy:{id:desc})", 0, 0},
		{"removeFolders(where:{id:{gt:-202,lt:0}},expectedCount:201)", 1, 1},
	} {
		if _, err := tx.Exec("SAVEPOINT before_query"); err != nil {
			t.Fatal(err)
		}
		res := api.ExecuteOn(ctx, tx, "mutation{"+tc.args+"}", "", nil)
		if len(res.Errors) != 0 {
			t.Fatal(tc.args, res.Errors)
		}
		var n, roots int
		if err := tx.QueryRow("SELECT count(*),count(*)-count(parent_id) FROM app_folders WHERE id<0 AND tenant_id='A'").Scan(&n, &roots); err != nil || n != tc.remaining || roots != tc.roots {
			t.Fatal(tc.args, n, roots, err)
		}
		if _, err := tx.Exec("ROLLBACK TO SAVEPOINT before_query"); err != nil {
			t.Fatal(err)
		}
	}

}

// Two clients attempt to make each other's destination a child. Each also
// moves an independent sibling, so a partial update is observable.
func testCrossedMoves(t *testing.T) {
	db, d := storageDB(t)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "publisher"})
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO app_folders(id,tenant_id,name) VALUES(-301,'A','A'),(-302,'A','B'),(-303,'A','C'),(-304,'A','D')"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		for _, q := range []string{
			"DELETE FROM app_folders WHERE id BETWEEN -304 AND -301 AND parent_id IS NOT NULL",
			"DELETE FROM app_folders WHERE id BETWEEN -304 AND -301",
			"DELETE FROM app_events WHERE collection='folders' AND item_id BETWEEN -304 AND -301",
		} {
			if _, err := db.Exec(q); err != nil {
				t.Error(err)
			}
		}
	}()
	start := make(chan struct{})
	result := make(chan bool, 2)
	for _, args := range []string{"items:[{id:-301},{id:-303}],parent:-302", "items:[{id:-302},{id:-304}],parent:-301"} {
		go func() {
			<-start
			result <- len(api.Execute(ctx, "mutation{moveFolders("+args+")}", "", nil).Errors) == 0
		}()
	}
	close(start)
	if a, b := <-result, <-result; a == b {
		t.Fatal("expected exactly one commit", a, b)
	}
	var moved, valid, destinations int
	if err := db.QueryRow(`SELECT count(*),count(distinct parent_id),sum(CASE WHEN (id IN (-301,-303) AND parent_id=-302)
 OR (id IN (-302,-304) AND parent_id=-301) THEN 1 ELSE 0 END)
 FROM app_folders WHERE id BETWEEN -304 AND -301 AND parent_id IS NOT NULL`).Scan(&moved, &destinations, &valid); err != nil || moved != 2 || destinations != 1 || valid != 2 {
		t.Fatal(moved, destinations, valid, err)
	}
}
