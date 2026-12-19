package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Replay NanoDB semantics on SQL. Keep the public text identifiers even
// though the SQLite external FTS index needs an integer rowid.
func TestCompilerNano(t *testing.T) {
	cases := checkedInventory(t)
	rules := compilerDocuments(t, cases, "core/nanodb_exec_test.go", 8)
	compilerDatabases(t, cases, "core/nanodb_search_test.go", 9, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		type actor struct {
			owner string
			set   bool
		}
		type actorKey struct{}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(q, err)
			}
		}
		exec("CREATE TABLE nano_docs(id INTEGER PRIMARY KEY,title VARCHAR(30),visibility VARCHAR(20),owner_ref VARCHAR(20))")
		defer db.Exec("DROP TABLE nano_docs")
		exec("INSERT INTO nano_docs VALUES (1,'global','global',''),(2,'mine','user','one'),(3,'theirs','user','two')")
		exec("CREATE TABLE nano_items(seq INTEGER PRIMARY KEY,code VARCHAR(20) NOT NULL UNIQUE,words TEXT NOT NULL)")
		defer db.Exec("DROP TABLE nano_items")
		exec(`INSERT INTO nano_items VALUES (1,'hi','symbols symbols symbols title'),(2,'mid1','symbols one'),(3,'mid2','symbols two'),(4,'mid3','symbols three'),(5,'lo','symbols entry'),(6,'none','billing invoices')`)
		search := engine.Search{Columns: []string{"words"}}
		var ranked string
		switch d.name {
		case "sqlite":
			search.Config = "nano_fts"
			exec("CREATE VIRTUAL TABLE nano_fts USING fts5(words,content='nano_items',content_rowid='seq')")
			defer db.Exec("DROP TABLE nano_fts")
			exec("INSERT INTO nano_fts(nano_fts) VALUES('rebuild')")
			ranked = "SELECT code FROM nano_items JOIN nano_fts ON seq=nano_fts.rowid WHERE nano_fts MATCH 'symbols' ORDER BY bm25(nano_fts),seq"
		case "mysql":
			search.Config = "word_idx"
			exec("CREATE FULLTEXT INDEX word_idx ON nano_items(words)")
			ranked = "SELECT code FROM nano_items WHERE MATCH(words) AGAINST('symbols' IN BOOLEAN MODE) ORDER BY MATCH(words) AGAINST('symbols' IN BOOLEAN MODE) DESC,seq"
		case "postgres":
			search.Config = "simple"
			ranked = "SELECT code FROM nano_items WHERE to_tsvector('simple',words) @@ plainto_tsquery('simple','symbols') ORDER BY ts_rank(to_tsvector('simple',words),plainto_tsquery('simple','symbols')) DESC,seq"
		}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{Resources: []engine.Resource{
			{Table: "nano_docs", PublicName: "docs", Fields: []string{"id", "title", "visibility", "owner_ref"}},
			{Table: "nano_items", PublicName: "gjCatalog", Fields: []string{"seq", "code", "words"}, Search: search},
		}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName != "docs" {
				return engine.Grant{}, nil
			}
			user, _ := ctx.Value(actorKey{}).(actor)
			scope := []row{{"visibility": "global"}}
			if user.owner != "" {
				var ref any = user.owner
				if user.set {
					ref = engine.OneOf{user.owner}
				}
				scope = append(scope, row{"owner_ref": ref})
			}
			return engine.Grant{MatchAny: scope}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		oracle := func(q, field string, n int) []row {
			t.Helper()
			rows, err := db.Query(q)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			items := []row{}
			for rows.Next() {
				var v string
				if err := rows.Scan(&v); err != nil {
					t.Fatal(err)
				}
				items = append(items, row{field: v})
			}
			if rows.Err() != nil || len(items) != n {
				t.Fatal(q, rows.Err(), items)
			}
			return items
		}
		for _, tc := range []struct {
			line int
			user actor
			vars row
		}{
			{19, actor{owner: "one"}, nil},
			{31, actor{}, row{"user_ref": "two"}},
			{45, actor{owner: "one"}, row{"user_ref": "two"}},
			{59, actor{"one", true}, row{"user_ref": []string{"two"}}},
		} {
			line, user, vars := tc.line, tc.user, tc.vars
			filter, n := "visibility='global'", 1
			if user.owner != "" {
				filter += " OR owner_ref='one'"
				n++
			}
			ctx := context.WithValue(t.Context(), actorKey{}, user)
			q := strings.Replace(rules[line], "order_by", "orderBy", 1)
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, counter, q, "", vars)
			got, err := json.Marshal(r.Data)
			want, _ := json.Marshal(row{"docs": oracle("SELECT title FROM nano_docs WHERE "+filter+" ORDER BY title", "title", n)})
			if err != nil || len(r.Errors) != 0 || string(got) != string(want) || counter.statements != 1 {
				t.Fatal(line, q, string(got), string(want), r.Errors, counter.statements)
			}
		}
		plain := oracle("SELECT code FROM nano_items WHERE words LIKE '%symbols%' ORDER BY seq", "id", 5)
		ordered := oracle(ranked, "id", 5)
		if ordered[0]["id"] != "hi" {
			t.Fatal(ordered)
		}
		for line, rows := range map[int][]row{74: plain, 79: ordered, 151: oracle("SELECT code FROM nano_items ORDER BY code LIMIT 2 OFFSET 1", "id", 2)} {
			q := strings.Join(strings.Fields(docs[line]), " ")
			q = strings.NewReplacer("gj_catalog", "gjCatalog", "order_by", "orderBy", "search_rank", "searchRank", "{ id }", "{ id:code }", "{ id: asc }", "{ code: asc }").Replace(q)
			checkListResult(t, db, api, docs[line], q, row{"limit": 2, "offset": 1}, row{"gjCatalog": rows})
		}
		sequence := oracle("SELECT code FROM nano_items ORDER BY code", "id", 6)
		pageAt := func(start int, direction string, pos any) {
			t.Helper()
			q := "query page($n:Int!,$pos:ID){gjCatalog(limit:$n," + direction + ":$pos,orderBy:{code:asc}){id:code cursor}}"
			counter := &queryCounter{Runner: db}
			res := api.ExecuteOn(t.Context(), counter, q, "", row{"n": 2, "pos": pos})
			if len(res.Errors) > 0 || counter.statements != 1 {
				t.Fatal(docs[98], res.Errors, counter.statements)
			}
			page := res.Data.(row)["gjCatalog"].([]any)
			if len(page) != min(2, len(sequence)-start) {
				t.Fatal(page, start)
			}
			for i, item := range page {
				r := item.(row)
				token, _ := r["cursor"].(string)
				if len(r) != 2 || r["id"] != sequence[start+i]["id"] || token == "" {
					t.Fatal(item, start, i)
				}
				sequence[start+i]["cursor"] = token
			}
		}
		pageAt(0, "after", nil)
		for _, start := range []int{2, 4, 6} {
			pageAt(start, "after", sequence[start-1]["cursor"])
		}
		pageAt(2, "before", sequence[4]["cursor"])
		for _, line := range []int{177, 178} {
			q := strings.NewReplacer("gj_catalog_cursor", "pos", "gj_catalog", "gjCatalog", "order_by", "orderBy", "Cursor", "ID").Replace(docs[line])
			if msg := rejectDocument(t, db, api, q); !strings.Contains(msg, "last") {
				t.Fatal(q, msg)
			}
		}
	})
}
