package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

func TestConditionalColumns(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE vendors(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),name VARCHAR(20))")
		defer exec(t, db, "DROP TABLE vendors")
		exec(t, db, "CREATE TABLE offers(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),vendor_id INTEGER,unit_price SMALLINT NOT NULL, FOREIGN KEY(vendor_id) REFERENCES vendors(id))")
		defer exec(t, db, "DROP TABLE offers")
		exec(t, db, "INSERT INTO vendors VALUES(1,'A','ok'),(2,'B','ok')")
		exec(t, db, "INSERT INTO offers VALUES(1,'A',1,10),(2,'A',2,20),(3,'B',1,30)")
		type deny struct{}
		cfg := engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "offers", Conditional: []string{"id", "unit_price", "adjusted", "vendorName", "premium"}, Computed: map[string]engine.Computed{
			"adjusted":   {Column: "unit_price", Description: "调价", Type: gql.Int, Args: map[string]engine.Parameter{"delta": {Description: "调整值", Type: gql.Int}}, SQL: func(col string, bind func(string) string) string { return col + "+" + bind("delta") }},
			"premium":    {Column: "unit_price", Type: gql.Boolean, Description: "高价", SQL: func(col string, _ func(string) string) string { return col + ">15" }},
			"vendorName": {Column: "name", Relation: "vendor", Description: "供应商名称"},
		}}}}, Refresh: 20 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			key, _ := ctx.Value(deny{}).(string)
			if key == "read" && slices.Contains(a.Reads, "unit_price") || slices.Contains(a.Filters, key) {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		e := setup(t, db, d, &cfg)
		runner := &counting{Runner: db}
		check := func(doc string, vars map[string]any, want string) {
			t.Helper()
			before := runner.queries.Load()
			got, _ := json.Marshal(success(t, e.ExecuteOn(t.Context(), runner, doc, "", vars)))
			if string(got) != want || runner.queries.Load() != before+1 {
				t.Fatalf("%s: %s want %s", doc, got, want)
			}
		}
		const doc = `query Show($test:OffersWhere!){offers(orderBy:{id:asc}){id low:unitPrice(where:$test) high:unitPrice(where:{not:{unitPrice:{lt:15}}})}}`
		rows, err := db.Query("SELECT id, CASE WHEN unit_price<15 THEN unit_price END, CASE WHEN NOT(unit_price<15) THEN unit_price END FROM offers WHERE tenant_id='A' ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var expected []map[string]any
		for rows.Next() {
			var id string
			var low, high *int
			if err := rows.Scan(&id, &low, &high); err != nil {
				t.Fatal(err)
			}
			expected = append(expected, map[string]any{"id": id, "low": low, "high": high})
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		want, _ := json.Marshal(map[string]any{"offers": expected})
		check(doc, map[string]any{"test": map[string]any{"unitPrice": map[string]any{"lt": 15}}}, string(want))
		check(`{offers(orderBy:{id:asc}){premium masked:premium(where:{id:{eq:1}})}}`, nil, `{"offers":[{"masked":false,"premium":false},{"masked":null,"premium":true}]}`)
		check(`{offers(orderBy:{id:asc}){premium masked:premium(where:{id:{eq:1}})} vendors{countRows}}`, nil, `{"offers":[{"masked":false,"premium":false},{"masked":null,"premium":true}],"vendors":[{"countRows":"1"}]}`)
		const computed = `query($test:OffersWhere!,$delta:Int!){offers(orderBy:{id:asc}){adjusted(delta:$delta,where:$test) raw:adjusted(delta:2) vendorName(where:{unitPrice:{gt:5}})}}`
		check(computed, map[string]any{"test": map[string]any{"unitPrice": map[string]any{"lt": 15}}, "delta": 3}, `{"offers":[{"adjusted":13,"raw":12,"vendorName":"ok"},{"adjusted":null,"raw":22,"vendorName":null}]}`)
		const related = `{offers{unitPrice(where:{vendor:{name:{eq:"ok"}}})}}`
		check(related, nil, `{"offers":[{"unitPrice":10},{"unitPrice":null}]}`)
		check(`{offers{id masked:id(where:{unitPrice:{gt:10}})} vendors{offers{id(where:{unitPrice:{gt:10}})}}}`, nil, `{"offers":[{"id":"1","masked":null},{"id":"2","masked":"2"}],"vendors":[{"offers":[{"id":null}]}]}`)
		const page = `query Page($after:ID){offers(limit:1,after:$after){id(where:{unitPrice:{gt:10}}) cursor}}`
		first := success(t, e.Execute(t.Context(), page, "", nil))["offers"].([]any)[0].(map[string]any)
		if first["id"] != nil || first["cursor"] == nil {
			t.Fatal(first)
		}
		second := success(t, e.Execute(t.Context(), page, "", map[string]any{"after": first["cursor"]}))["offers"].([]any)[0].(map[string]any)
		if second["id"] != "2" {
			t.Fatal(second)
		}
		for _, bad := range []struct{ key, doc string }{
			{"unit_price", `{offers{vendorName(where:{unitPrice:{gt:10}})}}`},
			{"read", `{offers{adjusted(delta:1,where:{id:{eq:1}})}}`},
			{"", `query($where:OffersWhere){offers{adjusted(delta:1,where:$where)}}`},
			{"name", related}, {"read", related}, {"unit_price", `{offers{id(where:{unitPrice:{gt:1}})}}`},
			{"", `{offers{id(where:{})}}`}, {"", `{offers{id(where:null)}}`}, {"", `{offers{id(where:{id:{eq:1}}) countRows}}`},
			{"", `{offers{vendorId(where:{id:{eq:1}})}}`},
		} {
			before := runner.queries.Load()
			if len(e.ExecuteOn(context.WithValue(t.Context(), deny{}, bad.key), runner, bad.doc, "", nil).Errors) == 0 || runner.queries.Load() != before {
				t.Fatal(bad)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stream, err := e.Subscribe(ctx, `subscription{offers(id:1){id(where:{unitPrice:{gt:10}})}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"offers":[{"id":null}]}`)
		exec(t, db, "UPDATE offers SET unit_price=11 WHERE id=1")
		frame(t, stream, `{"offers":[{"id":"1"}]}`)
		cancel()
		frame(t, stream, "")
		const change = `mutation{offers(id:1,update:{unitPrice:12}){id(where:{unitPrice:{gt:11}}) low:unitPrice(where:{unitPrice:{lt:12}})}}`
		if len(e.Execute(context.WithValue(t.Context(), deny{}, "unit_price"), change, "", nil).Errors) == 0 {
			t.Fatal("denied predicate accepted")
		}
		check(`{offers(id:1){unitPrice}}`, nil, `{"offers":[{"unitPrice":11}]}`)
		got, _ := json.Marshal(success(t, e.Execute(t.Context(), change, "", nil)))
		if string(got) != `{"offers":[{"id":"1","low":null}]}` {
			t.Fatal(string(got))
		}
		for _, cols := range [][]string{{"id", "id"}, {"adjusted", "adjusted"}, {"absent"}, {"tenant_id"}} {
			cfg.Discovery.Overrides[0].Conditional = cols
			if _, err := engine.New(t.Context(), db, d, cfg); err == nil {
				t.Fatal("invalid conditional columns", cols)
			}
		}
	})
}
