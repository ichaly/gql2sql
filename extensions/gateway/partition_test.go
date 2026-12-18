package gateway_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestJoinedFilter(t *testing.T) {
	f := setup(t, true)
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	const doc = `query Find($w:CustomersWhere,$omit:Boolean!){orders{buyer:customer(where:$w) @skip(if:$omit){name}}}`
	for _, tc := range []struct {
		filter  any
		omit    bool
		matches int
	}{
		{map[string]any{"id": map[string]any{"eq": "10"}}, false, 2},
		{map[string]any{"name": map[string]any{"eq": "Bob"}}, false, 0},
		{nil, false, 2}, {nil, true, 0},
	} {
		f.selects.Store(0)
		f.httpCalls.Store(0)
		got := request(t, h, "staff", doc, map[string]any{"w": tc.filter, "omit": tc.omit})
		calls := int64(1)
		if tc.omit {
			calls = 0
		}
		if strings.Contains(got, "errors") || strings.Count(got, "Alice") != tc.matches || strings.Count(got, `"buyer":null`) != int(calls)*(3-tc.matches) || f.httpCalls.Load() != calls || f.selects.Load() != 1+calls {
			t.Fatalf("%s SQL=%d HTTP=%d", got, f.selects.Load(), f.httpCalls.Load())
		}
	}
	got := request(t, h, "staff", `{orders{customer(where:{phone:{eq:"123"}}){name}}}`, nil)
	if !strings.Contains(got, "errors") || strings.Contains(got, "Alice") {
		t.Fatal(got)
	}
}

type gatewayDB struct {
	driver, dsn string
	d           catalog.Dialect
}

func gatewayDatabases() []gatewayDB {
	return []gatewayDB{
		{"sqlite3", ":memory:", sqlite.Dialect{}},
		{"pgx", os.Getenv("GQL2SQL_TEST_POSTGRES"), postgres.Dialect{}},
		{"mysql", os.Getenv("GQL2SQL_TEST_MYSQL"), mysql.Dialect{}},
	}
}
func (my gatewayDB) open(t *testing.T) *sql.DB {
	t.Helper()
	if my.dsn == "" {
		t.Skip("requires disposable " + my.driver + " database")
	}
	db, err := sql.Open(my.driver, my.dsn)
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func TestJoinedPartition(t *testing.T) {
	for _, tc := range gatewayDatabases() {
		t.Run(tc.driver, func(t *testing.T) {
			db := tc.open(t)
			f := setup(t, true)
			if _, err := db.Exec("CREATE TABLE customers(id INTEGER PRIMARY KEY, tenant VARCHAR(8), created_at TIMESTAMP, name VARCHAR(12))"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE customers")
			if _, err := db.Exec("INSERT INTO customers VALUES(10,'a','2025-01-01','Alice'),(20,'b','2025-01-01','Bob'),(30,'a','2024-01-01','Other')"); err != nil {
				t.Fatal(err)
			}
			cfg := engine.Config{Analytics: true, Resources: []engine.Resource{{Table: "customers", Name: "Customer", Tenant: "tenant", Fields: []string{"id", "created_at", "name"}}}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				return engine.Grant{Tenant: "a", AllowUnboundedRead: a.Unrestricted && ctx.Value(subject{}) == "report"}, nil
			}}
			target, err := engine.New(t.Context(), db, tc.d, cfg)
			if err != nil {
				t.Fatal(err)
			}
			f.config.Services[1] = gateway.Service{Name: "crm", Local: target}
			h, err := gateway.Compose(t.Context(), f.config)
			if err != nil {
				t.Fatal(err)
			}
			meta := request(t, h, "staff", `{__type(name:"Orders"){fields{name args{name type{name}}}}}`, nil)
			for _, s := range []string{"CustomersWhere", "unrestricted"} {
				if !strings.Contains(meta, s) {
					t.Fatal(meta)
				}
			}
			const doc = `query Report($w:CustomersWhere,$joinWhere:Boolean!){orders{buyer:customer(where:$w,unrestricted:$joinWhere){name}}}`
			var rows atomic.Int64
			observed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ctx := engine.WithQueryObserver(r.Context(), engine.QueryObserver{Page: func(page engine.PageInfo) {
					if page.Path == "rows" {
						rows.Store(int64(page.Rows))
					}
				}})
				h.ServeHTTP(w, r.WithContext(ctx))
			})
			for _, test := range []struct {
				actor, before string
				all, ok       bool
			}{
				{"staff", "2026-01-01", false, true}, {"staff", "2025-01-01", false, true}, {"staff", "", false, false}, {"staff", "", true, false}, {"report", "", true, true}, {"staff", "", true, false},
			} {
				vars := map[string]any{"joinWhere": test.all}
				if test.before != "" {
					vars["w"] = map[string]any{"createdAt": map[string]any{"lt": test.before}}
				}
				rows.Store(-1)
				got := request(t, observed, test.actor, doc, vars)
				if !test.ok {
					if rows.Load() != -1 || !strings.Contains(got, "errors") || strings.Contains(got, "Alice") {
						t.Fatal(got)
					}
					continue
				}
				var data struct {
					Data struct {
						Orders []struct{ Buyer *struct{ Name string } }
					}
					Errors []any
				}
				if err = json.Unmarshal([]byte(got), &data); err != nil || len(data.Errors) > 0 || len(data.Data.Orders) != 3 {
					t.Fatal(got)
				}
				bound := test.before
				if bound == "" {
					bound = "2100-01-01"
				}
				var name string
				if err = db.QueryRow("SELECT name FROM customers WHERE tenant='a' AND id=10 AND created_at < "+tc.d.Bind(1), bound).Scan(&name); err != nil && err != sql.ErrNoRows {
					t.Fatal(err)
				}
				var expected int64
				if name != "" {
					expected = 1
				}
				if rows.Load() != expected {
					t.Fatalf("target returned %d rows, want %d: %s", rows.Load(), expected, got)
				}
				for i, row := range data.Data.Orders {
					if i == 2 || name == "" {
						if row.Buyer != nil {
							t.Fatal(got)
						}
					} else if row.Buyer == nil || row.Buyer.Name != name {
						t.Fatal(got)
					}
				}
			}
		})
	}
}

func TestJoinedFilterBatches(t *testing.T) {
	f := setup(t, true)
	const numbers = "WITH RECURSIVE n(i) AS (VALUES(100) UNION ALL SELECT i+1 FROM n WHERE i<300) "
	for table, stmt := range map[string]string{
		"Order":    "INSERT INTO orders SELECT i,i,'a' FROM n",
		"Customer": "INSERT INTO customers SELECT i,'batch',NULL,'a',NULL FROM n",
	} {
		if _, err := f.db[table].Exec(numbers + stmt); err != nil {
			t.Fatal(err)
		}
	}
	source, err := engine.New(t.Context(), f.db["Order"], sqlite.Dialect{}, engine.Config{
		Analytics: true, Resources: []engine.Resource{{Table: "orders", Name: "Order", Tenant: "tenant", Fields: []string{"id"}, References: map[string]string{"customer": "customer_id"}}},
		Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "a"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.config.Services[0].Local = source
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.selects.Store(0)
	const doc = `query Across($ids:[ID!]){orders(where:{id:{gte:100}}){customer(where:{id:{in:$ids}}){id name}}}`
	got := request(t, h, "staff", doc, map[string]any{"ids": []string{"100", "300"}})
	if strings.Contains(got, "errors") || strings.Count(got, `"batch"`) != 2 || strings.Count(got, `"customer":null`) != 199 || f.selects.Load() != 3 || f.httpCalls.Load() != 2 {
		t.Fatalf("calls=%d SQL=%d: %.260s", f.httpCalls.Load(), f.selects.Load(), got)
	}
}

func TestJoinedPageCap(t *testing.T) {
	f := setup(t, true)
	db := f.db["Customer"]
	if _, err := db.Exec("INSERT INTO customers VALUES (11,'Dora',NULL,'a',NULL),(12,'Eva',NULL,'a',NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db["Order"].Exec("INSERT INTO orders VALUES (5,11,'a'),(6,12,'a')"); err != nil {
		t.Fatal(err)
	}
	target, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{
		MaxLimit: 2, DefaultLimit: 1,
		Resources: []engine.Resource{{Table: "customers", Tenant: "tenant", Fields: []string{"id", "name"}}},
		Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "a"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	f.config.Services[1] = gateway.Service{Name: "crm", Local: target}
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.selects.Store(0)
	got := request(t, h, "staff", `{orders{customer(where:{name:{neq:"missing"}}){name}}}`, nil)
	for name, n := range map[string]int{"Alice": 2, "Dora": 1, "Eva": 1, `"customer":null`: 1, "Bob": 0, "errors": 0} {
		if strings.Count(got, name) != n {
			t.Fatal(got)
		}
	}
	if n := f.selects.Load(); n != 3 {
		t.Fatalf("one source and two target pages: got %d SQL", n)
	}
}

func TestJoinedAliases(t *testing.T) {
	for _, tc := range gatewayDatabases() {
		t.Run(tc.driver, func(t *testing.T) {
			f := setup(t, true)
			db := tc.open(t)
			if _, err := db.Exec("CREATE TABLE clients(id INTEGER PRIMARY KEY, tenant VARCHAR(8), name VARCHAR(20))"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE clients")
			if _, err := db.Exec("INSERT INTO clients VALUES(10,'a','Alice'),(11,'a','Dora'),(12,'a','Eva'),(20,'b','Bob')"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db["Order"].Exec("INSERT INTO orders VALUES(5,11,'a'),(6,12,'a'),(7,NULL,'a')"); err != nil {
				t.Fatal(err)
			}
			target, err := engine.New(t.Context(), db, tc.d, engine.Config{DefaultLimit: 1, MaxLimit: 2, Resources: []engine.Resource{{Table: "clients", Tenant: "tenant", Fields: []string{"id", "name"}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "a"}, nil }})
			if err != nil {
				t.Fatal(err)
			}
			f.config.Services[1] = gateway.Service{Name: "crm", URL: f.serve("crm", target)}
			f.config.Relations["orders.Orders.customer"] = "crm.Clients.id"
			tr := f.config.Transport
			f.config.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Context().Value(subject{}) == "interrupt" && f.httpCalls.Load() == 1 {
					return nil, errors.New("page unavailable")
				}
				return tr.RoundTrip(r)
			})
			h, err := gateway.Compose(t.Context(), f.config)
			if err != nil {
				t.Fatal(err)
			}
			const doc = `query Names($term:String!, $both:Boolean!){
              orders(orderBy:{id:asc}){id
                buyer:customer{joinKey:name}
                match:customer(where:{name:{eq:$term}}) @include(if:$both){name}
              }
            }`
			for _, term := range []string{"Dora", "none", "", "Alice"} {
				f.httpCalls.Store(0)
				got := request(t, h, "staff", doc, map[string]any{"term": term, "both": term != ""})
				var resp struct {
					Data   struct{ Orders []map[string]any }
					Errors []any
				}
				if json.Unmarshal([]byte(got), &resp) != nil || len(resp.Errors) > 0 || len(resp.Data.Orders) != 6 || f.httpCalls.Load() != 2 {
					t.Fatalf("HTTP=%d %s", f.httpCalls.Load(), got)
				}
				for i, id := range []int{10, 10, 20, 11, 12, 0} {
					row := resp.Data.Orders[i]
					var name string
					if err := db.QueryRow("SELECT name FROM clients WHERE tenant='a' AND id="+tc.d.Bind(1), id).Scan(&name); err != nil && err != sql.ErrNoRows {
						t.Fatal(err)
					}
					buyer, _ := row["buyer"].(map[string]any)
					match, present := row["match"]
					if present != (term != "") || (name == "" && row["buyer"] != nil) || (name != "" && (len(buyer) != 1 || buyer["joinKey"] != name)) {
						t.Fatal(term, row)
					}
					if term != "" && term == name {
						if match == nil || match.(map[string]any)["name"] != name {
							t.Fatal(term, row)
						}
					} else if match != nil {
						t.Fatal(term, row)
					}
				}
			}
			f.httpCalls.Store(0)
			got := request(t, h, "interrupt", doc, map[string]any{"term": "Dora", "both": true})
			if strings.Count(got, `"code":"SERVICE_UNAVAILABLE"`) != 6 || strings.Count(got, `"joinKey":"Alice"`) != 2 || !strings.Contains(got, `"match":{"name":"Dora"}`) || strings.Contains(got, "Eva") || strings.Contains(got, "Bob") || strings.Contains(got, `"path":["orders",5`) {
				t.Fatal(got)
			}
			for _, path := range []string{`0,"match"`, `1,"match"`, `2,"match"`, `2,"buyer"`, `4,"buyer"`, `4,"match"`} {
				if !strings.Contains(got, `"path":["orders",`+path+`]`) {
					t.Fatal(path, got)
				}
			}

		})
	}
}

func TestJoinedSharedVariables(t *testing.T) {
	f := setup(t, true)
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	const doc = `query Shared($filter:CustomersWhere!,$show:Boolean=true){
  customers(where:$filter){id}
  orders(orderBy:{id:asc}){customer(where:$filter) @include(if:$show){id}}
 }`
	type row = map[string]any
	for _, id := range []string{"10", "20", "10"} {
		filter := row{"and": []any{row{"id": row{"in": []any{id}}}}}
		got := request(t, h, "staff", doc, row{"filter": filter})
		want := `{"customers":[],"orders":[{"customer":null},{"customer":null},{"customer":null}]}`
		if id == "10" {
			want = `{"customers":[{"id":"10"}],"orders":[{"customer":{"id":"10"}},{"customer":{"id":"10"}},{"customer":null}]}`
		}
		if got != `{"data":`+want+`}` {
			t.Fatal(got)
		}
	}
	f.selects.Store(0)
	f.httpCalls.Store(0)
	got := request(t, h, "staff", doc, row{"filter": row{"unknown": "x"}})
	if !strings.Contains(got, "unknown") || !strings.Contains(got, `"data":null`) || f.selects.Load() != 0 || f.httpCalls.Load() != 0 {
		t.Fatal(got, f.selects.Load(), f.httpCalls.Load())
	}
}
