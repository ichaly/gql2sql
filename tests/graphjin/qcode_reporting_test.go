package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Clustering metadata is not a user sort. Check real page boundaries on
// shuffled dates and tied prices rather than comparing warehouse SQL text.
func checkCompilerReporting(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	ctx := t.Context()
	type row = map[string]any
	exec := func(q string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE report_products(id INTEGER PRIMARY KEY,name VARCHAR(30),price INTEGER,created_at TIMESTAMP NULL)")
	defer exec("DROP TABLE report_products")
	exec("CREATE TABLE report_currencies(code VARCHAR(5) PRIMARY KEY,name VARCHAR(30))")
	defer exec("DROP TABLE report_currencies")
	exec("INSERT INTO report_currencies VALUES('JPY','Yen'),('CNY','Yuan')")
	// 21 rows ensure first:20 has a nonempty final page.
	for id := 10; id <= 30; id++ {
		name := fmt.Sprintf("Item%d", id)
		if id == 20 {
			name = "Widget"
		}
		exec(fmt.Sprintf("INSERT INTO report_products VALUES(%d,'%s',%d,'2024-01-%02d 00:00:00')", id, name, id%4, 31-id))
	}
	control := func(suffix string, price bool) []row {
		t.Helper()
		records, err := db.QueryContext(ctx, "SELECT id,name,price FROM report_products "+suffix)
		if err != nil {
			t.Fatal(err)
		}
		defer records.Close()
		var out []row
		for records.Next() {
			var id, cost int
			var name string
			if err := records.Scan(&id, &name, &cost); err != nil {
				t.Fatal(err)
			}
			r := row{"id": id, "name": name}
			if price {
				r["price"] = cost
			}
			out = append(out, r)
		}
		if records.Err() != nil || len(out) == 0 {
			t.Fatal(suffix, records.Err())
		}
		return out
	}
	all := control("ORDER BY id", false)
	byPrice := control("ORDER BY price DESC,id", false)
	currencies := row{"currencies": []row{{"code": "CNY", "name": "Yuan"}, {"code": "JPY", "name": "Yen"}}}
	type permit struct{}
	open := func(analytics bool, key string) fixture {
		cfg := engine.Config{NumericScalars: true, Analytics: analytics, StripTablePrefixes: []string{"report_"}, Resources: []engine.Resource{
			{Table: "report_products", Fields: []string{"id", "name", "price", "created_at"}, PartitionKey: key, Groups: []string{"id", "price"}},
			{Table: "report_currencies", Fields: []string{"code", "name"}},
		}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			return engine.Grant{AllowUnboundedRead: ctx.Value(permit{}) == true && a.Unrestricted}, nil
		}}
		if key == engine.NoPartition {
			cfg.Resources[1].PartitionKey = engine.NoPartition
		}
		api, err := engine.New(ctx, db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		return fixture{db, api, schema}
	}
	standard := open(false, "")
	seen := map[int]bool{}
	translate := func(f fixture, line int, vars row) string {
		t.Helper()
		seen[line] = true
		// A bare date in the source means midnight. SQLite compares
		// timestamp strings lexically, so bind the complete boundary.
		text := strings.Replace(docs[line], `"2024-01-01"`, `"2024-01-01 00:00:00"`, 1)
		q, err := f.schema.explicit(text, vars)
		if err != nil {
			t.Fatal(line, err)
		}
		return q
	}
	check := func(f fixture, line int, vars, want row) {
		t.Helper()
		q := translate(f, line, vars)
		checkListResult(t, db, f.api, fmt.Sprint(line), q, vars, want)
	}
	check(standard, 453, nil, row{"products": control("WHERE id>=20 AND id<28 AND id IN (SELECT MIN(id) FROM report_products WHERE id>=20 AND id<28 GROUP BY price) ORDER BY price DESC,id", true)})
	for _, line := range []int{932, 1007} {
		check(standard, line, nil, row{"products": byPrice})
	}
	check(standard, 1254, nil, row{"products": all})
	check(standard, 1481, nil, row{"products": []row{{"count_id": len(all)}}})
	for _, line := range []int{547, 596, 632, 680, 972} {
		vars := row{"cursor": ""}
		// The source compiler only checks the ordering plan. Select the
		// row token to verify the next page through the public interface.
		text := strings.Replace(docs[line], "first:", "limit:", 1)
		text = strings.Replace(text, ") {", ") { cursor", 1)
		q, err := standard.schema.explicit(text, vars)
		if err != nil {
			t.Fatal(line, err)
		}
		seen[line] = true
		order := "ORDER BY id"
		if strings.Contains(text, "order_by") {
			order = "ORDER BY price DESC,id"
		}
		expected := control(order, line == 547 || line == 596)
		vars["cursor"] = nil
		for _, size := range []int{20, 1, 0} {
			counter := &queryCounter{Runner: db}
			r := standard.api.ExecuteOn(ctx, counter, q, "", vars)
			if len(r.Errors) != 0 || counter.statements != 1 {
				t.Fatal(line, q, r.Errors, counter.statements)
			}
			values := r.Data.(row)["products"].([]any)
			if len(values) != size {
				t.Fatal(line, size, values)
			}
			for _, v := range values {
				item := v.(row)
				cursor, ok := item["cursor"].(string)
				if !ok || cursor == "" || cursor == vars["cursor"] {
					t.Fatal(line, item)
				}
				vars["cursor"] = cursor
				delete(item, "cursor")
			}
			got, err := json.Marshal(values)
			want, _ := json.Marshal(expected[:size])
			if v := result(got, err, want); v.status != "matched" {
				t.Fatal(line, v, string(got), string(want))
			}
			expected = expected[size:]
		}
	}
	explicit, implicit := open(true, "created_at"), open(true, "")
	for _, line := range []int{725, 807, 855, 1050, 1119, 1292, 1369, 1447} {
		f := explicit
		if line == 1119 {
			f = implicit
		}
		q := translate(f, line, nil)
		if msg := rejectDocument(t, db, f.api, q); msg != "products requires a partition filter on createdAt (created_at)" {
			t.Fatal(line, q, msg)
		}
	}
	for _, line := range []int{771, 897, 1095} {
		check(explicit, line, row{"start_date": "2024-01-11 00:00:00"}, row{"products": control("WHERE created_at>='2024-01-11 00:00:00' ORDER BY id", false)})
	}
	check(implicit, 1141, row{"cutoff": "2024-01-11 00:00:00"}, row{"products": control("WHERE created_at>'2024-01-11 00:00:00' ORDER BY id", false)})
	since := control("WHERE created_at>'2024-01-01 00:00:00' ORDER BY id", false)
	check(explicit, 1333, nil, row{"products": []row{{"count_id": len(since)}}})
	check(explicit, 1411, nil, row{"products": since})
	check(implicit, 1216, nil, currencies)
	check(open(true, engine.NoPartition), 1236, nil, currencies)
	// A dimension without an inferred time key has no exemption argument.
	if msg := rejectDocument(t, db, implicit.api, translate(implicit, 1179, nil)); !strings.Contains(msg, `Unknown argument "unrestricted"`) {
		t.Fatal(msg)
	}
	q := translate(implicit, 1195, nil)
	checkDenied(t, implicit.api, ctx, db, q, nil, 0)
	counter := &queryCounter{Runner: db}
	r := implicit.api.ExecuteOn(context.WithValue(ctx, permit{}, true), counter, q, "", nil)
	got, err := json.Marshal(r.Data)
	want, _ := json.Marshal(row{"products": all})
	if v := result(got, err, want); v.status != "matched" || len(r.Errors) > 0 || counter.statements != 1 {
		t.Fatal(v, r.Errors, counter.statements)
	}
	if len(seen) != 28 {
		t.Fatal(len(seen), seen)
	}
}

// Compare the warehouse documents on supported engines with independent sums.
// The amount threshold applies to the child rows before aggregation.
func TestCompilerWarehouseReads(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/psql/warehouse_read_test.go", 2, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := engine.Config{ReadOnly: true, NumericScalars: true, StripTablePrefixes: []string{"wh_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{Exclude: exclude, TableRelationNames: true}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		exec("CREATE TABLE wh_accounts(id INTEGER PRIMARY KEY)")
		defer exec("DROP TABLE wh_accounts")
		exec("CREATE TABLE wh_orders(id INTEGER PRIMARY KEY,account_id INTEGER,amount DECIMAL(12,2),FOREIGN KEY(account_id) REFERENCES wh_accounts(id))")
		defer exec("DROP TABLE wh_orders")
		exec("INSERT INTO wh_accounts VALUES(4),(2),(3),(1)")
		exec("INSERT INTO wh_orders VALUES(1,2,7.25),(2,1,10.25),(3,1,5.25),(4,3,15.50),(5,4,1.25),(6,2,11.25)")
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		names := strings.NewReplacer("Float!", "DatabaseNumber!", "order_by", "orderBy", "sum_amount", "sumAmount", "account_id", "accountId", "distinct: [account_id], ", "", "revenue: desc", "sumAmount: desc")
		sums := func(q string, count int, format func(int, float64) row) []row {
			t.Helper()
			rows, err := db.Query(q)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			var out []row
			for rows.Next() {
				var id int
				var n float64
				if err := rows.Scan(&id, &n); err != nil {
					t.Fatal(err)
				}
				out = append(out, format(id, n))
			}
			if rows.Err() != nil || len(out) != count {
				t.Fatal(q, rows.Err(), out)
			}
			return out
		}
		accounts := sums("SELECT a.id,SUM(o.amount) FROM wh_accounts a JOIN wh_orders o ON a.id=o.account_id WHERE o.amount>5.25 GROUP BY a.id ORDER BY a.id LIMIT 2", 2, func(id int, n float64) row { return row{"id": id, "orders": []row{{"sumAmount": n}}} })
		checkListResult(t, db, api, "floor", names.Replace(docs[38]), row{"floor": 5.25}, row{"accounts": accounts})
		ranking := sums("SELECT account_id,SUM(amount) FROM wh_orders GROUP BY account_id ORDER BY SUM(amount) DESC,account_id LIMIT 3", 3, func(id int, n float64) row { return row{"accountId": id, "revenue": n} })
		checkListResult(t, db, api, "ranking", names.Replace(docs[64]), nil, row{"orders": ranking})
		if got := rejectDocument(t, db, api, "mutation{orders(id:1,delete:true){id}}"); got != "mutation blocked on read-only data source" {
			t.Fatal(got)
		}
	})
}
