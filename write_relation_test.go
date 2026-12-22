package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func generatedKeyType(d catalog.Dialect) string {
	switch d.(type) {
	case mysql.Dialect:
		return "INTEGER PRIMARY KEY AUTO_INCREMENT"
	case postgres.Dialect:
		return "SERIAL PRIMARY KEY"
	}
	return "INTEGER PRIMARY KEY"
}

func TestChildInsert(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := generatedKeyType(d)
		exec(t, db, "CREATE TABLE folders(id "+key+",tenant_id text,name text NOT NULL)")
		defer exec(t, db, "DROP TABLE folders")
		exec(t, db, "CREATE TABLE entries(id "+key+",tenant_id text,folder_id INTEGER NOT NULL,title text NOT NULL CHECK(title<>''),FOREIGN KEY(folder_id) REFERENCES folders(id))")
		defer exec(t, db, "DROP TABLE entries")
		type hiddenParent struct{}
		type denied struct{}
		e := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Resource == "Entries" && a.Action == "create" && (!slices.Contains(a.Inputs, "folder_id") || ctx.Value(denied{}) != nil) {
				return engine.Grant{}, errors.New("denied")
			}
			if a.Resource == "Folders" && a.Action == "list" && ctx.Value(hiddenParent{}) != nil {
				return engine.Grant{}, errors.New("parent hidden")
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		meta := success(t, e.Execute(ctx, `{__type(name:"FoldersDetachments"){name}}`, "", nil))
		if meta["__type"] != nil {
			t.Fatal("required foreign key must not expose detach", meta)
		}
		const doc = `mutation Add($rows:[FoldersInsertRow!]!){folders(insert:$rows){name entries{title}}}`
		vars := map[string]any{"rows": []any{map[string]any{"name": "alpha", "entries": []any{map[string]any{"title": "one"}, map[string]any{"title": "two"}}}}}
		got, _ := json.Marshal(success(t, e.Execute(ctx, doc, "", vars)))
		if string(got) != `{"folders":[{"entries":[{"title":"one"},{"title":"two"}],"name":"alpha"}]}` {
			t.Fatal(string(got))
		}
		verify := func() {
			t.Helper()
			var n, m, visible int
			if err := db.QueryRow("SELECT (SELECT count(*) FROM folders),(SELECT count(*) FROM entries),count(*) FROM folders f JOIN entries e ON f.id=e.folder_id WHERE f.tenant_id='A' AND e.tenant_id=f.tenant_id AND f.name='alpha' AND e.title IN ('one','two')").Scan(&n, &m, &visible); err != nil || n != 1 || m != 2 || visible != 2 {
				t.Fatal(n, m, visible, err)
			}
		}
		verify()
		for _, child := range []string{`{title:"bad",folder:{connect:1}}`, `{title:"",id:99}`, `{title:"bad",tenantId:"B"}`, `{title:"first"},{title:""}`, strings.Repeat(`{title:"too many"} `, 201)} {
			q := `mutation{folders(insert:{name:"bad",entries:[` + child + `]}){id}}`
			if len(e.Execute(ctx, q, "", nil).Errors) == 0 {
				t.Fatalf("accepted %.90s", q)
			}
			verify()
		}
		if len(e.Execute(context.WithValue(ctx, denied{}, true), doc, "", vars).Errors) == 0 {
			t.Fatal("missing child authorization")
		}
		verify()
		// Even without a result projection the child must be allowed to reference its parent.
		hidden := context.WithValue(ctx, hiddenParent{}, true)
		if r := e.Execute(hidden, `mutation{folders(insert:{name:"hidden",entries:[{title:"child"}]},returnRows:false){id}}`, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
			t.Fatal(r)
		}
		verify()
		if len(success(t, e.Execute(context.WithValue(ctx, identity{}, "B"), "{folders{id} entries{id}}", "", nil))["entries"].([]any)) != 0 {
			t.Fatal("tenant isolation")
		}
		success(t, e.Execute(ctx, `mutation{folders(insert:{id:1,name:"ignore",entries:[{title:"ignored"}]},onConflict:get){id}}`, "", nil))
		verify()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		counter := &counting{Runner: tx}
		batch := `mutation{folders(insert:[{id:500,name:"x",entries:[{title:"a"},{title:"b"}]},{id:501,name:"y",entries:[{title:"c"}]}]){name entries{title}}}`
		got, _ = json.Marshal(success(t, e.ExecuteOn(ctx, counter, batch, "", nil)))
		if string(got) != `{"folders":[{"entries":[{"title":"a"},{"title":"b"}],"name":"x"},{"entries":[{"title":"c"}],"name":"y"}]}` || counter.queries.Load() != 2 || counter.execs.Load() != 2 {
			t.Fatalf("%s queries=%d execs=%d", got, counter.queries.Load(), counter.execs.Load())
		}
		t.Run("generated parent keys", func(t *testing.T) {
			const doc = `mutation{folders(insert:[{name:"delta",entries:[{title:"d"}]},{name:"echo",entries:[{title:"e"}]}],orderBy:{name:desc}){name entries{title}}}`
			data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, tx, doc, "", nil)))
			if string(data) != `{"folders":[{"entries":[{"title":"e"}],"name":"echo"},{"entries":[{"title":"d"}],"name":"delta"}]}` {
				t.Fatal(string(data))
			}
			var n int
			if err := tx.QueryRow("SELECT COUNT(*) FROM entries e JOIN folders f ON f.id=e.folder_id WHERE (f.name='delta' AND e.title='d') OR (f.name='echo' AND e.title='e')").Scan(&n); err != nil || n != 2 {
				t.Fatal(n, err)
			}
		})
	})
}

func TestGeneratedBatch(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := generatedKeyType(d)
		exec(t, db, "CREATE TABLE ranks(id "+key+",tenant_id VARCHAR(8),score smallint NOT NULL UNIQUE,lo smallint DEFAULT 1,hi smallint DEFAULT 9)")
		defer exec(t, db, "DROP TABLE ranks")
		type denyOrder struct{}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		e := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(denyOrder{}) == true && slices.Contains(a.Filters, "score") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}})
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		const add = `mutation Add($by:[RanksOrderBy!]){ranks(insert:[{score:8},{score:2},{score:5}],orderBy:$by){id score}}`
		got := success(t, e.ExecuteOn(ctx, c, add, "", map[string]any{"by": []any{map[string]any{"score": "desc"}}}))
		queries, execs := int32(2), int32(0)
		if _, ok := d.(mysql.Dialect); ok {
			queries, execs = 1, 3
		}
		if c.queries.Load() != queries || c.execs.Load() != execs {
			t.Fatal(c.queries.Load(), c.execs.Load())
		}
		rows, err := tx.Query("SELECT id,score FROM ranks WHERE tenant_id='A' ORDER BY score DESC")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var want []map[string]any
		for rows.Next() {
			var id string
			var score int
			if err := rows.Scan(&id, &score); err != nil {
				t.Fatal(err)
			}
			want = append(want, map[string]any{"id": id, "score": score})
		}
		a, _ := json.Marshal(got["ranks"])
		b, _ := json.Marshal(want)
		if rows.Err() != nil || len(want) != 3 || string(a) != string(b) {
			t.Fatal(rows.Err(), string(a), string(b))
		}
		for _, doc := range []string{
			fmt.Sprintf(`mutation{ranks(changes:[{id:%s,patch:{score:11}},{id:%s,patch:{score:13}}],orderBy:{score:desc}){score}}`, want[0]["id"], want[2]["id"]),
			`mutation{ranks(where:{score:{gt:10}},delete:true,orderBy:{score:desc}){score}}`,
		} {
			got, _ := json.Marshal(success(t, e.ExecuteOn(ctx, tx, doc, "", nil)))
			if string(got) != `{"ranks":[{"score":13},{"score":11}]}` {
				t.Fatal(string(got))
			}
		}
		const mixed = `mutation{ranks(insert:[{score:14,lo:null},{score:15,lo:3},{score:16,hi:7},{score:17,lo:2}],orderBy:{id:asc}){score lo hi}}`
		c = &counting{Runner: tx}
		data, _ := json.Marshal(success(t, e.ExecuteOn(ctx, c, mixed, "", nil)))
		if string(data) != `{"ranks":[{"hi":9,"lo":null,"score":14},{"hi":9,"lo":3,"score":15},{"hi":7,"lo":1,"score":16},{"hi":9,"lo":2,"score":17}]}` {
			t.Fatal(string(data))
		}
		statements := int32(4) // three column groups and a single readback
		if _, ok := d.(mysql.Dialect); ok {
			statements = 5 // LastInsertId per row
		}
		if c.queries.Load()+c.execs.Load() != statements {
			t.Fatal(c.queries.Load(), c.execs.Load())
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		for _, doc := range []string{
			`mutation{ranks(insert:[{score:7},{score:7}]){id}}`,
			`mutation{ranks(insert:[{score:6},{id:22,score:9}]){id}}`,
			`mutation{ranks(insert:[{score:6},{score:9}],orderBy:{score:asc}){id}}`,
		} {
			if r := e.Execute(context.WithValue(ctx, denyOrder{}, true), doc, "", nil); len(r.Errors) == 0 {
				t.Fatal("unexpected success", doc)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM ranks").Scan(&n); err != nil || n != 0 {
				t.Fatal(err, n)
			}
		}
	})
}

func TestRelatedUpdate(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols, rows string }{
			{"folders", "name VARCHAR(30) NOT NULL CHECK(name<>'bad')", "(1,'A','docs'),(2,'A','other'),(3,'B','secret')"},
			{"entries", "title VARCHAR(30),folder_id INTEGER,FOREIGN KEY(folder_id) REFERENCES folders(id)", "(1,'A','old',1),(2,'A','old',1),(3,'B','hidden',1),(4,'A','other',2),(5,'A','old',3)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),"+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
			exec(t, db, "INSERT INTO "+table.name+" VALUES"+table.rows)
		}
		type deny struct{}
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(deny{}) == a.Resource+"."+a.Action {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation{folders(id:1,update:{name:"work"},related:{entries:{where:{title:{eq:"old"}},update:{title:"new"}}}){name entries{title}}}`
		const single = `mutation{entries(id:1,update:{title:"ok"},related:{folder:{update:{name:"done"}}}){title folder{name}}}`
		verify := func(want string) {
			t.Helper()
			rows, err := db.Query("SELECT f.name,e.title FROM entries e JOIN folders f ON f.id=e.folder_id ORDER BY e.id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []string
			for rows.Next() {
				var name, title string
				if err := rows.Scan(&name, &title); err != nil {
					t.Fatal(err)
				}
				got = append(got, name+"/"+title)
			}
			if rows.Err() != nil || strings.Join(got, ",") != want {
				t.Fatal(rows.Err(), got)
			}
		}
		for _, q := range []string{
			strings.Replace(doc, "work", "bad", 1),
			strings.Replace(doc, `title:{eq:"old"}`, "id:{eq:3}", 1),
			strings.Replace(doc, `title:{eq:"old"}`, "id:{eq:4}", 1),
			strings.Replace(doc, `title:"new"`, "folder:{connect:2}", 1),
			strings.Replace(doc, "id:1", "where:{id:{eq:1}}", 1),
			strings.Replace(single, "id:1", "id:5", 1),
			strings.Replace(single, `title:"ok"`, "folder:{connect:2}", 1),
			`mutation{folders(id:1,update:{name:"badchange"},related:null){name}}`,
		} {
			if len(api.Execute(ctx, q, "", nil).Errors) == 0 {
				t.Fatal("accepted", q)
			}
		}
		for _, key := range []string{"Entries.update", "Entries.list", "Folders.list", "Folders.update"} {
			if len(api.Execute(context.WithValue(ctx, deny{}, key), doc, "", nil).Errors) == 0 {
				t.Fatal(key)
			}
		}
		verify("docs/old,docs/old,docs/hidden,other/other,secret/old")
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		data, _ := json.Marshal(success(t, api.ExecuteOn(ctx, c, doc, "", nil)))
		if string(data) != `{"folders":[{"entries":[{"title":"new"},{"title":"new"}],"name":"work"}]}` || c.queries.Load() != 3 || c.execs.Load() != 2 {
			t.Fatal(string(data), c.queries.Load(), c.execs.Load())
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		verify("work/new,work/new,work/hidden,other/other,secret/old")
		data, _ = json.Marshal(success(t, api.Execute(ctx, single, "", nil)))
		if string(data) != `{"entries":[{"folder":{"name":"done"},"title":"ok"}]}` {
			t.Fatal(string(data))
		}
		verify("done/ok,done/new,done/hidden,other/other,secret/old")
		var rows []string
		for i := range 201 {
			rows = append(rows, fmt.Sprintf("(%d,'A','old',1)", 10+i))
		}
		exec(t, db, "INSERT INTO entries VALUES"+strings.Join(rows, ","))
		if len(api.Execute(ctx, doc, "", nil).Errors) == 0 {
			t.Fatal("oversized update accepted")
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM entries WHERE title='old' AND folder_id=1").Scan(&n); err != nil || n != 201 {
			t.Fatal(n, err)
		}
		exec(t, db, "DELETE FROM entries WHERE id=210")
		tx, err = db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c = &counting{Runner: tx}
		success(t, api.ExecuteOn(ctx, c, doc, "", nil))
		if err := tx.QueryRow("SELECT count(*) FROM entries WHERE title='new' AND folder_id=1").Scan(&n); err != nil || n != 201 || c.queries.Load() != 3 || c.execs.Load() != 2 {
			t.Fatal(n, err, c.queries.Load(), c.execs.Load())
		}
	})
}

func TestSelfReturning(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),name VARCHAR(20),parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES nodes(id))")
		defer exec(t, db, "DROP TABLE nodes")
		exec(t, db, "INSERT INTO nodes VALUES(1,'A','root',NULL),(2,'A','old',1),(3,'A','new',NULL),(4,'B','hidden',NULL),(5,'A','other',NULL)")
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "list" && slices.Contains(a.Filters, "name") {
				return engine.Grant{}, errors.New("name filter denied")
			}
			return policy(ctx, a)
		}}
		api := restoredEngine(t, db, d, cfg, setup(t, db, d, &cfg))
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const insert = `mutation Add($rows:NodesWhere!){nodes(insert:{id:6,name:"parent"},attach:{nodes:{ids:[3]}},returning:$rows,orderBy:{id:desc}){id parentId}}`
		for _, bad := range []string{
			`mutation{nodes(insert:{id:6,name:"bad"},returning:{id:{eq:6}}){id}}`,
			`mutation{nodes(id:1,update:{name:"bad"},attach:{nodes:{ids:[3]}},returning:null){id}}`,
			`mutation{nodes(id:1,update:{name:"bad"},detach:{nodes:{ids:[2]}},returning:{}){id}}`,
			`mutation{nodes(id:1,update:{name:"bad"},attach:{nodes:{ids:[4]}},returning:{id:{eq:1}}){id}}`,
		} {
			if r := api.Execute(ctx, bad, "", nil); len(r.Errors) == 0 {
				t.Fatal(bad)
			}
		}
		if r := api.Execute(ctx, insert, "", map[string]any{"rows": map[string]any{"name": map[string]any{"eq": "new"}}}); len(r.Errors) != 1 || r.Errors[0].Message != "access denied" {
			t.Fatal(r.Errors)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM nodes WHERE id=6 OR (id=1 AND name<>'root') OR (id IN(3,4) AND parent_id IS NOT NULL) OR (id=2 AND parent_id IS NULL)").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		for _, tc := range []struct {
			doc, want string
			cost      int
		}{
			{insert, `[{"id":"6","parentId":null},{"id":"3","parentId":"6"}]`, 5},
			{`mutation{nodes(id:1,update:{name:"moved"},attach:{nodes:{ids:[3]}},detach:{nodes:{ids:[2]}},returning:{id:{in:[1,2,3,4,5]}}){id name parentId}}`, `[{"id":"1","name":"moved","parentId":null},{"id":"2","name":"old","parentId":null},{"id":"3","name":"new","parentId":"1"}]`, 6},
			{`mutation{nodes(id:1,update:{name:"moved"},attach:{nodes:{where:{and:[{id:{eq:3}},{parentId:{isNull:true}}]},expectedCount:1}},detach:{nodes:{where:{parentId:{eq:1}},expectedCount:1}},returning:{id:{in:[1,2,3,4,5]}}){id name parentId}}`, `[{"id":"1","name":"moved","parentId":null},{"id":"2","name":"old","parentId":null},{"id":"3","name":"new","parentId":"1"}]`, 6},
			{`mutation{nodes(id:1,update:{name:"moved"},detach:{nodes:{ids:[2]}},returning:{id:{eq:2}}){id parentId}}`, `[{"id":"2","parentId":null}]`, 5},
			{`mutation{nodes(id:1,update:{name:"moved"},detach:{nodes:{ids:[2]}},returning:{id:{eq:5}}){id}}`, `[]`, 5},
		} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			c := &counting{Runner: tx}
			res := api.ExecuteOn(ctx, c, tc.doc, "", map[string]any{"rows": map[string]any{"id": map[string]any{"gte": 1}}})
			if err = tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			got, _ := json.Marshal(success(t, res)["nodes"])
			if string(got) != tc.want || int(c.queries.Load()+c.execs.Load()) != tc.cost {
				t.Fatal(tc.doc, string(got), c.queries.Load(), c.execs.Load())
			}
		}
	})
}

func TestSelfRelatedUpdate(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,tenant_id VARCHAR(10),name VARCHAR(20) CHECK(name<>'bad'),parent_id INTEGER, FOREIGN KEY(parent_id) REFERENCES nodes(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE nodes") })
		exec(t, db, "INSERT INTO nodes VALUES(1,'A','root',NULL),(2,'A','mid',1),(3,'A','leaf',2),(4,'B','hidden',2),(5,'A','cycle',NULL)")
		exec(t, db, "UPDATE nodes SET parent_id=id WHERE id=5")
		api := setup(t, db, d, &engine.Config{Policy: policy})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation{nodes(id:2,update:{name:"M"},related:{parent:{update:{name:"R"}},nodes:{where:{name:{eq:"leaf"}},update:{name:"L"}}}){name parent{name} nodes{name}}}`
		for _, q := range []string{
			strings.Replace(doc, `name:"M"`, `name:"bad"`, 1),
			strings.Replace(doc, `"leaf"`, `"hidden"`, 1),
			`mutation{nodes(id:2,update:{name:"badMove"},attach:{nodes:{ids:[1]}}){id}}`,
			`mutation{nodes(id:1,update:{name:"badMove",parentId:3},attach:{nodes:{ids:[3]}}){id}}`,
			`mutation{nodes(id:1,update:{name:"badMove"},attach:{nodes:{ids:[1]}}){id}}`,
			`mutation{nodes(id:5,update:{name:"first"},related:{parent:{update:{name:"second"}}}){id}}`,
			`mutation{nodes(id:2,update:{name:"first"},related:{nodes:{where:{id:{eq:3}},update:{parentId:1}}}){id}}`,
		} {
			if len(api.Execute(ctx, q, "", nil).Errors) == 0 {
				t.Fatal("accepted", q)
			}
		}
		check := func(names string) {
			t.Helper()
			rows, err := db.Query("SELECT name FROM nodes ORDER BY id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []string
			for rows.Next() {
				var name string
				if err := rows.Scan(&name); err != nil {
					t.Fatal(err)
				}
				got = append(got, name)
			}
			if rows.Err() != nil || strings.Join(got, ",") != names {
				t.Fatal(got, rows.Err())
			}
		}
		check("root,mid,leaf,hidden,cycle")
		data, _ := json.Marshal(success(t, api.Execute(ctx, doc, "", nil)))
		if string(data) != `{"nodes":[{"name":"M","nodes":[{"name":"L"}],"parent":{"name":"R"}}]}` {
			t.Fatal(string(data))
		}
		check("R,M,L,hidden,cycle")

		// Node 1 is now both parent and child of node 2.
		exec(t, db, "UPDATE nodes SET parent_id=2 WHERE id=1")
		both := strings.Replace(doc, `"leaf"`, `"R"`, 1)
		both = strings.Replace(both, `name:"R"`, `name:"duplicate"`, 1)
		if r := api.Execute(ctx, both, "", nil); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "same record twice") {
			t.Fatal(r.Errors)
		}
		check("R,M,L,hidden,cycle")
	})
}

// The second query locks the matching targets. A correlated lookup can
// scan the entire target even with an index covering both foreign keys.
type relatedPlan struct {
	*counting
	t *testing.T
}

func (my relatedPlan) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	if my.queries.Load() == 1 {
		rows, err := my.Runner.QueryContext(ctx, "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				return nil, err
			}
			if strings.HasPrefix(detail, "SCAN ") {
				my.t.Errorf("%s: %s", detail, query)
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return my.counting.QueryContext(ctx, query, args...)
}

func TestCompositeRelatedUpdate(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE variants(id INTEGER PRIMARY KEY, product SMALLINT NOT NULL, sku SMALLINT NOT NULL, title VARCHAR(20), UNIQUE(product,sku))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE variants") })
		exec(t, db, "CREATE TABLE orders(id INTEGER PRIMARY KEY, product SMALLINT, sku SMALLINT, note VARCHAR(20), FOREIGN KEY(product,sku) REFERENCES variants(product,sku))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE orders") })
		exec(t, db, "CREATE INDEX orders_variant ON orders(product,sku)")
		exec(t, db, "INSERT INTO variants VALUES(7,1,1,'a'),(8,1,2,'b'),(9,2,2,'c')")
		exec(t, db, "INSERT INTO orders VALUES(1,1,1,'old'),(2,1,2,'old'),(3,2,2,'old'),(4,NULL,2,'old'),(5,1,2,'old')")
		type deny struct{}
		api := setup(t, db, d, &engine.Config{Discovery: &engine.Discovery{CompositeReads: true}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.Action == "list" && ctx.Value(deny{}) == a.PublicName && slices.Contains(a.Reads, "sku") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const forward = `mutation{orders(id:2,update:{note:"first"},related:{variants:{update:{title:"new"}}}){note variants{title}}}`
		const reverse = `mutation{variants(id:8,update:{title:"last"},related:{orders:{where:{note:{eq:"old"}},update:{note:"done"}}}){title orders{note}}}`
		for _, table := range []string{"orders", "variants"} {
			if len(api.Execute(context.WithValue(ctx, deny{}, table), strings.Replace(forward, "note variants{title}", "id", 1), "", nil).Errors) == 0 {
				t.Fatal(table)
			}
		}
		for _, doc := range []string{
			strings.Replace(forward, "id:2", "id:4", 1),
			strings.Replace(forward, `note:"first"`, "sku:1", 1),
			strings.Replace(reverse, `note:"done"`, "product:2", 1),
			strings.Replace(reverse, `title:"last"`, "product:3", 1),
		} {
			if len(api.Execute(ctx, doc, "", nil).Errors) == 0 {
				t.Fatal("accepted", doc)
			}
		}
		check := func(want string) {
			t.Helper()
			rows, err := db.Query("SELECT o.note,coalesce(v.title,'-') FROM orders o LEFT JOIN variants v ON o.product=v.product AND o.sku=v.sku ORDER BY o.id")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var got []string
			for rows.Next() {
				var note, title string
				if err := rows.Scan(&note, &title); err != nil {
					t.Fatal(err)
				}
				got = append(got, note+"/"+title)
			}
			if rows.Err() != nil || strings.Join(got, ",") != want {
				t.Fatal(got, rows.Err())
			}
		}
		check("old/a,old/b,old/c,old/-,old/b")
		for _, tc := range []struct{ doc, want string }{
			{forward, "old/a,first/new,old/c,old/-,old/new"},
			{reverse, "old/a,first/last,old/c,old/-,done/last"},
		} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			c := &counting{Runner: tx}
			var runner engine.Runner = c
			if _, ok := d.(sqlite.Dialect); ok {
				runner = relatedPlan{c, t}
			}
			success(t, api.ExecuteOn(ctx, runner, tc.doc, "", nil))
			if c.queries.Load() != 3 || c.execs.Load() != 2 {
				t.Fatal(c.queries.Load(), c.execs.Load())
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			check(tc.want)
		}
	})
}

func TestNestedChildren(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := generatedKeyType(d)
		for _, table := range []struct{ name, extra string }{
			{"folders", ""},
			{"entries", ",folder_id INTEGER NOT NULL,FOREIGN KEY(folder_id) REFERENCES folders(id)"},
			{"notes", ",entry_id INTEGER NOT NULL,FOREIGN KEY(entry_id) REFERENCES entries(id)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"(id "+key+",tenant_id VARCHAR(8) NOT NULL,name VARCHAR(16) NOT NULL CHECK(name<>''),label VARCHAR(16) DEFAULT 'auto'"+table.extra+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
		}
		type deny struct{}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName == "notes" && a.Action == "create" && (!slices.Contains(a.Inputs, "entry_id") || ctx.Value(deny{}) != nil) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}})
		const doc = `mutation Add($rows:[FoldersInsertRow!]!){folders(insert:$rows,orderBy:{name:asc}){name entries(orderBy:{name:asc}){name notes(orderBy:{name:asc}){name}}}}`
		const want = `{"folders":[{"entries":[{"name":"a","notes":[{"name":"x"},{"name":"y"}]},{"name":"b","notes":[]}],"name":"first"},{"entries":[{"name":"c","notes":[{"name":"z"}]}],"name":"second"}]}`
		type row = map[string]any
		x, y, z := row{"name": "x"}, row{"name": "y"}, row{"name": "z"}
		a, b, c := row{"name": "a", "notes": []any{x, y}}, row{"name": "b", "notes": []any{}}, row{"name": "c", "notes": []any{z}}
		first, second := row{"name": "first", "entries": []any{a, b}}, row{"name": "second", "entries": []any{c}}
		vars := row{"rows": []any{second, first}}
		fail := func(ctx context.Context) {
			t.Helper()
			if r := api.Execute(ctx, doc, "", vars); len(r.Errors) == 0 {
				t.Fatal("accepted invalid nested insert")
			}
			var n int
			if err := db.QueryRow("SELECT (SELECT count(*) FROM folders)+(SELECT count(*) FROM entries)+(SELECT count(*) FROM notes)").Scan(&n); err != nil || n != 0 {
				t.Fatal(err, n)
			}
		}
		fail(context.WithValue(ctx, deny{}, true))
		a["name"] = ""
		failed := api.Execute(ctx, doc, "", vars)
		if len(failed.Errors) != 1 || fmt.Sprint(failed.Errors[0].Extensions["inputPath"]) != "[insert 1 entries 0]" {
			t.Fatal(failed.Errors)
		}
		a["name"] = "a"
		y["name"] = ""
		fail(ctx)
		y["name"] = "y"
		for _, field := range []string{"entry", "entryId", "tenantId"} {
			y[field] = "1"
			count := &counting{Runner: db}
			if r := api.ExecuteOn(ctx, count, doc, "", vars); len(r.Errors) == 0 || count.execs.Load()+count.queries.Load() != 0 {
				t.Fatal(field, r.Errors)
			}
			delete(y, field)
		}
		c["notes"] = slices.Repeat([]any{z}, 199)
		fail(ctx)
		c["notes"] = []any{z}
		for _, generated := range []bool{true, false} {
			t.Run(fmt.Sprintf("generated=%t", generated), func(t *testing.T) {
				if !generated {
					for i, item := range []row{second, first, c, b, a, x, y, z} {
						item["id"] = i + 101
					}
				}
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				count := &counting{Runner: tx}
				got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, count, doc, "", vars)))
				statements := count.execs.Load() + count.queries.Load()
				if string(got) != want || generated && statements != 9 || !generated && (count.execs.Load() != 3 || count.queries.Load() != 3) {
					t.Fatal(string(got), count.execs.Load(), count.queries.Load())
				}
				var n int
				if err := tx.QueryRow(`SELECT count(*) FROM folders f JOIN entries e ON e.folder_id=f.id AND e.tenant_id=f.tenant_id JOIN notes n ON n.entry_id=e.id AND n.tenant_id=e.tenant_id WHERE f.tenant_id='A' AND ((f.name='first' AND e.name='a' AND n.name IN ('x','y')) OR (f.name='second' AND e.name='c' AND n.name='z'))`).Scan(&n); err != nil || n != 3 {
					t.Fatal(err, n)
				}
			})
		}
		t.Run("optional columns", func(t *testing.T) {
			const mixed = `mutation {folders(insert:[
				{name:"first",entries:[{name:"a",label:null,notes:[{name:"w"},{name:"x"},{name:"y",label:null}]}]},
				{name:"second",label:"custom",entries:[{name:"b",notes:[{name:"z"}]}]}
			],orderBy:{id:asc}){name label entries{name label notes(orderBy:{id:asc}){name label}}}}`
			bad := strings.Replace(mixed, `name:"z"`, `name:""`, 1)
			if result := api.Execute(ctx, bad, "", nil); len(result.Errors) == 0 {
				t.Fatal("accepted invalid final group")
			}
			var n int
			if err := db.QueryRow("SELECT (SELECT count(*) FROM folders)+(SELECT count(*) FROM entries)+(SELECT count(*) FROM notes)").Scan(&n); err != nil || n != 0 {
				t.Fatal(err, n)
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			count := &counting{Runner: tx}
			got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, count, mixed, "", nil)))
			const expected = `{"folders":[{"entries":[{"label":null,"name":"a","notes":[{"label":"auto","name":"w"},{"label":"auto","name":"x"},{"label":null,"name":"y"}]}],"label":"auto","name":"first"},{"entries":[{"label":"auto","name":"b","notes":[{"label":"auto","name":"z"}]}],"label":"custom","name":"second"}]}`
			if string(got) != expected || count.execs.Load()+count.queries.Load() != 10 {
				t.Fatal(string(got), count.execs.Load(), count.queries.Load())
			}
			if err := tx.QueryRow(`SELECT count(*) FROM notes y JOIN notes z ON y.id<z.id JOIN entries e ON e.id=z.entry_id JOIN folders f ON f.id=e.folder_id WHERE y.name='y' AND y.label IS NULL AND z.name='z' AND z.label='auto' AND e.name='b' AND f.label='custom'`).Scan(&n); err != nil || n != 1 {
				t.Fatal(err, n)
			}
		})
	})
}

func TestNestedChildCycle(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE authors(id INTEGER PRIMARY KEY,book_id INTEGER REFERENCES books(id))")
	exec(t, db, "CREATE TABLE books(id INTEGER PRIMARY KEY,author_id INTEGER REFERENCES authors(id))")
	api := setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(t.Context(), identity{}, "A")
	const doc = `mutation($row:AuthorsInsertRow!){authors(insert:[$row]){id}}`
	insert := func(depth int) *gql.Result {
		row := map[string]any{"id": depth + 1}
		for i := depth; i > 0; i-- {
			name := "books"
			if i%2 == 0 {
				name = "authors"
			}
			row = map[string]any{"id": i, name: []any{row}}
		}
		return api.Execute(ctx, doc, "", map[string]any{"row": row})
	}
	if errs := insert(9).Errors; len(errs) == 0 || !strings.Contains(errs[0].Message, "depth exceeds 8") {
		t.Fatal(errs)
	}
	var n int
	if err := db.QueryRow("SELECT (SELECT count(*) FROM authors)+(SELECT count(*) FROM books)").Scan(&n); err != nil || n != 0 {
		t.Fatal(err, n)
	}
	success(t, insert(8))
	if err := db.QueryRow("SELECT count(*) FROM books b JOIN authors a ON b.author_id=a.id JOIN authors c ON c.book_id=b.id WHERE a.id+1=b.id AND b.id+1=c.id").Scan(&n); err != nil || n != 4 {
		t.Fatal(err, n)
	}
}

func BenchmarkChildInsert(b *testing.B) {
	db := sqliteDB(b)
	exec(b, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY,name TEXT)")
	exec(b, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,folder_id INTEGER REFERENCES folders(id),name TEXT)")
	exec(b, db, "CREATE TABLE notes(id INTEGER PRIMARY KEY,entry_id INTEGER REFERENCES entries(id),name TEXT)")
	api := setup(b, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(b.Context(), identity{}, "A")
	const doc = `mutation($rows:[FoldersInsertRow!]!){folders(insert:$rows){id}}`
	for _, nested := range []bool{false, true} {
		b.Run(fmt.Sprintf("grandchildren=%t", nested), func(b *testing.B) {
			rows := make([]any, 50)
			for i := range rows {
				entry := map[string]any{"id": i + 1, "name": "entry"}
				if nested {
					entry["notes"] = []any{map[string]any{"name": "note"}}
				}
				rows[i] = map[string]any{"id": i + 1, "name": "folder", "entries": []any{entry}}
			}
			vars := map[string]any{"rows": rows}
			b.ReportAllocs()
			for b.Loop() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				r := api.ExecuteOn(ctx, tx, doc, "", vars)
				if err = tx.Rollback(); err != nil {
					b.Fatal(err)
				}
				if len(success(b, r)["folders"].([]any)) != len(rows) {
					b.Fatal("unexpected parent count")
				}
			}
		})
	}
}

func TestAttachRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE folders(id "+generatedKeyType(d)+",tenant_id VARCHAR(8) NOT NULL,name VARCHAR(20) NOT NULL)")
		defer exec(t, db, "DROP TABLE folders")
		exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,folder_id INTEGER,FOREIGN KEY(folder_id) REFERENCES folders(id))")
		defer exec(t, db, "DROP TABLE entries")
		exec(t, db, "INSERT INTO entries VALUES(10,'A',NULL),(11,'A',NULL),(12,'B',NULL)")
		type deny struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if a.PublicName == "entries" && (ctx.Value(deny{}) == a.Action || a.Action == "update" && !slices.Contains(a.Inputs, "folder_id")) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		api := restoredEngine(t, db, d, cfg, setup(t, db, d, &cfg))
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation Move($link:FoldersAttachments!){folders(insert:{name:"new"},attach:$link){id entries{id folderId}}}`
		vars := func(ids ...any) map[string]any {
			return map[string]any{"link": map[string]any{"entries": map[string]any{"ids": ids, "expected": map[string]any{"folderId": map[string]any{"isNull": true}}}}}
		}
		for _, bad := range []string{
			`mutation{folders(insert:{name:"bad"},attach:null){id}}`,
			`mutation{folders(insert:{name:"bad"},attach:{}){id}}`,
			`mutation{folders(insert:{name:"bad"},attach:{entries:{ids:[10]}},onConflict:get){id}}`,
			`mutation{folders(insert:[{name:"a"},{name:"b"}],attach:{entries:{ids:[10]}}){id}}`,
			`mutation{folders(update:{name:"bad"},where:{id:{eq:1}},attach:{entries:{ids:[10]}}){id}}`,
			`mutation{folders(id:1,update:{name:"bad"},detach:null){id}}`,
			`mutation{folders(id:1,update:{name:"bad"},detach:{entries:null}){id}}`,
			`mutation{folders(insert:{name:"bad"},detach:{entries:{ids:[10]}}){id}}`,
		} {
			c := &counting{Runner: db}
			if r := api.ExecuteOn(ctx, c, bad, "", nil); len(r.Errors) == 0 || c.execs.Load()+c.queries.Load() != 0 {
				t.Fatal(bad, r.Errors)
			}
		}
		for _, input := range []map[string]any{vars(10, 12), vars(10, 10), vars(10, 99), vars([]any{}...), vars(slices.Repeat([]any{10}, 201)...)} {
			if r := api.Execute(ctx, doc, "", input); len(r.Errors) == 0 {
				t.Fatal(input)
			}
		}
		input := vars(11, 10)
		for _, op := range []string{"update", "list"} {
			if r := api.Execute(context.WithValue(ctx, deny{}, op), doc, "", input); len(r.Errors) == 0 {
				t.Fatal("missing child authorization", op)
			}
		}
		var n int
		if err := db.QueryRow("SELECT (SELECT count(*) FROM folders)+(SELECT count(*) FROM entries WHERE folder_id IS NOT NULL)").Scan(&n); err != nil || n != 0 {
			t.Fatal(n, err)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, c, doc, "", input)))
		var id int
		if err = tx.QueryRow("SELECT f.id,count(*) FROM folders f JOIN entries e ON f.id=e.folder_id AND f.tenant_id=e.tenant_id WHERE f.name='new' AND e.id IN(10,11) GROUP BY f.id").Scan(&id, &n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		want := fmt.Sprintf(`{"folders":[{"entries":[{"folderId":"%[1]d","id":"10"},{"folderId":"%[1]d","id":"11"}],"id":"%[1]d"}]}`, id)
		if string(got) != want || c.execs.Load()+c.queries.Load() != 5 {
			t.Fatal(string(got), c.execs.Load(), c.queries.Load())
		}
		if err = tx.Commit(); err != nil {
			t.Fatal(err)
		}
		if r := api.Execute(ctx, doc, "", input); len(r.Errors) == 0 {
			t.Fatal("accepted stale assignment")
		}
		if err = db.QueryRow("SELECT count(*) FROM folders").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		exec(t, db, "INSERT INTO entries VALUES(13,'A',NULL),(14,'A',NULL)")
		meta := success(t, api.Execute(ctx, `{__type(name:"FoldersDetachments"){inputFields{name type{name}}}}`, "", nil))
		if b, _ := json.Marshal(meta); string(b) != `{"__type":{"inputFields":[{"name":"entries","type":{"name":"EntriesAttach"}}]}}` {
			t.Fatal(string(b))
		}
		const swap = `mutation Swap($id:ID!, $in:[ID!]!, $out:[ID!]!){
            folders(id:$id,update:{name:"swapped"},attach:{entries:{ids:$in,expected:{folderId:{isNull:true}}}},detach:{entries:{ids:$out,expected:{folderId:{eq:$id}}}}){
                name entries{id}
            }
        }`
		swapVars := func(in, out []any) map[string]any { return map[string]any{"id": id, "in": in, "out": out} }
		for _, bad := range []map[string]any{
			swapVars([]any{13}, []any{14}), swapVars([]any{13}, []any{13}), swapVars([]any{13}, []any{10, 10}),
			swapVars([]any{12}, []any{10}), swapVars([]any{10}, []any{11}), swapVars([]any{13}, []any{10, 12}),
		} {
			if r := api.Execute(ctx, swap, "", bad); len(r.Errors) == 0 {
				t.Fatal(bad)
			}
		}
		for _, op := range []string{"list", "update"} {
			if r := api.Execute(context.WithValue(ctx, deny{}, op), swap, "", swapVars([]any{13}, []any{10})); len(r.Errors) == 0 {
				t.Fatal("unauthorized reassignment", op)
			}
		}
		if r := api.Execute(ctx, strings.Replace(swap, `name:"swapped"`, `name:null`, 1), "", swapVars([]any{13}, []any{10})); len(r.Errors) == 0 {
			t.Fatal("accepted invalid parent patch")
		}
		for _, bad := range []string{
			`mutation($id:ID!){folders(id:$id,update:{name:"bad"},attach:{entries:{ids:[13]}},related:{entries:{where:{id:{eq:13}},update:{folder:null}}}){id}}`,
			`mutation($id:ID!){folders(id:$id,update:{name:"bad"},detach:{entries:{ids:[13]}}){id}}`,
			`mutation($id:ID!){folders(id:$id,update:{name:"bad"},attach:{entries:{ids:[13]}},detach:{entries:{ids:[10],expected:{id:{eq:11}}}}){id}}`,
		} {
			if r := api.Execute(ctx, bad, "", map[string]any{"id": id}); len(r.Errors) == 0 {
				t.Fatal(bad)
			}
		}
		const original = "SELECT count(*) FROM entries e LEFT JOIN folders f ON f.id=e.folder_id WHERE (e.id IN(10,11) AND f.name='new') OR (e.id BETWEEN 12 AND 14 AND e.folder_id IS NULL)"
		if err = db.QueryRow(original).Scan(&n); err != nil || n != 5 {
			t.Fatal(n, err)
		}
		tx, err = db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c = &counting{Runner: tx}
		got, _ = json.Marshal(success(t, api.ExecuteOn(ctx, c, swap, "", swapVars([]any{14, 13}, []any{11, 10}))))
		if string(got) != `{"folders":[{"entries":[{"id":"13"},{"id":"14"}],"name":"swapped"}]}` || c.queries.Load()+c.execs.Load() != 6 {
			t.Fatal(string(got), c.queries.Load(), c.execs.Load())
		}
		if err = tx.QueryRow("SELECT count(*) FROM entries e LEFT JOIN folders f ON f.id=e.folder_id WHERE (e.id IN(13,14) AND f.name='swapped') OR (e.id IN(10,11) AND e.folder_id IS NULL)").Scan(&n); err != nil || n != 4 {
			t.Fatal(n, err)
		}
		if err = tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		// Two competing moves must not both consume the same original assignment.
		const move = `mutation Move($old:ID!,$name:String!){folders(insert:{name:$name},attach:{entries:{ids:[10,11],expected:{folderId:{eq:$old}}}}){id}}`
		start := make(chan struct{})
		var wg sync.WaitGroup
		var wins [2]bool
		for i := range wins {
			wg.Go(func() {
				<-start
				res := api.Execute(ctx, move, "", map[string]any{"old": id, "name": fmt.Sprintf("choice-%d", i)})
				wins[i] = len(res.Errors) == 0
			})
		}
		close(start)
		wg.Wait()
		if wins[0] == wins[1] {
			t.Fatal(wins)
		}
		var name string
		if err = db.QueryRow("SELECT f.name,count(e.id) FROM folders f LEFT JOIN entries e ON e.folder_id=f.id WHERE f.name<>'new' GROUP BY f.name").Scan(&name, &n); err != nil || n != 2 || name != fmt.Sprintf("choice-%d", slices.Index(wins[:], true)) {
			t.Fatal(wins, name, n, err)
		}
		if err = db.QueryRow("SELECT count(*) FROM folders").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}

	})
}

func TestWriteOnly(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE reports(id "+generatedKeyType(d)+",tenant_id VARCHAR(8),title VARCHAR(32) NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE reports") })
		reads := 0
		api := setup(t, db, d, &engine.Config{Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			switch a.Action {
			case "create", "update", "delete":
				return engine.Grant{Tenant: "A"}, nil
			}
			reads++
			return engine.Grant{}, errors.New("no read")
		}})
		ctx := t.Context()
		for _, doc := range []string{`{reports{id}}`, `mutation{reports(insert:{title:"rollback"}){id}}`, `mutation{reports(insert:{title:"rollback"},returnRows:false,orderBy:{id:asc}){title}}`, `mutation{reports(insert:{title:"rollback"},returnRows:false) {id} b:reports(insert:{title:"denied"}){id}}`} {
			if res := api.Execute(ctx, doc, "", nil); len(res.Errors) == 0 {
				t.Fatal(doc, res)
			}
		}
		reads = 0
		count := &counting{Runner: db}
		check := func(doc string, queries int32) {
			t.Helper()
			before, execs := count.queries.Load(), count.execs.Load()
			data, _ := json.Marshal(success(t, api.ExecuteOn(ctx, count, doc, "", nil)))
			if string(data) != `{"reports":[]}` || reads != 0 || count.queries.Load() != before+queries || count.execs.Load() != execs+1 {
				t.Fatal(doc, string(data), reads, count.queries.Load()-before, count.execs.Load()-execs)
			}
		}
		check(`mutation{reports(insert:[{title:"one"},{title:"two"}],returnRows:false){__typename}}`, 0)
		var id, n int
		if err := db.QueryRow("SELECT min(id),count(*) FROM reports").Scan(&id, &n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		exec(t, db, "INSERT INTO reports(tenant_id,title) VALUES('B','other')")
		check(`mutation{reports(where:{id:{gt:0}},update:{title:"edited"},returnRows:false){id title}}`, 0)
		check(fmt.Sprintf(`mutation{reports(changes:[{id:%d,patch:{title:"batch"}}],returnRows:false){title}}`, id), 1)
		if err := db.QueryRow("SELECT count(*) FROM reports WHERE tenant_id='A' AND title IN ('batch','edited')").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		check(`mutation{reports(where:{id:{gt:0}},delete:true,returnRows:false){id}}`, 0)
		if err := db.QueryRow("SELECT count(*) FROM reports WHERE tenant_id='B' AND title='other'").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		if err := db.QueryRow("SELECT count(*) FROM reports").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	})
}

func TestWriteOnlyDefaults(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE tickets(id "+generatedKeyType(d)+", label VARCHAR(10) NOT NULL DEFAULT 'new')")
		t.Cleanup(func() { exec(t, db, "DROP TABLE tickets") })
		api := setup(t, db, d, &engine.Config{Policy: policy})
		count := &counting{Runner: db}
		data := success(t, api.ExecuteOn(context.WithValue(t.Context(), identity{}, "A"), count, `mutation{tickets(insert:[{},{}],returnRows:false){id}}`, "", nil))
		var n int
		if err := db.QueryRow("SELECT count(*) FROM tickets WHERE label='new'").Scan(&n); err != nil || n != 2 || len(data["tickets"].([]any)) != 0 || count.queries.Load() != 0 || count.execs.Load() != 2 {
			t.Fatal(err, n, data, count.queries.Load(), count.execs.Load())
		}
	})
}

type invalidStory struct{}

func (my invalidStory) Error() string              { return "invalid story" }
func (my invalidStory) Extensions() map[string]any { return map[string]any{"code": "INVALID_STORY"} }

func TestInsertInputPath(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE writers(id INTEGER PRIMARY KEY,name VARCHAR(32) NOT NULL CHECK (name<>''))")
		defer exec(t, db, "DROP TABLE writers")
		exec(t, db, "CREATE TABLE stories(id INTEGER PRIMARY KEY,owner_id INTEGER,editor_id INTEGER,title VARCHAR(32) NOT NULL CHECK (title<>''),FOREIGN KEY(owner_id) REFERENCES writers(id),FOREIGN KEY(editor_id) REFERENCES writers(id))")
		defer exec(t, db, "DROP TABLE stories")
		exec(t, db, "INSERT INTO writers VALUES(1,'original')")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		validate := func(s *engine.Schema) error {
			return s.OnWrite("stories", "Reject invalid titles.", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
				if title, _ := in.Value("title"); title == "invalid" {
					return invalidStory{}
				}
				return nil
			}})
		}
		api := setup(t, db, d, &engine.Config{Policy: policy, Extensions: []engine.Extension{validate}})
		check := func(doc string, path string) {
			t.Helper()
			res := api.Execute(ctx, doc, "", nil)
			if len(res.Errors) != 1 {
				t.Fatal(res)
			}
			issue := res.Errors[0]
			actual, _ := json.Marshal(issue.Extensions["inputPath"])
			if string(actual) != path || fmt.Sprint(issue.Path) != "[result]" {
				t.Fatal(issue, issue.Path, issue.Extensions)
			}
			if strings.Contains(doc, "invalid") && (issue.Extensions["code"] != "INVALID_STORY" || !errors.Is(issue.Cause(), invalidStory{})) {
				t.Fatal(issue, issue.Extensions)
			}
			var n int
			if err := db.QueryRow("SELECT (SELECT count(*) FROM writers)+(SELECT count(*) FROM stories)").Scan(&n); err != nil || n != 1 {
				t.Fatal(err, n)
			}
		}
		check(`mutation{result:writers(insert:[{id:2,name:"a"},{id:3,name:"b",storiesByOwner:[{id:1,title:"ok"},{id:2,title:"bad",editor:{}}]}]){id}}`, `["insert",1,"storiesByOwner",1,"editor"]`)
		check(`mutation{result:stories(insert:[{id:1,title:"a",owner:{connect:1}},{id:2,title:"b",owner:{connect:99}}]){id}}`, "null")
		check(`mutation{result:writers(insert:[{id:2,name:"a",storiesByOwner:[{id:1,title:"first"}]},{id:3,name:"b"},{id:4,name:"c",storiesByOwner:[{id:2,title:"valid"},{id:3,title:"invalid"}]}]){id}}`, `["insert",2,"storiesByOwner",1]`)
		check(`mutation{result:stories(insert:[{id:1,title:"a",owner:{connect:1}},{id:2,title:"b",owner:{insert:{id:2,name:"",storiesByEditor:[{id:3,title:"x"}]}}}]){id}}`, `["insert",1,"owner","insert"]`)
		check(`mutation{result:writers(insert:{id:2,name:"a",storiesByEditor:[{id:1,title:"first"},{id:2,title:""}]}){id}}`, "null")
		check(`mutation{result:stories(insert:{id:1,title:"a",owner:{insert:{id:2,name:"b"},expected:{name:{eq:"b"}}}}){id}}`, `["insert",0,"owner"]`)
		check(`mutation{result:stories(insert:{id:1,title:"a",owner:{connect:1,expected:{}}}){id}}`, `["insert",0,"owner"]`)
		const guarded = `mutation{result:stories(insert:[{id:1,title:"a",owner:{connect:1,expected:{name:{eq:"original"}}}},{id:2,title:"b",owner:{connect:1,expected:{name:{eq:"stale"}}}}],returnRows:false){id}}`
		check(guarded, "null")
		check(strings.Replace(guarded, `owner:{connect:1,expected:{name:{eq:"original"}}}`, `owner:{insert:{id:2,name:"temporary"}}`, 1), "null")
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		count := &counting{Runner: tx}
		result := success(t, api.ExecuteOn(ctx, count, strings.Replace(guarded, "stale", "original", 1), "", nil))
		var linked int
		if err := tx.QueryRow("SELECT count(*) FROM stories WHERE owner_id=1 AND id IN (1,2)").Scan(&linked); err != nil || linked != 2 || count.queries.Load() != 1 || count.execs.Load() != 1 || len(result["result"].([]any)) != 0 {
			t.Fatal(err, linked, count.queries.Load(), count.execs.Load(), result)
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		const doc = `mutation{writers(insert:{id:2,name:"b",storiesByOwner:[{id:3,title:"A",editor:{connect:1}}],storiesByEditor:[{id:4,title:"B",owner:{connect:1}}]}){storiesByOwner{title} storiesByEditor{title}}}`
		got, _ := json.Marshal(success(t, api.Execute(ctx, doc, "", nil)))
		if string(got) != `{"writers":[{"storiesByEditor":[{"title":"B"}],"storiesByOwner":[{"title":"A"}]}]}` {
			t.Fatal(string(got))
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM stories WHERE (title='A' AND owner_id=2 AND editor_id=1) OR (title='B' AND editor_id=2 AND owner_id=1)").Scan(&n); err != nil || n != 2 {
			t.Fatal(err, n)
		}
	})
}

func TestNestedRelatedUpdate(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, tc := range []struct{ table, extra, seed string }{
			{"folders", "", "(1,'A','root'),(2,'A','other')"},
			{"writers", "", "(1,'A','first'),(2,'A','second')"},
			{"entries", ",folder_id INTEGER,writer_id INTEGER,FOREIGN KEY(folder_id) REFERENCES folders(id),FOREIGN KEY(writer_id) REFERENCES writers(id)", "(1,'A','item',1,1),(2,'A','item',1,2),(3,'B','item',1,1),(4,'A','item',2,1)"},
			{"notes", ",entry_id INTEGER,FOREIGN KEY(entry_id) REFERENCES entries(id)", "(1,'A','before',1),(2,'A','before',2),(3,'B','before',1),(4,'A','before',3),(5,'A','skip',2),(6,'A','before',4)"},
		} {
			exec(t, db, "CREATE TABLE "+tc.table+"(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(24) CHECK(name<>'bad')"+tc.extra+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+tc.table) })
			exec(t, db, "INSERT INTO "+tc.table+" VALUES"+tc.seed)
		}
		type deny struct{}
		api := setup(t, db, d, &engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if key, _ := ctx.Value(deny{}).(string); key == a.PublicName+"."+a.Action || key == "link" && a.PublicName == "entries" && slices.Contains(a.Reads, "writer_id") {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation{folders(where:{id:{eq:1},name:{eq:"root"}},expectedCount:1,update:{name:"edited"},related:{entries:{
    expectedCount:2,where:{name:{eq:"item"}},update:{name:"middle"},related:{
     notes:{expectedCount:2,where:{and:[{or:[{id:{eq:1}},{id:{gte:2,lte:6}}]},{not:{name:{eq:"skip"}}}]},update:{name:"deep"}}
     writer:{update:{name:"author"}}
    }
  }}){id entries(orderBy:{id:asc}){name writer{name} notes(orderBy:{id:asc}){name}}}}`
		verify := func(want int) {
			t.Helper()
			var n int
			const query = "SELECT (SELECT count(*) FROM folders WHERE name='edited')+(SELECT count(*) FROM entries WHERE name='middle')+(SELECT count(*) FROM notes WHERE name='deep')+(SELECT count(*) FROM writers WHERE name='author')"
			if err := db.QueryRow(query).Scan(&n); err != nil || n != want {
				t.Fatal(n, want, err)
			}
		}
		for _, key := range []string{"notes.update", "notes.list", "link", "writers.update"} {
			res := api.Execute(context.WithValue(ctx, deny{}, key), doc, "", nil)
			if len(res.Errors) != 1 || res.Errors[0].Message != "access denied" {
				t.Fatal(key, res.Errors)
			}
			verify(0)
		}
		conflict := strings.Replace(doc, `notes:{expectedCount:2`, "notes:{expectedCount:3", 1)
		if res := api.Execute(ctx, conflict, "", nil); len(res.Errors) != 1 || fmt.Sprint(res.Errors[0].Extensions["inputPath"]) != "[related entries related notes]" {
			t.Fatal(res.Errors, res.Data)
		}
		verify(0)
		for _, bad := range []string{
			strings.Replace(doc, `name:{eq:"root"}`, `name:{eq:"changed"}`, 1),
			strings.Replace(doc, `id:{eq:1},name:{eq:"root"}`, `id:{gte:1}`, 1),
			strings.Replace(doc, `expectedCount:1,`, "", 1),
			strings.Replace(doc, `expectedCount:1`, "expectedCount:2", 1),
			strings.Replace(doc, `expectedCount:2`, "expectedCount:0", 1),
			strings.Replace(doc, `expectedCount:2`, "expectedCount:null", 1),
			strings.NewReplacer("mutation{", "mutation($n:Int){", "expectedCount:2", "expectedCount:$n").Replace(doc),
			strings.Replace(doc, `expectedCount:2`, "expectedCount:1", 1),
			strings.Replace(doc, `notes:{expectedCount:2`, "notes:{expectedCount:201", 1),
			strings.Replace(doc, `not:{name:{eq:"skip"}}`, `id:{eq:1}`, 1),
			strings.Replace(doc, `"edited"`, `"bad"`, 1),
			strings.Replace(doc, `"middle"`, `"bad"`, 1),
			strings.Replace(doc, `name:"middle"`, `writer:{connect:1}`, 1),
			strings.Replace(doc, `name:"deep"`, `entry:{connect:2}`, 1),
			strings.Replace(doc, `writer:{update:{name:"author"}}`, `folder:{update:{name:"cycle"}}`, 1),
			strings.Replace(doc, `writer:{update:{name:"author"}}`, `writer:{update:{name:"author"},related:{}}`, 1),
			strings.Replace(doc, `not:{name:{eq:"skip"}}`, `id:{eq:4}`, 1),
		} {
			if res := api.Execute(ctx, bad, "", nil); len(res.Errors) == 0 {
				t.Fatal(bad, res.Data)
			}
			verify(0)
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, c, doc, "", nil)))
		if string(got) != `{"folders":[{"entries":[{"name":"middle","notes":[{"name":"deep"}],"writer":{"name":"author"}},{"name":"middle","notes":[{"name":"deep"},{"name":"skip"}],"writer":{"name":"author"}}],"id":"1"}]}` || c.queries.Load() != 5 || c.execs.Load() != 4 {
			t.Fatal(string(got), c.queries.Load(), c.execs.Load())
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		verify(7)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM notes WHERE name='deep' AND id IN (1,2)").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}

func TestRelatedDepth(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,name VARCHAR(12),parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES nodes(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE nodes") })
		exec(t, db, "INSERT INTO nodes VALUES(1,'old',NULL)")
		for i := 2; i <= 10; i++ {
			exec(t, db, fmt.Sprintf("INSERT INTO nodes VALUES(%d,'old',%d)", i, i-1))
		}
		api := setup(t, db, d, &engine.Config{Policy: policy})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation Tree($links:NodesRelatedUpdates!){nodes(id:1,update:{name:"new"},related:$links){id}}`
		type row = map[string]any
		links := row{}
		args := row{"links": links}
		for depth := 1; depth <= 9; depth++ {
			edge := row{"update": row{"name": "new"}, "where": row{"id": row{"gt": 1}}}
			links["nodes"] = edge
			if depth >= 8 {
				c := &counting{Runner: db}
				if depth == 9 {
					r := api.ExecuteOn(ctx, c, doc, "", args)
					if len(r.Errors) != 1 || r.Errors[0].Message != "related update depth exceeds 8" || c.execs.Load()+c.queries.Load() != 0 {
						t.Fatal(r.Errors, c.queries.Load(), c.execs.Load())
					}
					break
				}
				success(t, api.Execute(ctx, doc, "", args))
			}
			links = row{}
			edge["related"] = links
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM nodes WHERE name='new' AND id<=9 OR name='old' AND id=10").Scan(&n); err != nil || n != 10 {
			t.Fatal(n, err)
		}
	})
}

const treeEdit = `mutation{nodes(id:1,update:{name:"root"},returnRows:false,related:{
 nodes:{where:{name:{eq:"old"}},update:{name:"middle"},related:{
  nodes:{where:{name:{eq:"old"}},update:{name:"leaf"}}
 }}
}){id}}`

func relatedTree(t testing.TB, db *sql.DB, d catalog.Dialect, count int, extensions ...engine.Extension) *engine.Engine {
	t.Helper()
	exec(t, db, "CREATE TABLE nodes(id INTEGER PRIMARY KEY,name VARCHAR(12),parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES nodes(id))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE nodes") })
	exec(t, db, "CREATE INDEX tree_parent ON nodes(parent_id)")
	exec(t, db, "INSERT INTO nodes VALUES(1,'old',NULL)")
	rows := make([]string, count)
	for level := range 2 {
		for i := range count {
			parent := 1
			if level == 1 {
				parent = i + 2
			}
			rows[i] = fmt.Sprintf("(%d,'old',%d)", 2+level*count+i, parent)
		}
		exec(t, db, "INSERT INTO nodes VALUES"+strings.Join(rows, ","))
	}
	return setup(t, db, d, &engine.Config{Policy: policy, Extensions: extensions})
}

// A form checks each selected key, its previous owner and the edited value.
func checkedTree(count int, individual bool) map[string]any {
	type row = map[string]any
	links := row{}
	args := row{"links": links}
	for level, name := range []string{"middle", "leaf"} {
		items := make([]any, count)
		for i := range count {
			parent := 1
			if level == 1 {
				parent = i + 2
			}
			id := fmt.Sprint(2 + level*count + i)
			old := row{"parentId": row{"eq": fmt.Sprint(parent)}, "name": row{"eq": "old"}}
			if individual {
				items[i] = row{"id": id, "expected": old, "patch": row{"name": name}}
			} else {
				old["id"] = row{"eq": id}
				items[i] = old
			}
		}
		edge := row{}
		if individual {
			edge["changes"] = items
		} else {
			edge["expectedCount"], edge["where"], edge["update"] = count, row{"or": items}, row{"name": name}
		}
		links["nodes"] = edge
		if level == 0 {
			links = row{}
			edge["related"] = links
		}
	}
	return args
}

const checkedEdit = `mutation Changes($links:NodesRelatedUpdates!){
    nodes(where:{id:{eq:1},name:{eq:"old"}},expectedCount:1,update:{name:"root"},returnRows:false,related:$links){id}
}`

const treeNames = "CASE WHEN id=1 THEN 'root' WHEN parent_id=1 THEN 'middle' ELSE 'leaf' END"

func checkTreeNames(t testing.TB, db *sql.DB, n int, want string) {
	t.Helper()
	var count int
	if err := db.QueryRow("SELECT count(*) FROM nodes WHERE name=" + want).Scan(&count); err != nil || count != 2*n+1 {
		t.Fatal(err, count, n)
	}
}

func TestNestedRelatedLimit(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		api := relatedTree(t, db, d, 200)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		exec(t, db, "INSERT INTO nodes VALUES(402,'old',2)")
		if r := api.Execute(ctx, treeEdit, "", nil); len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "1 to 200") {
			t.Fatal(r)
		}
		var n int
		if err := db.QueryRow("SELECT count(*) FROM nodes WHERE name='old'").Scan(&n); err != nil || n != 402 {
			t.Fatal(n, err)
		}
		exec(t, db, "DELETE FROM nodes WHERE id=402")
		args := checkedTree(200, false)
		first := args["links"].(map[string]any)["nodes"].(map[string]any)
		first["expectedCount"] = nil
		if r := api.Execute(ctx, checkedEdit, "", args); len(r.Errors) == 0 {
			t.Fatal("accepted null count", r.Data)
		}
		first["expectedCount"] = 200
		for _, args := range []map[string]any{args, checkedTree(200, true)} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			c := &counting{Runner: tx}
			data := success(t, api.ExecuteOn(ctx, c, checkedEdit, "", args))
			if len(data["nodes"].([]any)) != 0 || c.queries.Load() != 3 || c.execs.Load() != 3 {
				t.Fatal(data, c.queries.Load(), c.execs.Load())
			}
			if err := tx.QueryRow("SELECT count(*) FROM nodes WHERE name=" + treeNames).Scan(&n); err != nil || n != 401 {
				t.Fatal(n, err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestNestedRelatedCommit(t *testing.T) {
	for _, n := range []int{1, 50, 200} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
				// A cancelled transaction may discard the connection and its in-memory database.
				if _, ok := d.(sqlite.Dialect); ok {
					db = sqliteDB(t)
				}
				ctx := context.WithValue(t.Context(), identity{}, "A")
				interrupted, cancel := context.WithCancel(ctx)
				defer cancel()
				var checked, notified int
				api := relatedTree(t, db, d, n, func(s *engine.Schema) error {
					return s.OnWrite("nodes", "Notify after the entire tree commits.", engine.WriteHooks{ValidateRows: func(ctx context.Context, _ engine.Runner, ids []any) error {
						checked++
						if len(ids) != 2*n+1 {
							t.Fatal(ids)
						}
						if err := engine.AfterCommit(ctx, func() { notified++ }); err != nil {
							return err
						}
						if checked == 1 {
							cancel()
						}
						return nil
					}})
				})
				verify := func(want string, checks, events int) {
					t.Helper()
					checkTreeNames(t, db, n, want)
					if checked != checks || notified != events {
						t.Fatal(checked, notified)
					}
				}
				args := checkedTree(n, true)
				last := 2*n + 1
				exec(t, db, fmt.Sprintf("UPDATE nodes SET name='changed' WHERE id=%d", last))
				r := api.Execute(ctx, checkedEdit, "", args)
				if r.Data != nil || len(r.Errors) != 1 || fmt.Sprint(r.Errors[0].Extensions["inputPath"]) != fmt.Sprintf("[related nodes related nodes changes %d expected]", n-1) {
					t.Fatal(r)
				}
				verify(fmt.Sprintf("CASE WHEN id=%d THEN 'changed' ELSE 'old' END", last), 0, 0)
				exec(t, db, fmt.Sprintf("UPDATE nodes SET name='old' WHERE id=%d", last))
				if r := api.Execute(interrupted, checkedEdit, "", args); r.Data != nil || len(r.Errors) != 1 || interrupted.Err() != context.Canceled {
					t.Fatal(r)
				}
				verify("'old'", 1, 0)
				data := success(t, api.Execute(ctx, checkedEdit, "", args))
				if len(data["nodes"].([]any)) != 0 {
					t.Fatal(data)
				}
				verify(treeNames, 2, 1)
			})
		})
	}
}

func BenchmarkNestedRelated(b *testing.B) {
	benchmarkTree(b, treeEdit, false)
}

func BenchmarkCheckedRelated(b *testing.B) {
	benchmarkTree(b, checkedEdit, false)
}

func BenchmarkIndividualRelated(b *testing.B) {
	benchmarkTree(b, checkedEdit, true)
}

func benchmarkTree(b *testing.B, doc string, individual bool) {
	for _, n := range []int{1, 50, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			db := sqliteDB(b)
			api := relatedTree(b, db, sqlite.Dialect{}, n)
			var args map[string]any
			if doc == checkedEdit {
				args = checkedTree(n, individual)
			}
			ctx := context.WithValue(b.Context(), identity{}, "A")
			b.ReportAllocs()
			for b.Loop() {
				tx, err := db.BeginTx(ctx, nil)
				if err != nil {
					b.Fatal(err)
				}
				c := &counting{Runner: tx}
				r := api.ExecuteOn(ctx, c, doc, "", args)
				if err := tx.Rollback(); err != nil {
					b.Fatal(err)
				}
				if len(r.Errors) > 0 || c.queries.Load() != 3 || c.execs.Load() != 3 {
					b.Fatal(r.Errors, c.queries.Load(), c.execs.Load())
				}
			}
			checkTreeNames(b, db, n, "'old'")
			data := success(b, api.Execute(ctx, doc, "", args))
			if len(data["nodes"].([]any)) != 0 {
				b.Fatal(data)
			}
			checkTreeNames(b, db, n, treeNames)
			b.ReportMetric(6, "SQL/op")
		})
	}
}

func TestRelatedChanges(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		api := relatedTree(t, db, d, 3, func(s *engine.Schema) error {
			return s.OnWrite("nodes", "Reject invalid names.", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
				if name, _ := in.Value("name"); name == "bad" {
					return errors.New("invalid name")
				}
				return nil
			}})
		})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation{nodes(id:1,update:{name:"root"},returnRows:false,related:{nodes:{
    changes:[{id:3,patch:{name:"three"},expected:{name:{eq:"old"}}},{id:2,patch:{name:"two"},expected:{name:{eq:"old"}}}]
    related:{nodes:{changes:[
     {id:5,patch:{name:"five"},expected:{parentId:{eq:2}}},
     {id:6,patch:{name:"six"},expected:{parentId:{eq:3}}}
    ]}}
  }}){id}}`
		// Explicit null means no per-row guard, as for a root batch.
		for _, q := range []string{
			`mutation{nodes(changes:{id:2,patch:{name:"two"},expected:null}){id}}`,
			`mutation{nodes(id:1,update:{name:"root"},related:{nodes:{changes:[{id:2,patch:{name:"two"},expected:null}]}}){id}}`,
		} {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			success(t, api.ExecuteOn(ctx, tx, q, "", nil))
			var name string
			if err := tx.QueryRow("SELECT name FROM nodes WHERE id=2").Scan(&name); err != nil || name != "two" {
				t.Fatal(name, err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct{ part, replacement, path string }{
			{`expected:{parentId:{eq:2}}`, `expected:{}`, "[related nodes related nodes changes 0 expected]"},
			{"id:6", "id:5", "[related nodes related nodes changes 1 id]"},
			{"id:6", "id:7", "[related nodes related nodes changes 1 expected]"},
			{"parentId:{eq:2}", "parentId:{eq:3}", "[related nodes related nodes changes 0 expected]"},
			{"id:3,patch", "id:6,patch", "[related nodes changes 0 expected]"},
			{"name:\"six\"", "parent:{connect:1}", ""},
			{"name:\"two\"", "name:\"bad\"", "[related nodes changes 1 patch]"},
			{"name:\"root\"", "name:\"bad\"", ""},
			{"changes:[", "expectedCount:2,changes:[", ""},
			{"changes:[", "update:{name:\"bad\"},changes:[", ""},
			{"changes:[", "where:{id:{eq:2}},changes:[", ""},
			{"name:\"five\"", "", "[related nodes related nodes changes 0 patch]"},
		} {
			q := strings.Replace(doc, tc.part, tc.replacement, 1)
			res := api.Execute(ctx, q, "", nil)
			if len(res.Errors) != 1 || tc.path != "" && fmt.Sprint(res.Errors[0].Extensions["inputPath"]) != tc.path {
				t.Fatalf("%s: %+v", q, res)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM nodes WHERE name='old'").Scan(&n); err != nil || n != 7 {
				t.Fatal(tc, n, err)
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		success(t, api.ExecuteOn(ctx, c, doc, "", nil))
		var n int
		if err := tx.QueryRow("SELECT count(*) FROM nodes WHERE name=CASE id WHEN 1 THEN 'root' WHEN 2 THEN 'two' WHEN 3 THEN 'three' WHEN 5 THEN 'five' WHEN 6 THEN 'six' ELSE 'old' END").Scan(&n); err != nil || n != 7 || c.queries.Load() != 3 || c.execs.Load() != 3 {
			t.Fatal(n, err, c.queries.Load(), c.execs.Load())
		}
	})
}

func TestValidateRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := generatedKeyType(d)
		exec(t, db, "CREATE TABLE folders(id "+key+",tenant_id text,name text NOT NULL)")
		defer exec(t, db, "DROP TABLE folders")
		exec(t, db, "CREATE TABLE entries(id "+key+",tenant_id text,folder_id INTEGER NOT NULL,title text NOT NULL,FOREIGN KEY(folder_id) REFERENCES folders(id))")
		defer exec(t, db, "DROP TABLE entries")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		var checked [][]any
		register := func(s *engine.Schema) error {
			return s.OnWrite("entries", "Titles must be distinct per folder.", engine.WriteHooks{ValidateRows: func(ctx context.Context, r engine.Runner, ids []any) error {
				checked = append(checked, slices.Clone(ids))
				rows, err := r.QueryContext(ctx, "SELECT 1 FROM entries WHERE tenant_id="+d.Bind(1)+" GROUP BY folder_id,title HAVING count(*)>1", ctx.Value(identity{}))
				if err != nil {
					return err
				}
				defer rows.Close()
				if rows.Next() {
					return errors.New("duplicate title")
				}
				return rows.Err()
			}})
		}
		cfg := engine.Config{Policy: policy, Extensions: []engine.Extension{register}}
		api := setup(t, db, d, &cfg)
		cfg.Extensions = append(cfg.Extensions, register)
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("accepted duplicate check")
		}
		success(t, api.Execute(ctx, `mutation{folders(insert:{name:"work",entries:[{title:"one"},{title:"two"}]},returnRows:false){id}}`, "", nil))
		if fmt.Sprint(checked) != "[[1 2]]" {
			t.Fatal(checked)
		}
		checked = nil
		success(t, api.Execute(ctx, `mutation{a:entries(id:1,update:{title:"two"}){id} b:entries(id:2,update:{title:"one"},returnRows:false){id}}`, "", nil))
		if fmt.Sprint(checked) != "[[1 2]]" {
			t.Fatal(checked)
		}
		for _, doc := range []string{
			`mutation{entries(changes:[{id:2,patch:{title:"two"}}]){id}}`,
			`mutation{entries(insert:{folder:{connect:1},title:"one"},returnRows:false){id}}`,
			`mutation{folders(id:1,update:{name:"changed"},related:{entries:{changes:[{id:1,patch:{title:"one"}}]}}){id}}`,
			`mutation{entries(where:{id:{gt:0}},update:{title:"same"},returnRows:false){id}}`,
		} {
			checked = nil
			res := api.Execute(ctx, doc, "", nil)
			if len(res.Errors) != 1 || res.Errors[0].Message != "duplicate title" || res.Data != nil || len(checked) != 1 {
				t.Fatal(doc, res, checked)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM entries e JOIN folders f ON f.id=e.folder_id WHERE f.name='work' AND ((e.id=1 AND e.title='two') OR (e.id=2 AND e.title='one'))").Scan(&n); err != nil || n != 2 {
				t.Fatal(err, n)
			}
		}
		checked = nil
		success(t, api.Execute(ctx, `mutation{entries(id:8,update:{title:"other"}){id}}`, "", nil))
		if checked != nil {
			t.Fatal(checked)
		}
	})
}

func TestGuardedIntermediateRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := context.WithValue(t.Context(), identity{}, "A")
		var written []any
		api := relatedTree(t, db, d, 2, func(s *engine.Schema) error {
			if err := s.OnWrite("nodes", "Reject invalid names.", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
				if v, ok := in.Value("name"); !ok || v == "bad" {
					return errors.New("invalid name")
				}
				return nil
			}}); err != nil {
				return err
			}
			return s.OnWrite("nodes", "Only written keys.", engine.WriteHooks{ValidateRows: func(_ context.Context, _ engine.Runner, ids []any) error { written = slices.Clone(ids); return nil }})
		})
		const doc = `mutation{nodes(id:1,update:{name:"root"},returnRows:false,related:{nodes:{
    changes:[{id:3,patch:{},expected:{parentId:{eq:1}}},{id:2,patch:{name:"two"},expected:{name:{eq:"old"}}}]
    related:{nodes:{changes:[{id:5,patch:{name:"child"},expected:{parentId:{eq:3}}}]}}
  }}){id}}`
		for _, tc := range []struct{ from, to, path string }{
			{"name:\"two\"", "name:\"bad\"", "[related nodes changes 1 patch]"},
			{"parentId:{eq:1}", "parentId:{eq:2}", "[related nodes changes 0 expected]"},
			{"expected:{parentId:{eq:1}}", "expected:null", "[related nodes changes 0 patch]"},
			{"expected:{parentId:{eq:1}}", "expected:{}", "[related nodes changes 0 expected]"},
			{"id:3,patch", "id:4,patch", "[related nodes changes 0 expected]"},
			{"name:\"child\"", "", "[related nodes related nodes changes 0 patch]"},
		} {
			result := api.Execute(ctx, strings.Replace(doc, tc.from, tc.to, 1), "", nil)
			if len(result.Errors) != 1 || fmt.Sprint(result.Errors[0].Extensions["inputPath"]) != tc.path || written != nil {
				t.Fatal(tc, result, written)
			}
			var n int
			if err := db.QueryRow("SELECT count(*) FROM nodes WHERE name='old'").Scan(&n); err != nil || n != 5 {
				t.Fatal(err, n)
			}
		}
		for _, mixed := range []bool{false, true} {
			input, want, keys, updates := doc, "two", "[5 2 1]", int32(3)
			if !mixed {
				input = strings.Replace(doc, `name:"two"`, "", 1)
				want, keys, updates = "old", "[5 1]", 2
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			c := &counting{Runner: tx}
			success(t, api.ExecuteOn(ctx, c, input, "", nil))
			var n int
			if err := tx.QueryRow("SELECT count(*) FROM nodes WHERE name=CASE id WHEN 1 THEN 'root' WHEN 2 THEN "+d.Bind(1)+" WHEN 5 THEN 'child' ELSE 'old' END", want).Scan(&n); err != nil || n != 5 || fmt.Sprint(written) != keys || c.queries.Load() != 3 || c.execs.Load() != updates {
				t.Fatal(err, n, written, c.queries.Load(), c.execs.Load())
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
		}
	})
}

func TestAfterInsert(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE folders(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(40))")
		defer exec(t, db, "DROP TABLE folders")
		exec(t, db, "CREATE TABLE entries(id "+generatedKeyType(d)+",tenant_id VARCHAR(8),folder_id INTEGER,title VARCHAR(40),FOREIGN KEY(folder_id) REFERENCES folders(id))")
		defer exec(t, db, "DROP TABLE entries")
		exec(t, db, "CREATE TABLE deliveries(entry_id INTEGER PRIMARY KEY)")
		defer exec(t, db, "DROP TABLE deliveries")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		var batches []int
		var entries *engine.Table
		const desc = "Record newly inserted keys."
		register := func(s *engine.Schema) error {
			entries = s.Table("entries")
			return s.OnWrite("entries", desc, engine.WriteHooks{AfterInsert: func(ctx context.Context, r engine.Runner, ids []any) error {
				batches = append(batches, len(ids))
				res, err := r.ExecContext(ctx, "INSERT INTO deliveries SELECT id FROM entries WHERE tenant_id="+d.Bind(1)+" AND id IN "+catalog.BindRows(d, 1, len(ids), 1), append([]any{ctx.Value(identity{})}, ids...)...)
				if err != nil {
					return err
				}
				if n, err := res.RowsAffected(); err != nil || int(n) != len(ids) {
					return errors.New("missing rows")
				}
				if fmt.Sprint(ids) == "[91]" {
					return errors.New("private failure")
				}
				return nil
			}})
		}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if ctx.Value(identity{}) == "limited" {
				g := engine.Grant{Tenant: "A"}
				if a.Action == "list" {
					g.Match = map[string]any{"folder_id": 1}
				} else if a.Action == "get" {
					g.Match = map[string]any{"title": "one"}
				}
				return g, nil
			}
			return policy(ctx, a)
		}, Extensions: []engine.Extension{register}}
		api := setup(t, db, d, &cfg)
		run := func(q string) { t.Helper(); success(t, api.Execute(ctx, "mutation{"+q+"}", "", nil)) }
		run(`folders(insert:{id:1,name:"work",entries:[{title:"one"},{title:"two"}]},returnRows:false){id}`)
		run(`entries(upsert:{id:80,title:"one"},returnRows:false){id}`)
		run(`entries(upsert:{id:80,title:"changed"}){id}`)
		run(`entries(insert:{id:80,title:"skipped"},onConflict:get){id}`)
		run(`entries(insert:[{id:81,title:"one"},{id:82,folder:{connect:1},title:"two"}],returnRows:false){id}`)
		if !slices.Equal(batches, []int{2, 1, 2}) {
			t.Fatal(batches)
		}
		for _, q := range []string{
			`mutation{entries(insert:{id:91,title:"reject"}){id}}`,
			`mutation{a:entries(insert:{id:90,title:"undo"}){id} b:entries(insert:{id:80,title:"duplicate"}){id}}`,
		} {
			res := api.Execute(ctx, q, "", nil)
			if res.Data != nil || len(res.Errors) != 1 || res.Errors[0].Message != "operation failed" {
				t.Fatal(q, res)
			}
		}
		var count, deliveries, matched int
		if err := db.QueryRow("SELECT (SELECT count(*) FROM entries),(SELECT count(*) FROM deliveries),count(*) FROM entries e JOIN deliveries d ON d.entry_id=e.id WHERE e.id IN (1,2,80,81,82)").Scan(&count, &deliveries, &matched); err != nil || count != 5 || deliveries != 5 || matched != 5 {
			t.Fatal(count, deliveries, matched, err)
		}
		c := &counting{Runner: db}
		keys := []any{1, 2, 81, 82, 99}
		limited := context.WithValue(ctx, identity{}, "limited")
		viewers := []context.Context{limited, t.Context(), context.WithValue(ctx, identity{}, "B"), ctx, limited}
		got, err := entries.VisibleKeys(ctx, c, keys, viewers, "title")
		if err != nil || len(got) != 5 || fmt.Sprint(got[0]) != "[1]" || len(got[1]) != 0 || len(got[2]) != 0 || len(got[3]) != 4 || fmt.Sprint(got[4]) != "[1]" || c.queries.Load() != 1 {
			t.Fatal(got, err, c.queries.Load())
		}
		if got, err = entries.VisibleKeys(ctx, c, keys, viewers[1:2]); err != nil || len(got[0]) > 0 || c.queries.Load() != 1 {
			t.Fatal(got, err)
		}
		if _, err = entries.VisibleKeys(ctx, c, keys, viewers, "unknown"); err == nil {
			t.Fatal("unknown column")
		}
		if _, err = entries.VisibleKeys(ctx, c, make([]any, 201), viewers); err == nil {
			t.Fatal("unbounded keys")
		}
		raw, err := api.Introspect(ctx)
		if err != nil || !strings.Contains(string(raw), desc) {
			t.Fatal("missing handler description", err)
		}
		cfg.Extensions = append(cfg.Extensions, register)
		if _, err = engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("duplicate handler")
		}
	})
}
