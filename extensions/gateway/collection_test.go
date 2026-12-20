package gateway_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
)

func TestJoinedCollection(t *testing.T) {
	for _, tc := range gatewayDatabases() {
		t.Run(tc.driver, func(t *testing.T) {
			f := setup(t, true)
			customers := f.db["Customer"]
			if _, err := customers.Exec("INSERT INTO customers VALUES (11,'Dora',NULL,'a',NULL),(12,'Eva',NULL,'a',NULL)"); err != nil {
				t.Fatal(err)
			}
			orders := tc.open(t)
			if _, err := orders.Exec("CREATE TABLE orders(id INTEGER PRIMARY KEY,tenant VARCHAR(8),customer_id INTEGER,amount SMALLINT,placed_at TIMESTAMP NULL)"); err != nil {
				t.Fatal(err)
			}
			defer orders.Exec("DROP TABLE orders")
			if _, err := orders.Exec(`INSERT INTO orders VALUES
 (1,'a',10,4,'2024-02-29 15:59:59'),(2,'a',10,7,'2024-02-29 16:00:00'),
 (3,'a',11,2,'2024-02-29 15:59:59'),(4,'a',11,8,'2024-02-29 16:00:00'),
 (5,'b',10,99,'2024-02-29 16:00:00'),(6,'a',20,33,NULL),(7,'a',NULL,88,NULL),(8,'a',11,1,'2024-02-29 16:30:00')`); err != nil {
				t.Fatal(err)
			}
			policy := func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if ctx.Value(subject{}) == "restricted" && slices.Contains(a.Measures, "placed_at") {
					return engine.Grant{}, errors.New("denied group")
				}
				if ctx.Value(subject{}) == "limited" && (slices.Contains(a.Filters, "customer_id") || slices.Contains(a.Fields(), "customer_id")) {
					return engine.Grant{}, errors.New("denied")
				}
				return engine.Grant{Tenant: "a"}, nil
			}
			crm, err := engine.New(t.Context(), customers, sqlite.Dialect{}, engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "customers", Tenant: "tenant", Fields: []string{"id", "name"}, References: map[string]string{"orders": "id"}}}})
			if err != nil {
				t.Fatal(err)
			}
			sales, err := engine.New(t.Context(), orders, tc.d, engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "orders", Tenant: "tenant", Fields: []string{"id", "customer_id", "amount", "placed_at"}, Groups: []string{"placed_at"}, Sums: []string{"amount"}, References: map[string]string{"customer": "customer_id"}}}})
			if err != nil {
				t.Fatal(err)
			}
			cfg := f.config
			cfg.Services = []gateway.Service{{Name: "crm", Local: crm}, {Name: "sales", URL: f.serve("sales", sales)}}
			cfg.Relations = map[string]string{"crm.Customers.orders": "sales.Orders.customerId[]", "sales.Orders.customer": "crm.Customers.id"}
			transport := cfg.Transport
			cfg.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Context().Value(subject{}) == "offline" {
					return nil, errors.New("sales offline")
				}
				return transport.RoundTrip(r)
			})
			h, err := gateway.Compose(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			checkGuide(t, h, "PeakMonth")
			gotOffline := request(t, h, "offline", `{healthy:customers(id:10){name} broken:customers(orderBy:{id:asc}){history:orders{id}}}`, nil)
			if !strings.Contains(gotOffline, `"healthy":[{"name":"Alice"}]`) || !strings.Contains(gotOffline, `"broken":null`) || strings.Count(gotOffline, `"code":"SERVICE_UNAVAILABLE"`) != 3 {
				t.Fatal(gotOffline)
			}
			for i := range 3 {
				if !strings.Contains(gotOffline, `"path":["broken",`+strconv.Itoa(i)+`,"history"]`) {
					t.Fatal(gotOffline)
				}
			}
			checkJoinedCursors(t, h, orders, tc.d.Bind(1))
			// The second selection uses the first generated filter's name. A
			// document split must carry only the variables of each half.
			for _, tc := range []struct {
				width int
				calls int64
			}{{1, 1}, {5600, 2}} {
				alias := strings.Repeat("x", tc.width)
				const pages = `query Duo($skip:Int!, $joinWhere0:Int!){
                  customers(orderBy:{id:asc}){
                    first:orders(orderBy:{id:asc},limit:1,offset:$skip){value:id}
                    last:orders(orderBy:{id:desc},limit:$joinWhere0){value:id}
                  }
                }`
				f.httpCalls.Store(0)
				got := request(t, h, "staff", strings.ReplaceAll(pages, "value:", alias+":"), map[string]any{"skip": 1, "joinWhere0": 1})
				got = strings.ReplaceAll(got, alias, `value`)
				if n := f.httpCalls.Load(); n != tc.calls || strings.Contains(got, "errors") || !strings.Contains(got, `"customers":[{"first":[{"value":"2"}],"last":[{"value":"2"}]},{"first":[{"value":"4"}],"last":[{"value":"8"}]},{"first":[],"last":[]}]`) {
					t.Fatalf("HTTP=%d %.500s", n, got)
				}
			}
			const doc = `query Purchases($joinWhere0:Int!,$skip:Int!,$filter:OrdersWhere){
 customers(orderBy:{id:asc}){id
 top:orders(where:$filter,orderBy:{amount:desc},limit:$joinWhere0,offset:$skip){id customer{name}}
 totals:orders{countRows sumAmount}
 }}`
			// A caller filtering the foreign key cannot replace the per-parent predicate.
			var key any = 10
			if tc.driver == "sqlite" {
				key = "10"
			} // SQLite INTEGER uses a lossless String comparison.
			scoped := request(t, h, "staff", `query Scoped($where:OrdersWhere!){customers(orderBy:{id:asc}){orders(where:$where,orderBy:{id:asc}){id}}}`, map[string]any{"where": map[string]any{"customerId": map[string]any{"eq": key}}})
			if !strings.Contains(scoped, `"customers":[{"orders":[{"id":"1"},{"id":"2"}]},{"orders":[]},{"orders":[]}]`) || strings.Contains(scoped, "errors") {
				t.Fatal(scoped)
			}
			const report = `query Monthly($tz:String!, $period:OrdersTimeBucket!, $w:OrdersWhere!){
 customers(orderBy:{id:asc}){orders(bucket:$period,timeZone:$tz,where:$w,orderBy:{sumAmount:desc}){
 month:placedAt sumAmount countRows
 }}}`
			filter := map[string]any{"placedAt": map[string]any{"gte": "2024-02-29", "lt": "2024-03-01"}}
			params := map[string]any{"tz": "Asia/Shanghai", "period": map[string]any{"placedAt": "month"}, "w": filter}
			type month struct{ Month, SumAmount, CountRows string }
			var monthly struct {
				Data   struct{ Customers []struct{ Orders []month } }
				Errors []any
			}
			checkReport := func(extra string) {
				t.Helper()
				f.httpCalls.Store(0)
				got := request(t, h, "staff", report, params)
				if n := f.httpCalls.Load(); n != 1 {
					t.Fatalf("expected one remote request, got %d: %s", n, got)
				}
				if json.Unmarshal([]byte(got), &monthly) != nil || len(monthly.Errors) != 0 || len(monthly.Data.Customers) != 3 {
					t.Fatal(got)
				}
				for i, c := range monthly.Data.Customers {
					rows, err := orders.Query("SELECT CASE WHEN placed_at<'2024-02-29 16:00:00' THEN '2024-02' ELSE '2024-03' END, SUM(amount), COUNT(*) FROM orders WHERE tenant='a' AND customer_id="+tc.d.Bind(1)+" "+extra+" GROUP BY 1 ORDER BY SUM(amount) DESC", 10+i)
					if err != nil {
						t.Fatal(err)
					}
					want := []month{}
					for rows.Next() {
						var m month
						if err := rows.Scan(&m.Month, &m.SumAmount, &m.CountRows); err != nil {
							t.Fatal(err)
						}
						want = append(want, m)
					}
					rows.Close()
					if rows.Err() != nil || !reflect.DeepEqual(c.Orders, want) {
						t.Fatal(got, i, want, rows.Err())
					}
				}
			}
			const dateRange = "AND placed_at>='2024-02-29' AND placed_at<'2024-03-01'"
			checkReport(dateRange)
			const literal = `{customers(orderBy:{id:asc}){orders(where:{placedAt:{gte:"2024-02-29",lt:"2024-03-01"}},bucket:{placedAt:month},timeZone:"Asia/Shanghai",orderBy:{sumAmount:desc},limit:1){placedAt sumAmount}}}`
			if got := request(t, h, "staff", literal, nil); !strings.Contains(got, `"customers":[{"orders":[{"placedAt":"2024-03","sumAmount":"7"}]},{"orders":[{"placedAt":"2024-03","sumAmount":"9"}]},{"orders":[]}]`) || strings.Contains(got, "errors") {
				t.Fatal(got)
			}
			filter["customerId"] = map[string]any{"eq": key}
			filter["and"] = []any{map[string]any{"amount": map[string]any{"gte": 5}}}
			const customerFilter = " AND customer_id=10 AND amount>=5"
			checkReport(dateRange + customerFilter)
			if got := request(t, h, "restricted", report, params); !strings.Contains(got, "errors") {
				t.Fatal(got)
			}
			delete(filter, "placedAt")
			checkReport(customerFilter)
			params["tz"] = "America/New_York"
			if got := request(t, h, "staff", report, params); !strings.Contains(got, "errors") {
				t.Fatal(got)
			}
			type customer struct{ Name string }
			type item struct {
				ID       string
				Customer customer
			}
			type total struct {
				CountRows string
				SumAmount *string
			}
			type result struct {
				ID     string
				Top    []item
				Totals []total
			}
			for _, offset := range []int{0, 1} {
				vars := map[string]any{"joinWhere0": 1, "skip": offset, "filter": map[string]any{"amount": map[string]any{"gte": 3}}}
				f.httpCalls.Store(0)
				got := request(t, h, "staff", doc, vars)
				if n := f.httpCalls.Load(); n != 1 {
					t.Fatalf("page and totals: HTTP=%d: %s", n, got)
				}
				var resp struct {
					Data   struct{ Customers []result }
					Errors []any
				}
				if json.Unmarshal([]byte(got), &resp) != nil || len(resp.Errors) != 0 {
					t.Fatal(got)
				}
				var want []result
				for _, id := range []string{"10", "11", "12"} {
					r := result{ID: id, Top: []item{}, Totals: make([]total, 1)}
					var name string
					if err := customers.QueryRow("SELECT name FROM customers WHERE id=? AND tenant='a'", id).Scan(&name); err != nil {
						t.Fatal(err)
					}
					where := " FROM orders WHERE tenant='a' AND customer_id=" + tc.d.Bind(1)
					if err := orders.QueryRow("SELECT COUNT(*), SUM(amount)"+where, id).Scan(&r.Totals[0].CountRows, &r.Totals[0].SumAmount); err != nil {
						t.Fatal(err)
					}
					rows, err := orders.Query("SELECT id"+where+" AND amount>=3 ORDER BY amount DESC LIMIT 1 OFFSET "+tc.d.Bind(2), id, offset)
					if err != nil {
						t.Fatal(err)
					}
					for rows.Next() {
						var key string
						if err = rows.Scan(&key); err != nil {
							t.Fatal(err)
						}
						r.Top = append(r.Top, item{key, customer{name}})
					}
					rows.Close()
					if err = rows.Err(); err != nil {
						t.Fatal(err)
					}
					want = append(want, r)
				}
				if !reflect.DeepEqual(resp.Data.Customers, want) {
					b, _ := json.Marshal(want)
					t.Fatalf("got %s want %s", got, b)
				}
				if got = request(t, h, "limited", doc, vars); !strings.Contains(got, "errors") {
					t.Fatal(got)
				}
			}
		})
	}
}

func checkJoinedCursors(t *testing.T, h http.Handler, db *sql.DB, bind string) {
	t.Helper()
	const doc = `query Page($id:ID!, $after:ID, $before:ID) {
 customers(id:$id){orders(orderBy:{amount:desc},limit:1,after:$after,before:$before){id cursor}}
 }`
	var expected [2][2]string
	for i := range expected {
		for j := range expected[i] {
			if err := db.QueryRow("SELECT id FROM orders WHERE tenant='a' AND customer_id="+bind+" ORDER BY amount DESC,id LIMIT 1 OFFSET "+strconv.Itoa(j), 10+i).Scan(&expected[i][j]); err != nil {
				t.Fatal(err)
			}
		}
	}
	page := func(id int, after, before any, want string) string {
		t.Helper()
		got := request(t, h, "staff", doc, map[string]any{"id": id, "after": after, "before": before})
		type item struct{ ID, Cursor string }
		var resp struct {
			Data   struct{ Customers []struct{ Orders []item } }
			Errors []any
		}
		if json.Unmarshal([]byte(got), &resp) != nil || len(resp.Errors) != 0 || len(resp.Data.Customers) != 1 {
			t.Fatal(got)
		}
		rows := resp.Data.Customers[0].Orders
		if len(rows) != 1 || rows[0].ID != want || rows[0].Cursor == "" {
			t.Fatal(got, want)
		}
		return rows[0].Cursor
	}
	first := page(10, nil, nil, expected[0][0])
	next := page(10, first, nil, expected[0][1])
	if prev := page(10, nil, next, expected[0][0]); prev != first {
		t.Fatal("unstable cursor")
	}
	if got := request(t, h, "staff", `{customers(orderBy:{id:asc}){orders(after:1,limit:1){id}}}`, nil); !strings.Contains(got, `"customers":[{"orders":[{"id":"2"}]},{"orders":[{"id":"3"}]},{"orders":[]}]`) || strings.Contains(got, "errors") {
		t.Fatal(got)
	}
	other := page(11, nil, nil, expected[1][0])
	for _, test := range []struct {
		q  string
		id int
	}{
		{doc, 11},
		{strings.Replace(doc, "amount:desc", "amount:asc", 1), 10},
		{strings.Replace(doc, "limit:1", "where:{amount:{gte:1}},limit:1", 1), 10},
	} {
		if got := request(t, h, "staff", test.q, map[string]any{"id": test.id, "after": first}); !strings.Contains(got, "errors") {
			t.Fatal(got)
		}
	}
	const both = `query Next($a:ID!, $b:ID!){
 a:customers(id:10){orders(orderBy:{amount:desc},limit:1,after:$a){id}}
 b:customers(id:11){orders(orderBy:{amount:desc},limit:1,after:$b){id}}
 }`
	got := request(t, h, "staff", both, map[string]any{"a": first, "b": other})
	if strings.Contains(got, "errors") || !strings.Contains(got, `"a":[{"orders":[{"id":"`+expected[0][1]+`"}]}]`) || !strings.Contains(got, `"b":[{"orders":[{"id":"`+expected[1][1]+`"}]}]`) {
		t.Fatal(got)
	}
}

func collectionGateway(t testing.TB) (*fixture, http.Handler) {
	t.Helper()
	f := setup(t, true)
	f.populate(t)
	build := func(table, name string, fields []string, refs map[string]string) *engine.Engine {
		e, err := engine.New(t.Context(), f.db[name], sqlite.Dialect{}, engine.Config{
			Resources: []engine.Resource{{Table: table, Tenant: "tenant", Fields: fields, References: refs}},
			Policy:    func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "a"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	crm := build("customers", "Customer", []string{"id", "name"}, map[string]string{"orders": "id"})
	orders := build("orders", "Order", []string{"id", "customer_id"}, nil)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.httpCalls.Add(1)
		orders.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	h, err := gateway.Compose(t.Context(), gateway.Config{Services: []gateway.Service{{Name: "crm", Local: crm}, {Name: "sales", URL: srv.URL}}, Transport: srv.Client().Transport, Relations: map[string]string{"crm.Customers.orders": "sales.Orders.customerId[]"}})
	if err != nil {
		t.Fatal(err)
	}
	meta := request(t, h, "staff", `{__type(name:"Customers"){fields{name args{name type{name}} type{kind ofType{kind}}}}}`, nil)
	if strings.Contains(meta, `"name":"search"`) || strings.Contains(meta, `"name":"bucket"`) || strings.Contains(meta, `"name":"timeZone"`) {
		t.Fatal(meta)
	}
	for _, key := range []string{"orders", "OrdersWhere", "limit", "orderBy", "offset", "LIST"} {
		if !strings.Contains(meta, key) {
			t.Fatal(meta)
		}
	}
	return f, h
}

func collectionPage(t testing.TB) func(string, int64) {
	f, h := collectionGateway(t)
	return func(extra string, calls int64) {
		f.selects.Store(0)
		f.httpCalls.Store(0)
		got := request(t, h, "staff", `{customers(limit:100,after:99){orders(limit:1,orderBy:{id:desc}){id `+extra+`}}}`, nil)
		if strings.Contains(got, "errors") || strings.Count(got, `"orders":[]`) != 60 || strings.Count(got, `"id":`) != 40 || f.selects.Load() != calls+1 || f.httpCalls.Load() != calls {
			t.Fatalf("SQL=%d HTTP=%d %.240s", f.selects.Load(), f.httpCalls.Load(), got)
		}
		if extra != "" {
			var resp struct {
				Data struct {
					Customers []struct{ Orders []struct{ ID string } }
				}
			}
			if json.Unmarshal([]byte(got), &resp) != nil || len(resp.Data.Customers) != 100 {
				t.Fatal("invalid customer page")
			}
			for i, c := range resp.Data.Customers {
				if i >= 40 {
					if len(c.Orders) != 0 {
						t.Fatal(i, c)
					}
					continue
				}
				if len(c.Orders) != 1 || c.Orders[0].ID != strconv.Itoa(160+(i+20)%40) {
					t.Fatal(i, c)
				}
			}
		}
	}
}

func TestCollectionPage(t *testing.T) {
	run := collectionPage(t)
	run("", 2)
	run(strings.Repeat("wide", 200)+":id", 4)
}
func BenchmarkCollectionPage(b *testing.B) {
	run := collectionPage(b)
	for b.Loop() {
		run("", 2)
	}
}

func TestCollectionAliasBatches(t *testing.T) {
	f, h := collectionGateway(t)
	// The first request holds all 30 first pages and 20 last pages.
	// The remaining 10 pages must keep their alias and drop $start.
	const doc = `query Edges($start:Int!, $joinWhere0:Int!, $both:Boolean!) {
   customers(limit:30,after:99) {
     first:orders(limit:1,orderBy:{id:asc},offset:$start){id}
     last:orders(limit:$joinWhere0,orderBy:{id:desc}) @include(if:$both){id}
   }
 }`
	for _, both := range []bool{true, false, true} {
		f.selects.Store(0)
		f.httpCalls.Store(0)
		got := request(t, h, "staff", doc, map[string]any{"start": 0, "joinWhere0": 1, "both": both})
		var resp struct {
			Data struct {
				Customers []struct{ First, Last []struct{ ID string } }
			}
			Errors []any
		}
		calls := int64(1)
		if both {
			calls++
		}
		if json.Unmarshal([]byte(got), &resp) != nil || len(resp.Errors) != 0 || len(resp.Data.Customers) != 30 || f.httpCalls.Load() != calls || f.selects.Load() != calls+1 {
			t.Fatalf("HTTP=%d SQL=%d %.250s", f.httpCalls.Load(), f.selects.Load(), got)
		}
		for i, row := range resp.Data.Customers {
			if len(row.First) != 1 || row.First[0].ID != strconv.Itoa(100+i) {
				t.Fatal(i, row)
			}
			if !both {
				if row.Last != nil {
					t.Fatal(i, row)
				}
				continue
			}
			last := 100 + i
			for last+40 < 200 {
				last += 40
			}
			if len(row.Last) != 1 || row.Last[0].ID != strconv.Itoa(last) {
				t.Fatal(i, row)
			}
		}
	}
}

func BenchmarkCollectionAliases(b *testing.B) {
	f, h := collectionGateway(b)
	const doc = `{customers(limit:20,after:99){
    first:orders(limit:1,orderBy:{id:asc}){id}
    last:orders(limit:1,orderBy:{id:desc}){id}
 }}`
	b.ReportAllocs()
	f.httpCalls.Store(0)
	f.selects.Store(0)
	for b.Loop() {
		got := request(b, h, "staff", doc, nil)
		if strings.Contains(got, "errors") || strings.Count(got, `"id":`) != 40 {
			b.Fatal(got)
		}
	}
	b.ReportMetric(float64(f.httpCalls.Load())/float64(b.N), "HTTP/op")
	b.ReportMetric(float64(f.selects.Load())/float64(b.N), "SQL/op")
}
