package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
)

func allDatabases(t *testing.T, check func(*testing.T, *sql.DB, catalog.Dialect)) {
	testDatabases(t, check)
	t.Run("extended", func(t *testing.T) {
		db := database(t, extended.Driver, ":memory:")
		db.SetMaxOpenConns(1)
		check(t, db, extended.Dialect{})
	})
}

func testDatabases(t *testing.T, run func(*testing.T, *sql.DB, catalog.Dialect)) {
	for _, tc := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{
		{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("requires disposable database")
			}
			if tc.env == "" {
				dsn = ":memory:"
			}
			db := database(t, tc.driver, dsn)
			if tc.env == "" {
				db.SetMaxOpenConns(1)
			}
			run(t, db, tc.dialect)
		})
	}
}

func TestAdminOperations(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, cols string }{
			{"items", "id INTEGER PRIMARY KEY, tenant_id varchar(16) NOT NULL, title varchar(80), price SMALLINT"},
			{"labels", "id INTEGER PRIMARY KEY, tenant_id varchar(16) NOT NULL"},
			{"item_labels", "item INTEGER NOT NULL, label INTEGER NOT NULL, tenant_id varchar(16) NOT NULL, PRIMARY KEY(item,label,tenant_id)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"("+table.cols+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
		}
		exec(t, db, "INSERT INTO items VALUES (1,'A','x%_!',3),(2,'A','xyz',8),(3,'B','x%_!',4),(4,'A','xt',8)")
		exec(t, db, "INSERT INTO labels VALUES (1,'A'),(2,'A'),(3,'B')")
		exec(t, db, "INSERT INTO item_labels VALUES (1,1,'A')")
		var denyFilter, denyDelete bool
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if denyFilter && slices.Contains(a.Filters, "price") || denyDelete && a.Action == "delete" {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		}, Many: []engine.Many{{Table: "item_labels", From: engine.End{Table: "items", Column: "item"}, To: engine.End{Table: "labels", Column: "label"}, Set: "setItemLabels"}}}
		e := setup(t, db, d, &cfg)
		ctx := t.Context()
		t.Run("membership permissions", func(t *testing.T) {
			var items *engine.Table
			opts := cfg
			opts.Extensions = []engine.Extension{func(s *engine.Schema) error { items = s.Table("items"); return nil }}
			var block string
			opts.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				g := engine.Grant{Tenant: "A"}
				switch {
				case a.Resource == block:
					return g, errors.New("denied")
				case a.Action == "setItemLabels":
					g.Match = map[string]any{"price": 3}
				case a.Action == "list" && slices.Contains(a.Reads, "labels"):
					g.Match = map[string]any{"title": "x%_!"}
				}
				return g, nil
			}
			api := setup(t, db, d, &opts)
			check := func(id int) {
				t.Helper()
				var n, allowed int
				if err := db.QueryRow("SELECT COUNT(*),COUNT(CASE WHEN price=3 AND title='x%_!' THEN 1 END) FROM items WHERE tenant_id='A' AND id="+d.Bind(1), id).Scan(&n, &allowed); err != nil {
					t.Fatal(err)
				}
				counter := &counting{Runner: db}
				rights, err := items.ItemAccess(ctx, counter, id, engine.ItemSelection{Memberships: []string{"labels", "absent"}})
				if err != nil || counter.queries.Load() != 1 || (rights == nil) != (n == 0) {
					t.Fatal(rights, err, counter.queries.Load())
				}
				if rights != nil && slices.Contains(rights.Memberships, "labels") != (allowed == 1 && block == "") {
					t.Fatal(id, block, rights)
				}
			}
			for _, id := range []int{1, 2, 3, 4} {
				check(id)
			}
			for _, block = range []string{"Labels", "ItemLabels"} {
				check(1)
			}
			block = ""
			exec(t, db, "UPDATE items SET title='hidden' WHERE id=1")
			check(1)
			exec(t, db, "UPDATE items SET title='x%_!', price=8 WHERE id=1")
			check(1)
			if r := api.Execute(ctx, `mutation{setItemLabels(changes:[{id:1,ids:[]}])}`, "", nil); len(r.Errors) == 0 {
				t.Fatal("stale grant allowed")
			}
			exec(t, db, "UPDATE items SET price=3 WHERE id=1")
		})
		query := func(doc string) map[string]any { return success(t, e.Execute(ctx, doc, "", nil)) }
		denied := func(doc string) {
			t.Helper()
			if r := e.Execute(ctx, doc, "", nil); len(r.Errors) == 0 {
				t.Fatalf("expected rejection: %+v", r)
			}
		}
		data := query(`{ totals:items(where:{title:{contains:"%_!",startsWith:"x%",endsWith:"_!",iContains:"X%_!",iStartsWith:"X%",iEndsWith:"%_!"},price:{gte:3,lte:4}}){countRows} items(orderBy:{price:desc},offset:1,limit:1){id} summary:items(where:{price:{gte:8}}){count:countRows} }`)
		if data["totals"].([]any)[0].(map[string]any)["countRows"] != "1" || data["items"].([]any)[0].(map[string]any)["id"] != "4" || data["summary"].([]any)[0].(map[string]any)["count"] != "2" {
			t.Fatal(data)
		}
		denied(`{items(after:"1",orderBy:{price:desc}){id}}`)
		denyFilter = true
		denied(`{items(orderBy:{price:desc}){id}}`)
		denied(`{items(where:{price:{gte:1}}){countRows}}`)
		const batch = `changes:[{id:2,patch:{title:"ignored"}},{id:1,patch:{price:12}},{id:4,patch:{price:9}}]`
		const filtered = `mutation{items(where:{price:{lt:4}},` + batch + `){id price}}`
		denied(filtered)
		denied(`mutation{items(changes:[{id:1,expected:{price:{eq:3}},patch:{title:"denied"}}]){id}}`)
		denyFilter = false
		t.Run("expected count", func(t *testing.T) {
			const doc = `mutation($n:Int){items(where:{id:{in:[1,2,3]}},expectedCount:$n,delete:true){id}}`
			for _, args := range []string{"id:1,delete:true", `insert:{id:10,title:"x"}`, batch} {
				denied("mutation{items(expectedCount:1," + args + "){id}}")
			}
			denied(`mutation{a:items(id:1,update:{price:11}){id} b:items(where:{price:{eq:8}},expectedCount:1,update:{price:12}){id}}`)
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			check := func(n int) {
				t.Helper()
				var actual int
				if err := tx.QueryRow("SELECT count(*) FROM items WHERE tenant_id='A' AND price=3").Scan(&actual); err != nil || actual != n {
					t.Fatal(actual, err)
				}
			}
			check(1)
			for _, tc := range []struct {
				args  map[string]any
				reads int32
			}{
				{nil, 0}, {map[string]any{"n": nil}, 0}, {map[string]any{"n": 0}, 0}, {map[string]any{"n": 201}, 0},
				{map[string]any{"n": 1}, 1}, {map[string]any{"n": 3}, 1},
			} {
				c := &counting{Runner: tx}
				res := e.ExecuteOn(ctx, c, doc, "", tc.args)
				if len(res.Errors) != 1 || c.queries.Load() != tc.reads || c.execs.Load() != 0 {
					t.Fatal(tc.args, res.Errors, c.queries.Load(), c.execs.Load())
				}
			}
			for _, op := range []string{`mutation{items(where:{id:{in:[1,2,3]}},expectedCount:2,update:{price:3}){id}}`, doc} {
				c := &counting{Runner: tx}
				result := e.ExecuteOn(ctx, c, op, "", map[string]any{"n": 2})
				if len(success(t, result)["items"].([]any)) != 2 || c.queries.Load() != 2 || c.execs.Load() > 1 {
					t.Fatal(result, c.queries.Load(), c.execs.Load())
				}
				if op != doc {
					check(2)
				}
			}
			var remaining int
			if err := tx.QueryRow("SELECT count(*) FROM items WHERE id in (1,2,3)").Scan(&remaining); err != nil || remaining != 1 {
				t.Fatal(remaining, err)
			}
			check(0)
		})
		t.Run("batch expectations", func(t *testing.T) {
			const doc = `mutation($price:Int!){items(where:{price:{lt:4}},changes:[
				{id:2,expected:{price:{eq:$price}},patch:{title:"skipped"}},
				{id:1,expected:{title:{eq:"x%_!"},price:{eq:3}},patch:{price:12}}
			]){id}}`
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for i, price := range []int{7, 8, 8} {
				c := &counting{Runner: tx}
				r := e.ExecuteOn(ctx, c, doc, "", map[string]any{"price": price})
				if i == 1 {
					if len(success(t, r)["items"].([]any)) != 1 || c.queries.Load() != 2 || c.execs.Load() != 1 {
						t.Fatal(r)
					}
				} else if len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" || c.queries.Load() != 1 || c.execs.Load() != 0 {
					t.Fatalf("conflict %v, reads %d writes %d", r.Errors, c.queries.Load(), c.execs.Load())
				}
			}
			var count int
			if err := tx.QueryRow("SELECT count(*) FROM items WHERE (id=1 AND price=12) OR (id=2 AND title='xyz')").Scan(&count); err != nil || count != 2 {
				t.Fatal(count, err)
			}
		})
		denied(`mutation{items(changes:[{id:1,expected:{},patch:{price:2}}]){id}}`)
		denied(`mutation{a:items(id:1,update:{price:20}){id} b:items(changes:[{id:1,expected:{price:{eq:3}},patch:{price:2}}]){id}}`)
		t.Run("filtered changes", func(t *testing.T) {
			for _, args := range []string{`where:null,` + batch, `where:{},` + batch, `id:1,` + batch, `where:{id:{eq:1}},changes:[{id:1,patch:{price:11}},{id:3,patch:{price:1}}]`} {
				denied("mutation{items(" + args + "){id}}")
			}
			if r := e.Execute(ctx, `mutation($test: ItemsWhere){items(where:$test,`+batch+`){id}}`, "", nil); len(r.Errors) == 0 {
				t.Fatal("missing selector accepted")
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			for i := range 2 {
				c := &counting{Runner: tx}
				rows := success(t, e.ExecuteOn(ctx, c, filtered, "", nil))["items"].([]any)
				if len(rows) != 1-i || c.queries.Load() != int32(2-i) || c.execs.Load() != int32(1-i) {
					t.Fatalf("rows %v reads %d writes %d", rows, c.queries.Load(), c.execs.Load())
				}
				if i == 0 && rows[0].(map[string]any)["id"] != "1" {
					t.Fatal(rows)
				}
			}
			var n int
			if err := tx.QueryRow("SELECT count(*) FROM items WHERE (id=1 AND price=12) OR (id=2 AND title='xyz' AND price=8) OR (id=4 AND price=8) OR (id=3 AND price=4)").Scan(&n); err != nil || n != 4 {
				t.Fatal(n, err)
			}
		})
		t.Run("membership hook", func(t *testing.T) {
			opts := cfg
			opts.Many = slices.Clone(cfg.Many)
			calls := 0
			opts.Many[0].AfterSet = func(ctx context.Context, db engine.Runner, parent engine.Grant, change engine.MembershipChange) error {
				calls++
				if parent.Tenant != "A" || change.ID != "1" || !slices.Equal(change.Before, []string{"1"}) || !slices.Equal(change.After, []string{"1", "2"}) {
					return fmt.Errorf("unexpected membership change %+v", change)
				}
				if _, err := db.ExecContext(ctx, "UPDATE items SET title='hook' WHERE id=1"); err != nil {
					return err
				}
				if calls == 1 {
					return errors.New("private failure")
				}
				return nil
			}
			api := setup(t, db, d, &opts)
			doc := "mutation{setItemLabels(changes:[{id:1,expectedIds:[1],ids:[2,1,2]}])}"
			if r := api.Execute(ctx, doc, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || calls != 1 {
				t.Fatal(r, calls)
			}
			opts.Many[0].Set = ""
			if _, err := engine.New(ctx, db, d, opts); err == nil {
				t.Fatal("hook without membership mutation")
			}
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			check := func(want int) {
				t.Helper()
				var n int
				if err := tx.QueryRow("SELECT (SELECT COUNT(*) FROM items WHERE title='hook') + (SELECT COUNT(*) FROM item_labels WHERE label=2)").Scan(&n); err != nil || n != want {
					t.Fatal(n, err)
				}
			}
			check(0)
			success(t, api.ExecuteOn(ctx, tx, "mutation{setItemLabels(changes:[{id:1,ids:[1,1]}])}", "", nil))
			for _, args := range []string{"expectedIds:[],ids:[]", "ids:[3]"} {
				if r := api.ExecuteOn(ctx, tx, "mutation{setItemLabels(changes:[{id:1,"+args+"}])}", "", nil); len(r.Errors) == 0 {
					t.Fatal(r)
				}
			}
			if calls != 1 {
				t.Fatal(calls)
			}
			c := &counting{Runner: tx}
			success(t, api.ExecuteOn(ctx, c, doc, "", nil))
			if calls != 2 || c.queries.Load() != 3 || c.execs.Load() != 2 {
				t.Fatal(calls, c.queries.Load(), c.execs.Load())
			}
			check(2)
		})
		set := `mutation {setItemLabels(changes:[{id:"1",ids:["2","2"]}])}`
		if r := query(set); r["setItemLabels"] != 1 {
			t.Fatal(r)
		}
		query(set)
		query(`mutation{setItemLabels(changes:[{id:1,expectedIds:[2,2],ids:[2]}])}`)
		for _, expected := range []string{"[]", "[1]", "[1,2]"} {
			r := e.Execute(ctx, `mutation{setItemLabels(changes:[{id:1,expectedIds:`+expected+`,ids:[]}])}`, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "membership changed" {
				t.Fatalf("expected conflict for %s: %v", expected, r.Errors)
			}
		}
		denied(`mutation{a:setItemLabels(changes:[{id:1,expectedIds:[2],ids:[1]}]) b:setItemLabels(changes:[{id:1,expectedIds:[2],ids:[]}])}`)
		var stored int
		if err := db.QueryRow("SELECT label FROM item_labels WHERE item=1 AND tenant_id='A'").Scan(&stored); err != nil || stored != 2 {
			t.Fatalf("membership changed after conflict: %d %v", stored, err)
		}
		denied(`mutation {setItemLabels(changes:[{id:"1",ids:["3"]}])}`)
		denied(`mutation {setItemLabels(changes:[{id:"3",ids:[]}])}`)
		denied(`mutation {clear:setItemLabels(changes:[{id:"1",ids:[]}]) fail:setItemLabels(changes:[{id:"1",ids:["3"]}])}`)
		denyDelete = true
		denied(`mutation {setItemLabels(changes:[{id:"1",ids:[]}])}`)
		denyDelete = false
		get := func() []any {
			return query(`{items(id:"1"){labels{id}}}`)["items"].([]any)[0].(map[string]any)["labels"].([]any)
		}
		if r := get(); len(r) != 1 || r[0].(map[string]any)["id"] != "2" {
			t.Fatal(r)
		}
		query(`mutation {setItemLabels(changes:[{id:"1",ids:[]}])}`)
		if r := get(); len(r) != 0 {
			t.Fatal(r)
		}
		raceWrites := func(left, right string) {
			t.Helper()
			start := make(chan struct{})
			results := make(chan bool, 2)
			for _, doc := range []string{left, right} {
				go func() { <-start; results <- len(e.Execute(ctx, doc, "", nil).Errors) == 0 }()
			}
			close(start)
			if first, second := <-results, <-results; first == second {
				t.Fatalf("expected one successful write, got %t %t", first, second)
			}
		}
		raceWrites(`mutation{items(changes:[{id:4,expected:{price:{eq:8}},patch:{price:10}}]){id}}`,
			`mutation{items(changes:[{id:4,expected:{price:{eq:8}},patch:{price:11}}]){id}}`)
		var price int
		if err := db.QueryRow("SELECT price FROM items WHERE id=4").Scan(&price); err != nil || (price != 10 && price != 11) {
			t.Fatal(price, err)
		}
		raceWrites(`mutation {setItemLabels(changes:[{id:1,expectedIds:[],ids:[2]}])}`, `mutation {setItemLabels(changes:[{id:1,expectedIds:[],ids:[1]}])}`)
		if r := get(); len(r) != 1 {
			t.Fatalf("interleaved replacements: %v", r)
		}

		t.Run("membership parents", func(t *testing.T) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			values := make([]string, 200)
			rows := make([]any, len(values))
			for i := range values {
				values[i] = fmt.Sprintf("(%d,'A','test',1)", 10+i)
				rows[i] = map[string]any{"id": i + 10, "expectedIds": []any{}, "ids": []any{1 + i%2}}
			}
			if _, err = tx.Exec("INSERT INTO items VALUES " + strings.Join(values, ",")); err != nil {
				t.Fatal(err)
			}
			const doc = `mutation($rows:[MembershipChangeInput!]!){setItemLabels(changes:$rows)}`
			check := func(batch []any, msg string, reads, writes int32) {
				t.Helper()
				counter := &counting{Runner: tx}
				r := e.ExecuteOn(ctx, counter, doc, "", map[string]any{"rows": batch})
				if counter.queries.Load() != reads || counter.execs.Load() != writes {
					t.Fatalf("reads %d writes %d errors %v", counter.queries.Load(), counter.execs.Load(), r.Errors)
				}
				if msg != "" {
					if len(r.Errors) != 1 || r.Errors[0].Message != msg {
						t.Fatal(msg, r.Errors)
					}
				} else if success(t, r)["setItemLabels"] != 200 {
					t.Fatal(r)
				}
			}
			check([]any{}, "expected 1 to 200 membership changes", 0, 0)
			check(append(rows, rows[0]), "expected 1 to 200 membership changes", 0, 0)
			check([]any{rows[0], rows[0]}, "duplicate membership parent", 0, 0)
			check([]any{rows[0], map[string]any{"id": 3, "ids": []any{}}}, "membership parent unavailable", 1, 0)
			check([]any{rows[0], map[string]any{"id": 2, "ids": []any{3}}}, "membership target unavailable", 3, 0)
			check(rows, "", 3, 1)
			for i := range rows {
				item := rows[i].(map[string]any)
				item["expectedIds"] = item["ids"]
				item["ids"] = []any{2 - i%2}
			}
			last := rows[199].(map[string]any)
			last["expectedIds"] = []any{}
			check(rows, "membership changed", 3, 0)
			last["expectedIds"] = []any{2}
			check(rows, "", 3, 2)
			var total, correct int
			if err = tx.QueryRow("SELECT count(*),sum(case when label=2-(item%2) then 1 else 0 end) FROM item_labels WHERE tenant_id='A' AND item>=10").Scan(&total, &correct); err != nil || total != 200 || correct != 200 {
				t.Fatal(total, correct, err)
			}
		})
		t.Run("membership budget", func(t *testing.T) {
			ids, values := make([]any, 200), make([]string, 200)
			for i := range ids {
				ids[i] = i + 10
				values[i] = fmt.Sprintf("(%d,'A')", i+10)
			}
			exec(t, db, "INSERT INTO labels VALUES "+strings.Join(values, ","))
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			const doc = `mutation($before:[ID!]!,$after:[ID!]!){setItemLabels(changes:[{id:2,expectedIds:$before,ids:$after}])}`
			replace := func(before, after []any, ok bool, reads, writes int32) {
				t.Helper()
				c := &counting{Runner: tx}
				result := e.ExecuteOn(ctx, c, doc, "", map[string]any{"before": before, "after": after})
				if (len(result.Errors) == 0) != ok || c.queries.Load() != reads || c.execs.Load() != writes {
					t.Fatalf("reads %d writes %d errors %v", c.queries.Load(), c.execs.Load(), result.Errors)
				}
			}
			replace([]any{}, ids, true, 3, 1)
			slices.Reverse(ids)
			replace(ids, ids, true, 3, 0)
			replace(ids[1:], []any{}, false, 3, 0)
			replace(append(ids, 1), []any{}, false, 0, 0)
			replace(ids, append(ids, 1), false, 0, 0)
			var count int
			if err := tx.QueryRow("SELECT count(*) FROM item_labels WHERE item=2 AND tenant_id='A'").Scan(&count); err != nil || count != 200 {
				t.Fatal(count, err)
			}
			replace(ids, []any{}, true, 3, 1)
		})

	})
}

func TestCheckedBatchWrite(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE batch_targets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL,label VARCHAR(30) NOT NULL,CHECK(id<>201 OR label<>'blocked'))")
		defer exec(t, db, "DROP TABLE batch_targets")
		values := []string{"(202,'B','old')"}
		for i := 1; i <= 201; i++ {
			values = append(values, fmt.Sprintf("(%d,'A','old')", i))
		}
		exec(t, db, "INSERT INTO batch_targets VALUES "+strings.Join(values, ","))
		api := setup(t, db, d, &engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil }})
		ctx := t.Context()
		const doc = `mutation($n:Int!,$value:String!){batchTargets(where:{label:{eq:"old"}},expectedCount:$n,update:{label:$value},returnRows:false){id}}`
		vars := map[string]any{"n": 201, "value": "blocked"}
		check := func(label string, n int) {
			t.Helper()
			var got int
			if err := db.QueryRow("SELECT count(*) FROM batch_targets WHERE (tenant_id='A' AND label='" + label + "') OR (tenant_id='B' AND label='old')").Scan(&got); err != nil || got != n+1 {
				t.Fatal(err, got)
			}
		}
		r := api.Execute(ctx, doc, "", vars)
		if len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || r.Data != nil {
			t.Fatal(r.Errors, r.Data)
		}
		check("old", 201)
		vars["value"] = "updated"
		for _, n := range []int{200, 202} {
			vars["n"] = n
			r = api.Execute(ctx, doc, "", vars)
			if len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" || r.Data != nil {
				t.Fatal(r.Errors, r.Data)
			}
			check("old", 201)
		}
		vars["n"] = 201
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		for _, q := range []string{doc, `mutation{batchTargets(where:{label:{eq:"updated"}},expectedCount:201,delete:true,returnRows:false){id}}`} {
			c := &counting{Runner: tx}
			data := success(t, api.ExecuteOn(ctx, c, q, "", vars))
			if rows, ok := data["batchTargets"].([]any); !ok || rows == nil || len(rows) != 0 || c.queries.Load() != 1 || c.execs.Load() != 2 {
				t.Fatal(data, c.queries.Load(), c.execs.Load())
			}
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		check("updated", 0)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM batch_targets").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	})
}
