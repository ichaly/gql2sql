package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	gql "github.com/gql-go/graphql"
)

func TestJSONRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE categories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(12),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE categories") })
		exec(t, db, "CREATE TABLE profiles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(12),category_counts JSON)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE profiles") })
		exec(t, db, "INSERT INTO categories VALUES(1,'A','Books'),(2,'B','Private')")
		exec(t, db, `INSERT INTO profiles VALUES(1,'A','[{"category_id":2,"amount":6},null,"bad",{"category_id":1,"amount":4},{"amount":1.5},{"amount":2147483648}]'),(2,'A','[]'),(3,'A',NULL),(4,'A','{}'),(5,'B','[{"amount":7}]')`)
		type blocked struct{}
		rows := engine.JSONRows{
			Fields: map[string]engine.JSONKey{"category_id": {Type: gql.Int}, "amount": {Type: gql.Int, Aggregate: true}},
			Joins:  map[string]engine.Join{"category": {Table: "categories", Column: "category_id"}},
		}
		profile := engine.Resource{Table: "profiles", JSONRows: map[string]engine.JSONRows{"category_counts": rows}}
		cfg := engine.Config{Refresh: 20 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			deny, _ := ctx.Value(blocked{}).(string)
			if a.Resource == "ProfilesCategoryCounts" && deny == "limited" {
				return engine.Grant{Match: map[string]any{"category_id": 1}}, nil
			}
			if slices.Contains(a.Fields(), deny) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		}, Discovery: &engine.Discovery{Overrides: []engine.Resource{profile}}}
		e := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		check := func(doc, want string) {
			t.Helper()
			before := counter.queries.Load()
			data, _ := json.Marshal(success(t, e.ExecuteOn(t.Context(), counter, doc, "", nil)))
			if string(data) != want || counter.queries.Load() != before+1 {
				t.Fatalf("%s got %s / %d SQL", doc, data, counter.queries.Load()-before)
			}
		}
		const doc = `{profiles(id:1){categoryCounts(orderBy:{categoryId:ascNullsLast},limit:2){amount category{name}} totals:categoryCounts{countRows sumAmount}}}`
		var total, count int
		// Independent SQL over the persisted array, without the engine's JSONMember expressions.
		control := `SELECT count(*),sum(CASE WHEN json_extract(j.value,'$.amount') BETWEEN -2147483648 AND 2147483647 AND json_type(j.value,'$.amount')='integer' THEN json_extract(j.value,'$.amount') END) FROM profiles p,json_each(p.category_counts) j WHERE p.id=1 AND j.type='object'`
		switch d.(type) {
		case postgres.Dialect:
			control = `SELECT count(*),sum(CASE WHEN n=trunc(n) AND n BETWEEN -2147483648 AND 2147483647 THEN n::integer END) FROM (SELECT (j->>'amount')::numeric n FROM profiles p,json_array_elements(p.category_counts) j WHERE p.id=1 AND json_typeof(j)='object') x`
		case mysql.Dialect:
			control = `SELECT count(*),sum(CASE WHEN n=TRUNCATE(n,0) AND n BETWEEN -2147483648 AND 2147483647 THEN CAST(n AS SIGNED) END) FROM profiles p,JSON_TABLE(p.category_counts,'$[*]' COLUMNS(n DECIMAL(18,4) PATH '$.amount')) j WHERE p.id=1 AND n IS NOT NULL`
		}
		if err := db.QueryRow(control).Scan(&count, &total); err != nil {
			t.Fatal(err)
		}
		check(doc, fmt.Sprintf(`{"profiles":[{"categoryCounts":[{"amount":4,"category":{"name":"Books"}},{"amount":6,"category":null}],"totals":[{"countRows":"%d","sumAmount":"%d"}]}]}`, count, total))
		limited, _ := json.Marshal(success(t, e.Execute(context.WithValue(t.Context(), blocked{}, "limited"), doc, "", nil)))
		if string(limited) != `{"profiles":[{"categoryCounts":[{"amount":4,"category":{"name":"Books"}}],"totals":[{"countRows":"1","sumAmount":"4"}]}]}` {
			t.Fatal(string(limited))
		}
		before := counter.queries.Load()
		info := success(t, e.ExecuteOn(t.Context(), counter, `{__type(name:"ProfilesCategoryCounts"){fields{name}}}`, "", nil))
		if info["__type"] == nil || counter.queries.Load() != before {
			t.Fatal("missing row type or SQL during introspection")
		}
		for _, bad := range []string{`{profiles{categoryCounts}}`, `{profilesCategoryCounts{amount}}`, `mutation{profiles(id:1,update:{categoryCounts:[]}){id}}`} {
			if len(e.ExecuteOn(t.Context(), counter, bad, "", nil).Errors) == 0 || counter.queries.Load() != before {
				t.Fatal("invalid row access", bad)
			}
		}
		check(`{profiles{categoryCounts{amount}}}`, `{"profiles":[{"categoryCounts":[{"amount":6},{"amount":4},{"amount":null},{"amount":null}]},{"categoryCounts":[]},{"categoryCounts":[]},{"categoryCounts":[]}]}`)
		check(`{profiles(where:{categoryCounts:{category:{name:{eq:"Books"}}}}){id}}`, `{"profiles":[{"id":"1"}]}`)
		for _, field := range []string{"category_counts", "amount", "category_id", "name"} {
			before := counter.queries.Load()
			r := e.ExecuteOn(context.WithValue(t.Context(), blocked{}, field), counter, doc, "", nil)
			if len(r.Errors) == 0 || counter.queries.Load() != before {
				t.Fatal("policy bypass", field)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream, err := e.Subscribe(ctx, `subscription{profiles(id:1){categoryCounts(limit:1){amount}}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"profiles":[{"categoryCounts":[{"amount":6}]}]}`)
		exec(t, db, `UPDATE profiles SET category_counts='[{"amount":9}]' WHERE id=1`)
		frame(t, stream, `{"profiles":[{"categoryCounts":[{"amount":9}]}]}`)
		cancel()
		frame(t, stream, "")
	})
}

func TestTextJSONRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE baskets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),title TEXT,items TEXT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE baskets") })
		exec(t, db, `INSERT INTO baskets VALUES (1,'A','alpha','[{"qty":3},null,{"qty":1}]'),(2,'A','broken','['),(3,'A','empty','[]'),(4,'B','other','[{"qty":3}]'),(5,'A','object','{"qty":3}')`)
		r := engine.Resource{Table: "baskets", JSONRows: map[string]engine.JSONRows{"items": {Fields: map[string]engine.JSONKey{"qty": {Type: gql.Int, Aggregate: true}}}}}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api, err := engine.New(ctx, db, d, engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{r}}})
		if err != nil {
			t.Fatal(err)
		}
		counter := &counting{Runner: db}
		const doc = `{baskets{items(orderBy:{qty:asc}){qty}} selected:baskets(where:{title:{like:"a%"},items:{qty:{gte:3}}}){id totals:items{sumQty}}}`
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, counter, doc, "", nil)))
		if string(got) != `{"baskets":[{"items":[{"qty":1},{"qty":3}]},{"items":[]},{"items":[]},{"items":[]}],"selected":[{"id":"1","totals":[{"sumQty":"4"}]}]}` || counter.queries.Load() != 1 {
			t.Fatal(string(got), counter.queries.Load())
		}
		for _, bad := range []string{`{baskets{items}}`, `{baskets(where:{items:{like:"%"}}){id}}`, `mutation{baskets(id:1,update:{items:"[]"}){id}}`} {
			if len(api.ExecuteOn(ctx, counter, bad, "", nil).Errors) == 0 || counter.queries.Load() != 1 {
				t.Fatal(bad)
			}
		}
	})
}

func TestWriteJSONRows(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE categories(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(20))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE categories") })
		exec(t, db, "INSERT INTO categories VALUES(1,'A','Books'),(2,'B','Other')")
		exec(t, db, "CREATE TABLE profiles(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),category_counts JSON,items TEXT)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE profiles") })
		exec(t, db, "CREATE TABLE notes(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),profile_id INTEGER NOT NULL,body VARCHAR(20),FOREIGN KEY(profile_id) REFERENCES profiles(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE notes") })
		r := engine.Resource{Table: "profiles", Writable: []string{"category_counts", "items"}, JSONRows: map[string]engine.JSONRows{
			"category_counts": {Fields: map[string]engine.JSONKey{"category_id": {Type: gql.Int}, "amount": {Type: gql.Int}}, Joins: map[string]engine.Join{"category": {Table: "categories", Column: "category_id"}}},
			"items":           {Fields: map[string]engine.JSONKey{"in_stock": {Type: gql.Boolean}, "name": {Type: gql.String}}},
		}}
		type deny struct{}
		cfg := engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{r}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			block, _ := ctx.Value(deny{}).(string)
			if block == "scope" && a.PublicName == "profilesCategoryCounts" {
				return engine.Grant{Match: map[string]any{"amount": 4}}, nil
			}
			if slices.Contains(a.Inputs, block) || slices.Contains(a.Reads, block) {
				return engine.Grant{}, errors.New("denied")
			}
			return policy(ctx, a)
		}}
		api := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const insert = `mutation{profiles(insert:[{id:1,categoryCounts:[{categoryId:1,amount:4},{categoryId:1,amount:2}],items:[{inStock:false,name:"A"}]},{id:2,categoryCounts:[{categoryId:1,amount:3}],items:[]}]){id categoryCounts{amount category{name}} items{inStock name}}}`
		check := func() {
			t.Helper()
			var raw, items string
			if err := db.QueryRow("SELECT category_counts,items FROM profiles WHERE id=1 AND tenant_id='A'").Scan(&raw, &items); err != nil {
				t.Fatal(err)
			}
			var got []map[string]int
			if err := json.Unmarshal([]byte(raw), &got); err != nil || len(got) != 2 || got[0]["category_id"] != 1 || got[0]["amount"] != 4 || got[1]["amount"] != 2 || items != `[{"in_stock":false,"name":"A"}]` {
				t.Fatal(raw, items, err)
			}
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &counting{Runner: tx}
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, c, insert, "", nil)))
		if string(got) != `{"profiles":[{"categoryCounts":[{"amount":4,"category":{"name":"Books"}},{"amount":2,"category":{"name":"Books"}}],"id":"1","items":[{"inStock":false,"name":"A"}]},{"categoryCounts":[{"amount":3,"category":{"name":"Books"}}],"id":"2","items":[]}]}` || c.queries.Load() != 2 || c.execs.Load() != 1 {
			t.Fatal(string(got), c.queries.Load(), c.execs.Load())
		}
		// The same three statements suffice at the per-array limit.
		c = &counting{Runner: tx}
		items := make([]any, 200)
		for i := range items {
			items[i] = map[string]any{"categoryId": 1, "amount": i}
		}
		const full = `mutation($rows:[ProfilesCategoryCountsInput!]!){profiles(insert:[{id:3,categoryCounts:$rows}]){id categoryCounts(limit:1,offset:199){amount category{name}}}}`
		got, _ = json.Marshal(success(t, api.ExecuteOn(ctx, c, full, "", map[string]any{"rows": items})))
		if string(got) != `{"profiles":[{"categoryCounts":[{"amount":199,"category":{"name":"Books"}}],"id":"3"}]}` || c.queries.Load() != 2 || c.execs.Load() != 1 {
			t.Fatal(string(got), c.queries.Load(), c.execs.Load())
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		tooMany := `mutation{profiles(where:{id:{eq:2}},changes:[{id:1,patch:{items:[]}},{id:2,patch:{categoryCounts:[` + strings.Repeat("{amount:3}", 201) + `]}}]){id}}`
		if res := api.Execute(ctx, tooMany, "", nil); len(res.Errors) != 1 || fmt.Sprint(res.Errors[0].Extensions["inputPath"]) != "[changes 1 patch categoryCounts]" {
			t.Fatal(res.Errors)
		}
		const nested = `mutation{profiles(insert:{id:4,categoryCounts:[{categoryId:1,amount:9}],notes:[{id:10,body:"one"},{id:11,body:"two"}]}){id categoryCounts{amount} notes(orderBy:{id:asc}){body}}}`
		got, _ = json.Marshal(success(t, api.Execute(ctx, nested, "", nil)))
		if string(got) != `{"profiles":[{"categoryCounts":[{"amount":9}],"id":"4","notes":[{"body":"one"},{"body":"two"}]}]}` {
			t.Fatal(string(got))
		}
		const upsert = `mutation{profiles(upsert:{id:4,categoryCounts:[{categoryId:1,amount:12}]}){categoryCounts{amount}}}`
		got, _ = json.Marshal(success(t, api.Execute(ctx, upsert, "", nil)))
		if string(got) != `{"profiles":[{"categoryCounts":[{"amount":12}]}]}` {
			t.Fatal(string(got))
		}
		var linked int
		if err := db.QueryRow("SELECT count(*) FROM profiles p JOIN notes n ON n.profile_id=p.id AND n.tenant_id=p.tenant_id WHERE p.id=4 AND n.id IN (10,11)").Scan(&linked); err != nil || linked != 2 {
			t.Fatal(err, linked)
		}
		check()
		for _, doc := range []string{
			`mutation{profiles(insert:{id:5,categoryCounts:[],notes:[{id:10,body:"duplicate"}]}){id}}`,
			`mutation{profiles(insert:{id:5,categoryCounts:[],notes:[{id:12,profileId:1}]}){id}}`,
			`mutation{profiles(id:1,update:{categoryCounts:[{categoryId:2}]}){id}}`,
			`mutation{profiles(id:1,update:{items:[{unknown:"x"}]}){id}}`,
			`mutation{profiles(id:1,update:{categoryCounts:[null]}){id}}`,
			`mutation{profiles(id:1,update:{categoryCounts:[` + strings.Repeat("{amount:3}", 201) + `]}){id}}`,
			`mutation{a:profiles(id:1,update:{items:[]}){id} b:profiles(id:2,update:{categoryCounts:[{categoryId:99}]}){id}}`,
		} {
			if len(api.Execute(ctx, doc, "", nil).Errors) == 0 {
				t.Fatal(doc)
			}
		}
		for _, block := range []string{"category_counts", "category_counts.amount", "amount", "scope"} {
			for _, v := range []string{"null", "[]", "[{categoryId:1}]"} {
				doc := `mutation{profiles(id:1,update:{categoryCounts:` + v + `}){id}}`
				if len(api.Execute(context.WithValue(ctx, deny{}, block), doc, "", nil).Errors) == 0 {
					t.Fatal(block, doc)
				}
			}
		}
		check()
		if err := db.QueryRow("SELECT count(*) FROM profiles WHERE id=5").Scan(&linked); err != nil || linked != 0 {
			t.Fatal(err, linked)
		}
		const update = `mutation($rows:[ProfilesItemsInput!]!){profiles(id:1,update:{items:$rows}){items{name inStock}}}`
		got, _ = json.Marshal(success(t, api.Execute(ctx, update, "", map[string]any{"rows": []any{map[string]any{"name": "new", "inStock": true}}})))
		if string(got) != `{"profiles":[{"items":[{"inStock":true,"name":"new"}]}]}` {
			t.Fatal(string(got))
		}
		success(t, api.Execute(ctx, `mutation{profiles(changes:[{id:1,patch:{categoryCounts:[]}},{id:2,patch:{categoryCounts:null}}]){id}}`, "", nil))
		var raw string
		var absent sql.NullString
		if err := db.QueryRow("SELECT a.category_counts,b.category_counts FROM profiles a,profiles b WHERE a.id=1 AND b.id=2").Scan(&raw, &absent); err != nil || raw != "[]" || absent.Valid {
			t.Fatal(err, raw, absent)
		}
	})
}
