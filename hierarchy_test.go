package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/tree"
)

func TestHierarchyMove(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES nodes(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE nodes") })
		exec(t, db, "INSERT INTO nodes VALUES(1,'A',NULL),(2,'A',1),(3,'A',NULL),(4,'B',NULL),(5,'A',1)")
		grant := engine.Grant{Tenant: "A"}
		treeConfig := engine.Tree{Table: "nodes", Key: "id", Parent: "parent_id", Tenant: "tenant_id"}
		e := setup(t, db, d, &engine.Config{
			Policy:  func(context.Context, engine.Access) (engine.Grant, error) { return grant, nil },
			Actions: map[string]engine.Action{"moveNodes": tree.Move(d, "Nodes", treeConfig)},
		})
		tx, err := db.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		// The moving rows need their old values, not the paths being left.
		parents, err := treeConfig.LockAncestors(t.Context(), tx, d, "A", []any{3}, 2, 4, 5)
		if err != nil || len(parents) != 3 || parents["3"] != nil || parents["2"] == nil || *parents["2"] != "1" || parents["5"] == nil || *parents["5"] != "1" {
			t.Fatal(parents, err)
		}
		r := &counting{Runner: tx}
		success(t, e.ExecuteOn(t.Context(), r, "mutation{moveNodes(items:[{id:2,previous:1},{id:5,previous:1}],parent:3)}", "", nil))
		if r.queries.Load() != 1 || r.execs.Load() != 1 {
			t.Fatal(r.queries.Load(), r.execs.Load())
		}
		reject := func(input string) {
			t.Helper()
			if len(e.ExecuteOn(t.Context(), r, "mutation{moveNodes("+input+")}", "", nil).Errors) == 0 {
				t.Fatal(input)
			}
		}
		reject("items:[{id:2,previous:3},{id:5,previous:1}],parent:1")
		reject("items:[{id:2,previous:3},{id:2,previous:3}]")
		reject("items:[{id:3}],parent:2")
		reject("items:[{id:2,previous:3}],parent:4")
		grant.Match = map[string]any{"id": 2}
		reject("items:[{id:2,previous:3}],parent:1")
		var count int
		if err := tx.QueryRow("SELECT count(*) FROM nodes WHERE parent_id=3 AND id IN (2,5)").Scan(&count); err != nil || count != 2 || r.execs.Load() != 1 {
			t.Fatal(count, err)
		}
	})
}

func TestHierarchySelectionRollback(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES nodes(id))")
		defer exec(t, db, "DROP TABLE nodes")
		values := make([]string, 202)
		for i := range values {
			values[i] = fmt.Sprintf("(%d,'A',NULL)", i+1)
		}
		exec(t, db, "INSERT INTO nodes VALUES"+strings.Join(values, ","))
		action := tree.Move(d, "Nodes", engine.Tree{Table: "nodes", Key: "id", Parent: "parent_id", Tenant: "tenant_id"})
		run := action.Run
		var writes int32
		action.Run = func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
			counter := &counting{Runner: r}
			value, err := run(ctx, counter, g, args)
			writes = counter.execs.Load()
			return value, err
		}
		api := setup(t, db, d, &engine.Config{
			Policy:  func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil },
			Actions: map[string]engine.Action{"moveNodes": action},
		})
		// The destination appears only in the last batch. Its rejection must
		// roll back all 200 preceding updates in the engine-owned transaction.
		const doc = `mutation Move($parent:ID!){moveNodes(where:{id:{lte:201}},orderBy:{id:asc},expectedCount:201,parent:$parent)}`
		for _, dest := range []int{201, 202} {
			res := api.Execute(t.Context(), doc, "", map[string]any{"parent": dest})
			var n int
			if err := db.QueryRow("SELECT count(*) FROM nodes WHERE parent_id IS NULL").Scan(&n); err != nil {
				t.Fatal(err)
			}
			if dest == 201 {
				if len(res.Errors) != 1 || res.Errors[0].Message != "operation failed" || res.Data != nil || n != 202 || writes != 1 {
					t.Fatal(res.Errors, res.Data, n, writes)
				}
			} else {
				if success(t, res)["moveNodes"] != true || n != 1 || writes != 2 {
					t.Fatal(res, n, writes)
				}
				if err := db.QueryRow("SELECT count(*) FROM nodes WHERE id<=201 AND parent_id=202").Scan(&n); err != nil || n != 201 {
					t.Fatal(n, err)
				}
			}
		}
	})
}

// Moving a deep leaf to a different root should not fetch its old ancestors.
func BenchmarkMoveAction(b *testing.B) {
	d := sqlite.Dialect{}
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id TEXT NOT NULL,parent_id INTEGER REFERENCES nodes(id))")
	rows := []string{"(1,'A',NULL)", "(2,'A',NULL)"}
	for i := 3; i <= 402; i++ {
		rows = append(rows, fmt.Sprintf("(%d,'A',%d)", i, i-1))
	}
	exec(b, db, "INSERT INTO nodes VALUES"+strings.Join(rows, ","))
	move := tree.Move(d, "Nodes", engine.Tree{Table: "nodes", Key: "id", Tenant: "tenant_id", Parent: "parent_id"})
	ctx := b.Context()
	for _, n := range []int{1, 200} {
		b.Run(strconv.Itoa(n), func(b *testing.B) {
			items := make([]any, n)
			for i := range items {
				items[i] = map[string]any{"id": strconv.Itoa(402 - i), "previous": strconv.Itoa(401 - i)}
			}
			args := map[string]any{"items": items, "parent": "1"}
			grant := engine.Grant{Tenant: "A"}
			b.ReportAllocs()
			for b.Loop() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				_, err = move.Run(ctx, tx, grant, args)
				if rollback := tx.Rollback(); err != nil || rollback != nil {
					b.Fatal(err, rollback)
				}
			}
		})
	}
}
