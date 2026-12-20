//go:build graphql_client

package gateway_test

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	"gitee.com/ichaly/gql2sql/tests/client"
)

func TestGatewayClient(t *testing.T) {
	for _, source := range gatewayDatabases() {
		t.Run(source.driver, func(t *testing.T) {
			db := source.open(t)
			if _, err := db.Exec("CREATE TABLE orders(id INTEGER PRIMARY KEY, tenant VARCHAR(8) NOT NULL,customer_id INTEGER,amount SMALLINT NOT NULL,status VARCHAR(12) NOT NULL)"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE orders"); err != nil {
					t.Error(err)
				}
			})
			if _, err := db.Exec("INSERT INTO orders VALUES (1,'a',10,4,'new'),(2,'a',10,7,'done'),(3,'a',20,8,'new'),(4,'b',10,99,'new')"); err != nil {
				t.Fatal(err)
			}
			f := setup(t, true)
			customers := f.db["Customer"]
			if _, err := customers.Exec("INSERT INTO customers VALUES(11,'Dora',NULL,'a',NULL)"); err != nil {
				t.Fatal(err)
			}
			policy := func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if ctx.Value(subject{}) == "limited" && a.Action == "update" && a.PublicName == "orders" {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				return engine.Grant{Tenant: "a"}, nil
			}
			crm, err := engine.New(t.Context(), customers, sqlite.Dialect{}, engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "customers", Tenant: "tenant", Fields: []string{"id", "name"}, Writable: []string{"name"}, References: map[string]string{"orders": "id"}}}})
			if err != nil {
				t.Fatal(err)
			}
			defer crm.Retire()
			cfg := engine.Config{Policy: policy, Refresh: time.Second, DefaultLimit: 13, Resources: []engine.Resource{{Table: "orders", Tenant: "tenant", Fields: []string{"id", "customer_id", "amount", "status"}, Writable: []string{"amount"}, References: map[string]string{"customer": "customer_id"}, Sums: []string{"amount"}, Groups: []string{"amount", "customer_id"}}}}
			sales, err := engine.New(t.Context(), db, source.d, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer sales.Retire()
			g := f.config
			g.Services = []gateway.Service{{Name: "crm", Local: crm}, {Name: "sales", URL: f.serve("sales", sales)}}
			g.Relations = map[string]string{"crm.Customers.orders": "sales.Orders.customerId[]", "sales.Orders.customer": "crm.Customers.id"}
			h, err := gateway.Compose(t.Context(), g)
			if err != nil {
				t.Fatal(err)
			}
			sub := gateway.Subgraph{Keys: map[string]string{"orders": ""}, Authorize: func(ctx context.Context) error {
				if ctx.Value(subject{}) != "router" {
					return engine.ErrFieldDenied
				}
				return nil
			}}
			cfg.Extensions = []engine.Extension{sub.Register}
			federated, err := engine.New(t.Context(), db, source.d, cfg)
			if err != nil {
				t.Fatal(err)
			}
			defer federated.Retire()
			handlers := map[string]http.Handler{"/graphql": h, "/sales": sales, "/federated": federated}
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				actor := r.Header.Get("X-Tenant")
				ctx := context.WithValue(r.Context(), subject{}, actor)
				if actor == "held" {
					ctx = engine.WithWritesHeld(ctx)
				}
				handlers[r.URL.Path].ServeHTTP(w, r.WithContext(ctx))
			})
			_, regex := source.d.(catalog.Regexp)
			_, similar := source.d.(catalog.Similar)
			client.Run(t, handler, "gateway", strconv.FormatBool(regex), strconv.FormatBool(similar))
			var total, matched int
			if err := db.QueryRow(`SELECT COUNT(*), COUNT(CASE WHEN
 (id=1 AND tenant='a' AND amount=15 AND customer_id=10) OR
 (id=2 AND tenant='a' AND amount=7 AND customer_id=10) OR
 (id=3 AND tenant='a' AND amount=8 AND customer_id=20) OR
 (id=4 AND tenant='b' AND amount=99 AND customer_id=10)
 THEN 1 END) FROM orders`).Scan(&total, &matched); err != nil || total != 4 || matched != 4 {
				t.Fatal(total, matched, err)
			}
			if err := customers.QueryRow(`SELECT COUNT(*),COUNT(CASE WHEN
 (id=10 AND tenant='a' AND name='Updated') OR
 (id=11 AND tenant='a' AND name='Dora') OR
 (id=20 AND tenant='b' AND name='Bob')
 THEN 1 END) FROM customers`).Scan(&total, &matched); err != nil || total != 3 || matched != 3 {
				t.Fatal(total, matched, err)
			}
		})
	}
}

func checkGuide(t *testing.T, h http.Handler, name string) bool {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), subject{}, "staff")))
	})
	client.Run(t, handler, "gateway-guide", name)
	return true
}
