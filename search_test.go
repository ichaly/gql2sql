package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestMultiColumnSearch(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		cfg := configured()
		cfg.Refresh = 20 * time.Millisecond
		r := &cfg.Resources[0]
		r.Fields = append(r.Fields, "description")
		r.Conditional = []string{"name"}
		r.Search.Columns = []string{"name", "description"}
		exec(t, db, `CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text,description text)`)
		defer exec(t, db, "DROP TABLE products")
		exec(t, db, `INSERT INTO products VALUES (1,'A','green','tea'),(2,'A','tea tea black green',NULL),(3,'B','green tea',NULL),(4,'A','green','coffee'),(5,'A','green tea','tea'),(6,'A','black','green tea')`)
		var oracle string
		want := 4
		switch d.(type) {
		case postgres.Dialect:
			r.Search.Config = "simple"
			oracle = `SELECT id,ts_rank(to_tsvector('simple',coalesce(name,'')||' '||coalesce(description,'')),plainto_tsquery('simple','green tea')) score FROM products WHERE tenant='A' AND id IN (1,2,5,6) ORDER BY score DESC,id`
		case sqlite.Dialect:
			var fts bool
			if err := db.QueryRow("SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&fts); err != nil {
				t.Fatal(err)
			}
			if !fts {
				t.Skip("requires -tags sqlite_fts5")
			}
			r.Search.Config = "products_fts"
			exec(t, db, `CREATE VIRTUAL TABLE products_fts USING fts5(name,description,content='products',content_rowid='id');
 INSERT INTO products_fts(products_fts) VALUES('rebuild');
 CREATE TRIGGER sync AFTER UPDATE ON products BEGIN
 INSERT INTO products_fts(products_fts,rowid,name,description) VALUES('delete',old.id,old.name,old.description);
 INSERT INTO products_fts(rowid,name,description) VALUES(new.id,new.name,new.description); END`)
			oracle = `SELECT p.id,-bm25(products_fts) score FROM products_fts JOIN products p ON p.id=products_fts.rowid WHERE products_fts MATCH 'green AND tea' AND tenant='A' ORDER BY score DESC,p.id`
		case mysql.Dialect:
			want = 2
			r.Search.Config = "words"
			exec(t, db, "CREATE FULLTEXT INDEX words ON products(name,description)")
			oracle = `SELECT id,MATCH(name,description) AGAINST('"green tea"' IN BOOLEAN MODE) score FROM products WHERE tenant='A' AND id IN(5,6) ORDER BY score DESC,id`
		}
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		type deny struct{}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if name, ok := ctx.Value(deny{}).(string); ok && slices.Contains(a.Reads, name) && slices.Contains(a.Filters, name) {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return policy(ctx, a)
		}
		var selected []any
		cfg.Actions = map[string]engine.Action{"archive": {Resource: "Product", ByQuery: true, Type: gql.NewNonNull(gql.Boolean), Args: gql.FieldConfigArgument{"ids": {Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(gql.ID)))}}, Run: func(_ context.Context, _ engine.Runner, _ engine.Grant, args map[string]any) (any, error) {
			selected = args["ids"].([]any)
			return true, nil
		}}}
		api := setup(t, db, d, cfg)
		r.Search.Columns[1] = "name"
		if _, err := engine.New(ctx, db, d, *cfg); err == nil {
			t.Fatal("duplicate search column")
		}
		r.Search.Columns = []string{"name", "tenant"}
		if _, err := engine.New(ctx, db, d, *cfg); err == nil {
			t.Fatal("unexposed source")
		}
		if _, ok := d.(postgres.Dialect); !ok {
			r.Search.Columns = []string{"name"}
			if _, err := engine.New(ctx, db, d, *cfg); err == nil {
				t.Fatal("unverified FTS columns")
			}
		}
		counter := &counting{Runner: db}
		trace := &recordQuery{Runner: counter}
		const doc = `query($q:String!,$after:ID){products(search:$q,orderBy:{searchRank:desc},limit:1,after:$after){id searchRank cursor}}`
		vars := map[string]any{"q": "green tea"}
		for _, name := range []string{"name", "description"} {
			for _, q := range []string{doc, `{products(search:"tea"){id}}`} {
				if len(api.ExecuteOn(context.WithValue(ctx, deny{}, name), trace, q, "", vars).Errors) == 0 || counter.queries.Load() != 0 {
					t.Fatal(name, q)
				}
			}
		}
		type hit struct {
			id    string
			score float64
		}
		rows, err := db.Query(oracle)
		if err != nil {
			t.Fatal(err)
		}
		var hits []hit
		var rankedRows []string
		for rows.Next() {
			var h hit
			if err := rows.Scan(&h.id, &h.score); err != nil {
				t.Fatal(err)
			}
			hits = append(hits, h)
			rankedRows = append(rankedRows, h.id, strconv.FormatFloat(h.score, 'g', -1, 64))
		}
		rows.Close()
		if rows.Err() != nil || len(hits) != want {
			t.Fatal(rows.Err(), hits)
		}
		checkOperationGuide(t, api, "search", rankedRows...)
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		actions := &counting{Runner: tx}
		const ranked = `mutation{archive(search:"green tea",orderBy:{searchRank:desc},limit:1,offset:1,expectedCount:1)}`
		for _, doc := range []string{ranked, `mutation{archive(search:" ")}`, `mutation{archive(where:{id:{gt:0}},orderBy:{searchRank:desc})}`} {
			scope := ctx
			if doc == ranked {
				scope = context.WithValue(ctx, deny{}, "description")
			}
			if len(api.ExecuteOn(scope, actions, doc, "", nil).Errors) == 0 || actions.queries.Load() != 0 || selected != nil {
				t.Fatal(doc)
			}
		}
		success(t, api.ExecuteOn(ctx, actions, ranked, "", nil))
		if actions.queries.Load() != 1 || !slices.Equal(selected, []any{hits[1].id}) {
			t.Fatal(selected, hits)
		}
		if _, local := d.(sqlite.Dialect); !local {
			// A second transaction must skip the selected row until the action commits.
			var id int
			if err := db.QueryRowContext(ctx, "SELECT id FROM products WHERE id="+d.Bind(1)+" FOR UPDATE SKIP LOCKED", hits[1].id).Scan(&id); err != sql.ErrNoRows {
				t.Fatalf("target %s is not locked: got %d, %v", hits[1].id, id, err)
			}
		}
		success(t, api.ExecuteOn(ctx, actions, `mutation{archive(search:"green tea",where:{id:{gt:4}})}`, "", nil))
		if actions.queries.Load() != 2 || !slices.Equal(selected, []any{"5", "6"}) {
			t.Fatal(selected)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		for i, h := range hits {
			data := success(t, api.ExecuteOn(ctx, trace, doc, "", vars))["products"].([]any)
			if len(data) != 1 || counter.queries.Load() != int32(i+1) || strings.Contains(trace.query, "green tea") {
				t.Fatal(data, trace.query)
			}
			if i == 0 {
				switch d.(type) {
				case mysql.Dialect:
					var plan string
					if err := db.QueryRowContext(ctx, "EXPLAIN FORMAT=JSON "+trace.query, trace.args...).Scan(&plan); err != nil || !strings.Contains(plan, `"access_type": "fulltext"`) {
						t.Fatal(err, plan)
					}
				case sqlite.Dialect:
					rows, err := db.QueryContext(ctx, "EXPLAIN QUERY PLAN "+trace.query, trace.args...)
					if err != nil {
						t.Fatal(err)
					}
					found := false
					for rows.Next() {
						var id, parent, unused int
						var detail string
						if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
							t.Fatal(err)
						}
						found = found || strings.Contains(detail, "VIRTUAL TABLE INDEX")
					}
					rows.Close()
					if rows.Err() != nil || !found {
						t.Fatal("missing FTS5 scan", rows.Err())
					}
				}
			}
			row := data[0].(map[string]any)
			if row["id"] != h.id || float32(row["searchRank"].(float64)) != float32(h.score) {
				t.Fatal(i, row["id"], row["searchRank"], h)
			}
			vars["after"] = row["cursor"]
		}
		if got := success(t, api.Execute(ctx, doc, "", vars))["products"].([]any); len(got) != 0 {
			t.Fatal(got)
		}
		const batch = `{a:products(search:"tea",where:{id:{in:[1,2]}},orderBy:{idList:[1,2]}){name(where:{id:{eq:1}})} b:products(search:"coffee"){id}}`
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, trace, batch, "", nil)))
		if string(got) != `{"a":[{"name":"green"},{"name":null}],"b":[{"id":"4"}]}` || counter.queries.Load() != int32(len(hits)+1) {
			t.Fatal(string(got), trace.query)
		}
		if strings.Contains(trace.query, "highlight(") || strings.Contains(trace.query, "ts_headline(") {
			t.Fatal("unused headline projection", trace.query)
		}
		t.Run("headlines", func(t *testing.T) {
			counter.queries.Store(0)
			const query = `query($q:String!){products(search:$q,orderBy:{id:asc}){id title:searchHeadlineName searchHeadlineDescription searchRank}}`
			intro, _ := json.Marshal(success(t, api.Execute(ctx, `{__type(name:"Products"){fields{name}}}`, "", nil)))
			_, unsupported := d.(mysql.Dialect)
			for _, name := range []string{"searchHeadlineName", "searchHeadlineDescription"} {
				if strings.Contains(string(intro), name) == unsupported {
					t.Fatal(name, string(intro))
				}
			}
			if unsupported {
				if len(api.ExecuteOn(ctx, trace, query, "", vars).Errors) == 0 || counter.queries.Load() != 0 {
					t.Fatal("unexpected headline support")
				}
				return
			}
			for _, bad := range []string{`{products{searchHeadlineName}}`, `{products(search:"tea"){countRows searchHeadlineDescription}}`} {
				if len(api.ExecuteOn(ctx, trace, bad, "", nil).Errors) == 0 {
					t.Fatal(bad)
				}
			}
			if len(api.ExecuteOn(context.WithValue(ctx, deny{}, "description"), trace, query, "", vars).Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal("invalid headline reached SQL")
			}
			got := success(t, api.ExecuteOn(ctx, trace, query, "", vars))["products"].([]any)
			if counter.queries.Load() != 1 || len(got) != 4 || strings.Contains(trace.query, "green tea") {
				t.Fatal(got, trace.query)
			}
			sqlText := `SELECT p.id,highlight(products_fts,0,'<b>','</b>'),highlight(products_fts,1,'<b>','</b>') FROM products_fts JOIN products p ON p.id=products_fts.rowid WHERE products_fts MATCH 'green AND tea' AND tenant='A' ORDER BY p.id`
			if _, ok := d.(postgres.Dialect); ok {
				sqlText = `SELECT id,ts_headline('simple',name,q),ts_headline('simple',description,q) FROM products,plainto_tsquery('simple','green tea') q WHERE tenant='A' AND id IN(1,2,5,6) ORDER BY id`
			}
			rows, err := db.Query(sqlText)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for _, item := range got {
				var id string
				var title, description *string
				if !rows.Next() {
					t.Fatal(rows.Err())
				}
				if err := rows.Scan(&id, &title, &description); err != nil {
					t.Fatal(err)
				}
				row := item.(map[string]any)
				if row["id"] != id || title == nil || row["title"] != *title || description == nil && row["searchHeadlineDescription"] != nil || description != nil && row["searchHeadlineDescription"] != *description {
					t.Fatal(row, id, title, description)
				}
			}
			if rows.Next() || rows.Err() != nil {
				t.Fatal(rows.Err())
			}
		})
		stream, err := api.Subscribe(ctx, `subscription{products(search:"coffee"){id}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"products":[{"id":"4"}]}`)
		exec(t, db, "UPDATE products SET description='tea' WHERE id=4")
		frame(t, stream, `{"products":[]}`)
		cancel()
		frame(t, stream, "")
	})
}

func TestCrossFieldSearch(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(10),name VARCHAR(50),score INTEGER)")
		defer exec(t, db, "DROP TABLE products")
		exec(t, db, "INSERT INTO products VALUES (1,'A','MiXeD%_! 42',NULL),(2,'A','mixedxx!',42),(3,'B','mixed%_!',42),(4,'A',NULL,-42)")
		cfg := configured()
		cfg.Refresh = 20 * time.Millisecond
		r := &cfg.Resources[0]
		r.Fields = append(r.Fields, "score")
		r.Search = engine.Search{CrossField: true, Columns: []string{"score", "name"}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		var deny bool
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if deny && slices.Contains(a.Reads, "score") && slices.Contains(a.Filters, "score") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}
		api := setup(t, db, d, cfg)
		r.Search.Columns[0] = "tenant"
		counter := &counting{Runner: db}
		trace := &recordQuery{Runner: counter}
		const page = `query($s:String!){products(search:$s,orderBy:{id:asc}){id} total:products(search:$s){countRows}}`
		run := func(doc, term string, want ...string) {
			t.Helper()
			counter.queries.Store(0)
			result := success(t, api.ExecuteOn(ctx, trace, doc, "", map[string]any{"s": term}))
			rows := result["products"].([]any)
			if counter.queries.Load() != 1 || len(rows) != len(want) || result["total"].([]any)[0].(map[string]any)["countRows"] != strconv.Itoa(len(want)) || strings.Contains(trace.query, term) {
				t.Fatal(result, trace.query)
			}
			for i, row := range rows {
				if row.(map[string]any)["id"] != want[i] {
					t.Fatal(result, want)
				}
			}
		}
		run(page, "42", "1", "2")
		run(page, "mixed%_!", "1")
		run(page, "-42", "4")
		run(page, "042")
		run(page, "9223372036854775808")
		run(strings.ReplaceAll(page, "search:$s", "search:$s,where:{id:{gt:1}}"), "42", "2")
		const next = `query($s:String!,$after:ID){products(search:$s,after:$after,limit:1){id cursor}}`
		vars := map[string]any{"s": "42"}
		first := success(t, api.Execute(ctx, next, "", vars))["products"].([]any)[0].(map[string]any)
		vars["after"] = first["cursor"]
		second := success(t, api.Execute(ctx, next, "", vars))["products"].([]any)[0].(map[string]any)
		if first["id"] != "1" || second["id"] != "2" {
			t.Fatal(first, second)
		}
		vars["s"] = "mixed"
		if len(api.Execute(ctx, next, "", vars).Errors) == 0 {
			t.Fatal("accepted cursor from another search")
		}
		deny = true
		counter.queries.Store(0)
		for _, doc := range []string{page, `{products(search:"  "){id}}`, `{products(search:"42"){searchRank}}`, `{products(search:"42",orderBy:{searchRank:desc}){id}}`} {
			if len(api.ExecuteOn(ctx, trace, doc, "", map[string]any{"s": "mixed"}).Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal(doc)
			}
			deny = false
		}
		for _, columns := range [][]string{nil, {"tenant"}, {"name", "name"}, {"unknown"}} {
			r.Search.Columns = columns
			if _, err := engine.New(ctx, db, d, *cfg); err == nil {
				t.Fatal(columns)
			}
		}
		r.Search.Columns = []string{"score"}
		api = setup(t, db, d, cfg)
		run(page, "no-number")
		run(page, "42", "2")
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := api.Subscribe(live, `subscription{products(search:"42"){id}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"products":[{"id":"2"}]}`)
		exec(t, db, "UPDATE products SET score=42 WHERE id=4")
		frame(t, stream, `{"products":[{"id":"2"},{"id":"4"}]}`)
		cancel()
		frame(t, stream, "")
		r.Search.Config = "index"
		if _, err := engine.New(ctx, db, d, *cfg); err == nil {
			t.Fatal("ambiguous search")
		}
	})
}

func TestScopedCrossFieldSearch(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant VARCHAR(10),name VARCHAR(50),score INTEGER,band INTEGER)")
		defer exec(t, db, "DROP TABLE products")
		exec(t, db, "INSERT INTO products VALUES (1,'A','find42',0,1),(2,'A','other',42,2),(3,'A','other',42,1),(4,'A','find42',0,2),(5,'B','find42',42,1)")
		cfg := configured()
		cfg.Refresh = 20 * time.Millisecond
		cfg.Revision = func(context.Context, engine.Runner, ...engine.Dependency) (string, error) { return "fixed", nil }
		r := &cfg.Resources[0]
		r.Fields = append(r.Fields, "score", "band")
		r.Search = engine.Search{CrossField: true, Columns: []string{"name", "score"}}
		r.Groups = []string{"band"}
		var denyScore, denyName, restrictStats atomic.Bool
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if slices.Contains(a.Fields, "name") {
				if denyName.Load() {
					return g, engine.ErrFieldDenied
				}
				g.Match = map[string]any{"band": 1}
			}
			if slices.Contains(a.Fields, "score") {
				if a.Action == "list" && denyScore.Load() {
					return g, engine.ErrFieldDenied
				}
				g.MatchAny = []map[string]any{{"band": 2}}
				if a.Action == "stats" && restrictStats.Load() {
					g.MatchAny = []map[string]any{{"band": 1}}
				}
			}
			return g, err
		}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api := setup(t, db, d, cfg)
		counter := &counting{Runner: db}
		trace := &recordQuery{Runner: counter}
		const page = `{products(search:"42"){id} n:products(search:"42"){countRows}}`
		check := func(filter string) {
			t.Helper()
			rows, err := db.Query("SELECT id FROM products WHERE tenant='A' AND (" + filter + ") ORDER BY id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var want []string
			for rows.Next() {
				var id string
				if err := rows.Scan(&id); err != nil {
					t.Fatal(err)
				}
				want = append(want, id)
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
			counter.queries.Store(0)
			got := success(t, api.ExecuteOn(ctx, trace, page, "", nil))
			items := got["products"].([]any)
			if len(items) != len(want) || got["n"].([]any)[0].(map[string]any)["countRows"] != strconv.Itoa(len(want)) || counter.queries.Load() != 1 || denyScore.Load() && strings.Contains(trace.query, "score") {
				t.Fatal(got, want, trace.query)
			}
			for i, v := range items {
				if v.(map[string]any)["id"] != want[i] {
					t.Fatal(got, want)
				}
			}
		}
		const nameMatch = "band=1 AND name LIKE '%42%'"
		check(nameMatch + " OR band=2 AND score=42")
		const next = `query($after:ID){products(search:"42",limit:1,after:$after){id cursor}}`
		first := success(t, api.Execute(ctx, next, "", nil))["products"].([]any)[0].(map[string]any)
		vars := map[string]any{"after": first["cursor"]}
		success(t, api.Execute(ctx, next, "", vars))
		// Grouped search checks list and stats independently. A change only
		// to the stats scope still invalidates the previous cursor.
		const groups = `query($after:ID){products(search:"42",limit:1,after:$after){band countRows cursor}}`
		prev := success(t, api.Execute(ctx, groups, "", nil))["products"].([]any)[0].(map[string]any)
		after := map[string]any{"after": prev["cursor"]}
		var band any = 2
		if _, ok := d.(sqlite.Dialect); ok {
			band = "2" // SQLite INTEGER is a lossless 64-bit value.
		}
		if next := success(t, api.Execute(ctx, groups, "", after))["products"].([]any); len(next) != 1 || next[0].(map[string]any)["band"] != band || next[0].(map[string]any)["countRows"] != "1" {
			t.Fatal(next)
		}
		restrictStats.Store(true)
		counter.queries.Store(0)
		if res := api.ExecuteOn(ctx, trace, groups, "", after); len(res.Errors) != 1 || counter.queries.Load() != 0 {
			t.Fatal("accepted old grouped search scope", res)
		}
		restrictStats.Store(false)
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := api.Subscribe(live, `subscription{products(search:"42"){id}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"products":[{"id":"1"},{"id":"2"}]}`)
		denyScore.Store(true)
		frame(t, stream, `{"products":[{"id":"1"}]}`)
		cancel()
		frame(t, stream, "")
		check(nameMatch)
		counter.queries.Store(0)
		for _, doc := range []string{next, `{products(search:"42"){score}}`, `{products(search:"42",where:{score:{eq:42}}){id}}`, `{products(search:"42",orderBy:{score:asc}){id}}`} {
			if len(api.ExecuteOn(ctx, trace, doc, "", vars).Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal(doc)
			}
		}
		denyName.Store(true)
		check("1=0")
	})
}
