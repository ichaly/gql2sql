package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestRelationMatch(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,name VARCHAR(20) NOT NULL)")
		defer exec(t, db, "DROP TABLE folders")
		exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,label VARCHAR(20),folder_id INTEGER,FOREIGN KEY(folder_id) REFERENCES folders(id))")
		defer exec(t, db, "DROP TABLE entries")
		exec(t, db, "INSERT INTO folders VALUES(1,'A','one'),(2,'A','two'),(3,'B','one'),(4,'A','other'),(5,'B','hidden')")
		exec(t, db, "INSERT INTO entries VALUES(30,'B','new',3),(31,'A','new',NULL),(32,'A','new',NULL),(33,'A','old',1),(34,'A','old',2)")
		type deny struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(deny{}) == "tenant" && a.PublicName == "folders" && a.Action == "list" {
				return engine.Grant{Tenant: "B"}, nil
			}
			if k, ok := ctx.Value(deny{}).(string); ok && (slices.Contains(a.Filters, k) || a.PublicName == "entries" && a.Action == k) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		api := restoredEngine(t, db, d, cfg, setup(t, db, d, &cfg))
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const add = `mutation Add($one:FoldersWhere!) {entries(insert:[
  {id:11,label:"a",folder:{where:$one}}
  {id:12,label:"b",folder:{where:{name:{eq:"two"}}}}
  {id:13,label:"c",folder:{where:{and:[{name:{eq:"one"}},{id:{lt:4}}]}}}
  ],returnRows:false){id}}`
		const swap = `mutation Swap { folders(id:1,update:{name:"done"},
   attach:{entries:{where:{label:{eq:"new"}},expectedCount:2}}
   detach:{entries:{where:{label:{eq:"old"}},expectedCount:1}}){
      id entries(orderBy:{id:asc}){id label}
   }}`
		const variables = `{"one":{"name":{"eq":"one"}}}`
		var vars map[string]any
		if err := json.Unmarshal([]byte(variables), &vars); err != nil {
			t.Fatal(err)
		}
		checkSpecClient(t, api, map[string][]string{"add": {"", "", add, variables}, "swap": {"", "", swap, "{}"}}, "add", "swap")
		rejected := func(c context.Context, doc string, vars map[string]any) {
			t.Helper()
			res := api.Execute(c, doc, "", vars)
			if len(res.Errors) == 0 {
				t.Fatal(doc, res.Data)
			}
		}
		rejected(context.WithValue(ctx, deny{}, "name"), add, vars)
		mismatch := context.WithValue(ctx, deny{}, "tenant")
		for _, input := range []string{`where:{name:{eq:"one"}}`, `connect:3`} {
			rejected(mismatch, `mutation{entries(insert:{id:12,label:"mismatch",folder:{`+input+`}}){id}}`, nil)
		}
		for _, selector := range []string{`where:{}`, `where:{name:{eq:"hidden"}}`, `where:{id:{lt:4}}`, `where:{name:{eq:"one"}},connect:1`, `where:{name:{eq:"one"}},expected:{id:{eq:1}}`, `where:null`} {
			rejected(ctx, `mutation{folders(insert:{id:9,name:"transient"}){id} entries(insert:{id:15,label:"bad",folder:{`+selector+`}}){id}}`, nil)
		}
		for _, cond := range []string{
			`attach:{entries:{where:{label:{eq:"new"}},expectedCount:1}}`,
			`attach:{entries:{where:{id:{eq:30}}}}`,
			`detach:{entries:{where:{id:{eq:34}}}}`,
			`attach:{entries:{where:{id:{in:[31,33]}}}} detach:{entries:{ids:[33]}}`,
			`attach:{entries:{where:{},ids:[31]}}`, `attach:{entries:{where:{id:{eq:31}},expectedCount:0}}`,
			`attach:{entries:{where:{id:{eq:31}},expected:{label:{eq:"new"}}}}`,
		} {
			rejected(ctx, `mutation{folders(id:1,update:{name:"bad"},`+cond+`){id}}`, nil)
		}
		for _, key := range []string{"label", "list", "update"} {
			rejected(context.WithValue(ctx, deny{}, key), swap, nil)
		}
		check := func(q string, n int) {
			t.Helper()
			var got int
			if err := db.QueryRow(q).Scan(&got); err != nil || got != n {
				t.Fatal(err, q, got, n)
			}
		}
		check("SELECT count(*) FROM folders WHERE id=9 OR name='bad' OR name='done'", 0)
		check("SELECT count(*) FROM entries WHERE (id IN (31,32) AND folder_id IS NULL) OR (id=33 AND folder_id=1) OR (id=34 AND folder_id=2) OR (id=30 AND folder_id=3)", 5)
		check("SELECT count(*) FROM entries", 5)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		out, _ := json.Marshal(success(t, api.ExecuteOn(ctx, c, add, "", vars)))
		if string(out) != `{"entries":[]}` || c.queries.Load() != 1 || c.execs.Load() != 1 {
			t.Fatal(string(out), c.queries.Load(), c.execs.Load())
		}
		out, _ = json.Marshal(success(t, api.ExecuteOn(ctx, c, swap, "", nil)))
		if string(out) != `{"folders":[{"entries":[{"id":"11","label":"a"},{"id":"13","label":"c"},{"id":"31","label":"new"},{"id":"32","label":"new"}],"id":"1"}]}` || c.queries.Load() != 4 || c.execs.Load() != 4 {
			t.Fatal(string(out), c.queries.Load(), c.execs.Load())
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		check("SELECT count(*) FROM folders WHERE id=1 AND name='done'", 1)
		for id, fk := range map[int]int{11: 1, 12: 2, 13: 1, 30: 3, 31: 1, 32: 1, 33: 0, 34: 2} {
			check(fmt.Sprintf("SELECT COALESCE(folder_id,0) FROM entries WHERE id=%d", id), fk)
		}
		out, _ = json.Marshal(success(t, api.Execute(ctx, `mutation{entries(id:12,update:{folder:{where:{name:{eq:"done"}}}}){id folderId}}`, "", nil)))
		if string(out) != `{"entries":[{"folderId":"1","id":"12"}]}` {
			t.Fatal(string(out))
		}
		check("SELECT folder_id FROM entries WHERE id=12", 1)
	})
}

func BenchmarkRelationMatch(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY,name TEXT NOT NULL UNIQUE)")
	exec(b, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,folder_id INTEGER REFERENCES folders(id))")
	exec(b, db, "WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<10000) INSERT INTO folders SELECT n, 'item-' || n FROM seq")
	e := setup(b, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(b.Context(), identity{}, "A")
	const doc = `mutation Add($rows:[EntriesInsertRow!]!){entries(insert:$rows,returnRows:false){id}}`
	for _, n := range []int{1, 20, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			rows := make([]any, n)
			for i := range rows {
				rows[i] = map[string]any{"id": i + 1, "folder": map[string]any{"where": map[string]any{"name": map[string]any{"eq": fmt.Sprintf("item-%d", 1+i*41)}}}}
			}
			vars := map[string]any{"rows": rows}
			b.ReportAllocs()
			for b.Loop() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				c := &counting{Runner: tx}
				out := e.ExecuteOn(ctx, c, doc, "", vars)
				if err := tx.Rollback(); err != nil || len(out.Errors) != 0 || c.queries.Load() != 1 || c.execs.Load() != 1 {
					b.Fatal(out.Errors, err, c.queries.Load(), c.execs.Load())
				}
			}
		})
	}
}
