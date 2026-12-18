package gateway_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
)

func TestJoinedAggregate(t *testing.T) {
	for _, tc := range gatewayDatabases() {
		t.Run(tc.driver, func(t *testing.T) {
			db := tc.open(t)
			if _, err := db.Exec("CREATE TABLE orders(id INTEGER PRIMARY KEY,tenant VARCHAR(8),customer_id INTEGER,amount SMALLINT)"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE orders")
			if _, err := db.Exec("INSERT INTO orders VALUES(1,'a',10,3),(2,'a',10,5),(3,'a',20,4),(4,'b',10,99),(5,'a',NULL,1)"); err != nil {
				t.Fatal(err)
			}
			source, err := engine.New(t.Context(), db, tc.d, engine.Config{
				Resources: []engine.Resource{{Table: "orders", Tenant: "tenant", Fields: []string{"id", "customer_id", "amount"}, Groups: []string{"customer_id", "id"}, Sums: []string{"amount"}, References: map[string]string{"customer": "customer_id"}}},
				Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
					if ctx.Value(subject{}) == "limited" && slices.Contains(a.Measures, "customer_id") {
						return engine.Grant{}, errors.New("blocked dimension")
					}
					return engine.Grant{Tenant: "a"}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			f := setup(t, true)
			f.config.Services[0].Local = source
			h, err := gateway.Compose(t.Context(), f.config)
			if err != nil {
				t.Fatal(err)
			}
			type group struct {
				Buyer                *struct{ Name string }
				CountRows, SumAmount string
			}
			var want []group
			rows, err := db.Query("SELECT customer_id,COUNT(*),SUM(amount) FROM orders WHERE tenant='a' GROUP BY customer_id ORDER BY SUM(amount) DESC")
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			for rows.Next() {
				var id *int
				var g group
				if err = rows.Scan(&id, &g.CountRows, &g.SumAmount); err != nil {
					t.Fatal(err)
				}
				if id != nil {
					var name string
					if err = f.db["Customer"].QueryRow("SELECT name FROM customers WHERE tenant='a' AND id=?", *id).Scan(&name); err == nil {
						g.Buyer = &struct{ Name string }{name}
					} else if err != sql.ErrNoRows {
						t.Fatal(err)
					}
				}
				want = append(want, g)
			}
			if err = rows.Err(); err != nil {
				t.Fatal(err)
			}
			const doc = `{orders(orderBy:{sumAmount:desc}){buyer:customer{name} countRows sumAmount}}`
			for _, q := range []string{doc, strings.Replace(doc, "orderBy", "distinct:[customerId],orderBy", 1)} {
				f.httpCalls.Store(0)
				got := request(t, h, "staff", q, nil)
				var resp struct {
					Data   struct{ Orders []group }
					Errors []any
				}
				if json.Unmarshal([]byte(got), &resp) != nil || len(resp.Errors) > 0 || !reflect.DeepEqual(resp.Data.Orders, want) || f.httpCalls.Load() != 1 {
					t.Fatalf("calls=%d %s", f.httpCalls.Load(), got)
				}
			}
			f.httpCalls.Store(0)
			for actor, q := range map[string]string{"limited": doc, "staff": strings.Replace(doc, "orderBy", "distinct:[id],orderBy", 1)} {
				if got := request(t, h, actor, q, nil); !strings.Contains(got, "errors") || f.httpCalls.Load() != 0 {
					t.Fatal(got)
				}
			}
		})
	}
}

func BenchmarkJoinedAggregate(b *testing.B) {
	f := setup(b, true)
	f.populate(b)
	source, err := engine.New(b.Context(), f.db["Order"], sqlite.Dialect{}, engine.Config{
		Resources: []engine.Resource{{Table: "orders", Tenant: "tenant", Fields: []string{"id", "customer_id"}, Groups: []string{"customer_id"}, References: map[string]string{"customer": "customer_id"}}},
		Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "a"}, nil },
	})
	if err != nil {
		b.Fatal(err)
	}
	f.config.Services[0].Local = source
	h, err := gateway.Compose(b.Context(), f.config)
	if err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct{ name, args string }{{"Inferred", ""}, {"Explicit", ",distinct:[customerId]"}} {
		b.Run(tc.name, func(b *testing.B) {
			doc := `{orders(where:{id:{gte:100}}` + tc.args + `){customer{name} countRows}}`
			f.httpCalls.Store(0)
			f.selects.Store(0)
			for b.Loop() {
				got := request(b, h, "staff", doc, nil)
				if strings.Count(got, "bulk") != 40 || strings.Contains(got, "errors") {
					b.Fatal(got)
				}
			}
			if f.selects.Load() != 2*int64(b.N) || f.httpCalls.Load() != int64(b.N) {
				b.Fatal("unexpected query count")
			}
		})
	}
}
