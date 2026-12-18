package gateway_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	"github.com/golang-jwt/jwt/v5"
	sqlite3 "github.com/mattn/go-sqlite3"
	"github.com/nautilus/graphql"
)

type subject struct{}

var drivers atomic.Int64

type fixture struct {
	config             gateway.Config
	httpCalls, selects atomic.Int64
	orders, customers  *engine.Engine
	remoteOrders       string
	serve              func(string, *engine.Engine) string
	db                 map[string]*sql.DB
}

type countDriver struct{ count *atomic.Int64 }

func (my countDriver) Open(name string) (driver.Conn, error) {
	c, err := (&sqlite3.SQLiteDriver{}).Open(name)
	if err != nil {
		return nil, err
	}
	return countConn{c.(*sqlite3.SQLiteConn), my.count}, nil
}

type countConn struct {
	*sqlite3.SQLiteConn
	count *atomic.Int64
}

func (my countConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	my.count.Add(1)
	return my.SQLiteConn.QueryContext(ctx, query, args)
}
func setup(t testing.TB, multi bool) *fixture {
	t.Helper()
	f := &fixture{db: map[string]*sql.DB{}}
	driver := fmt.Sprintf("gateway-%d", drivers.Add(1))
	sql.Register(driver, countDriver{&f.selects})
	build := func(r engine.Resource, ddl string) *engine.Engine {
		db, err := sql.Open(driver, ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		f.db[r.Name] = db
		t.Cleanup(func() { db.Close() })
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
		if multi {
			r.Tenant = "tenant"
		}
		e, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{r}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			user, _ := ctx.Value(subject{}).(string)
			if user == "" || user == "schema" || slices.Contains(a.Fields, "phone") || user == "limited" && slices.Contains(a.Fields, "customer") {
				return engine.Grant{}, errors.New("denied")
			}
			tenant := ""
			if multi {
				tenant = "a"
			}
			return engine.Grant{Tenant: tenant}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	f.orders = build(engine.Resource{Name: "Order", Table: "orders", Fields: []string{"id"}, References: map[string]string{"customer": "customer_id"}}, `CREATE TABLE orders(id INTEGER PRIMARY KEY, customer_id INTEGER,tenant TEXT);
 INSERT INTO orders VALUES(1,10,'a'),(2,10,'a'),(3,20,'a'),(4,10,'b')`)
	f.customers = build(engine.Resource{Name: "Customer", Table: "customers", Fields: []string{"id", "name", "phone"}, References: map[string]string{"purchase": "purchase_id"}}, `CREATE TABLE customers(id INTEGER PRIMARY KEY,name TEXT,phone TEXT,tenant TEXT,purchase_id INTEGER);
 INSERT INTO customers VALUES(10,'Alice','123','a',1),(20,'Bob','456','b',4)`)
	secret := make([]byte, 32)
	rand.Read(secret)
	pool := x509.NewCertPool()
	f.serve = func(service string, e *engine.Engine) string {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, err := jwt.Parse(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), func(*jwt.Token) (any, error) { return secret, nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired(), jwt.WithIssuer("test"), jwt.WithAudience(service))
			if err != nil {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			user, _ := token.Claims.GetSubject()
			if user == "slow" {
				io.Copy(io.Discard, r.Body)
				<-r.Context().Done()
				return
			}
			if user != "schema" {
				f.httpCalls.Add(1)
			}
			e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), subject{}, user)))
		}))
		t.Cleanup(srv.Close)
		pool.AddCert(srv.Certificate())
		return srv.URL
	}
	crm := f.serve("crm", f.customers)
	f.remoteOrders = f.serve("orders", f.orders)
	transport := &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}}
	t.Cleanup(transport.CloseIdleConnections)
	f.config = gateway.Config{Services: []gateway.Service{{Name: "orders", Local: f.orders}, {Name: "crm", URL: crm}}, Relations: map[string]string{"orders.Orders.customer": "crm.Customers.id"}, Transport: transport, Token: func(ctx context.Context, service string, schema bool) (string, error) {
		user, _ := ctx.Value(subject{}).(string)
		if schema {
			user = "schema"
		}
		exp := time.Now().Add(time.Minute)
		if user == "expired" {
			exp = time.Now().Add(-time.Minute)
		}
		if user == "wrong" {
			service = "other"
		}
		return jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{Subject: user, Issuer: "test", Audience: jwt.ClaimStrings{service}, ExpiresAt: jwt.NewNumericDate(exp)}).SignedString(secret)
	}}
	return f
}
func request(t testing.TB, h http.Handler, user any, doc string, vars map[string]any) string {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"query": doc, "variables": vars})
	req := httptest.NewRequest("POST", "/", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req.WithContext(context.WithValue(req.Context(), subject{}, user)))
	return w.Body.String()
}
func TestJoinedAccess(t *testing.T) {
	for _, multi := range []bool{false, true} {
		t.Run(fmt.Sprint(multi), func(t *testing.T) {
			f := setup(t, multi)
			h, err := gateway.Compose(t.Context(), f.config)
			if err != nil {
				t.Fatal(err)
			}
			const query = `query Page($show:Boolean!){orders:orders{ id buyer:customer @include(if:$show){ ...Contact } }} fragment Contact on Customers {label:name}`
			f.selects.Store(0)
			got := request(t, h, "staff", query, map[string]any{"show": true})
			if strings.Contains(got, "errors") || strings.Count(got, "Alice") < 2 || strings.Contains(got, "Bob") == multi || f.httpCalls.Load() != 1 || f.selects.Load() != 2 {
				t.Fatalf("calls=%d SQL=%d: %s", f.httpCalls.Load(), f.selects.Load(), got)
			}
			if multi && !strings.Contains(got, `"buyer":null`) {
				t.Fatal(got)
			}
			got = request(t, h, "staff", query, map[string]any{"show": false})
			if strings.Contains(got, "buyer") || strings.Contains(got, "errors") || f.httpCalls.Load() != 1 {
				t.Fatal(got)
			}
			for _, test := range []struct{ user, doc string }{{"limited", "{orders{customer{name}}}"}, {"staff", "{orders{customer{phone}}}"}, {"expired", "{orders{customer{name}}}"}, {"wrong", "{orders{customer{name}}}"}} {
				before := f.httpCalls.Load()
				got := request(t, h, test.user, test.doc, nil)
				if !strings.Contains(got, "errors") || strings.Contains(got, "Alice") || test.user == "limited" && f.httpCalls.Load() != before {
					t.Fatal(test.user, got)
				}
			}
			for _, h := range []http.Handler{f.customers, h} {
				if got := request(t, h, "staff", "{customers{phone}}", nil); !strings.Contains(got, "errors") {
					t.Fatal(got)
				}
			}
			intro := `{__type(name:"Orders"){fields{name}}}`
			if !strings.Contains(request(t, h, "staff", intro, nil), `"name":"customer"`) || strings.Contains(request(t, f.orders, "staff", intro, nil), `"name":"customer"`) {
				t.Fatal("incorrect composed introspection")
			}
		})
	}
}
func (my *fixture) populate(t testing.TB) {
	t.Helper()
	for resource, statement := range map[string]string{
		"Order":    "INSERT INTO orders SELECT 100+i,100+(i%40),'a' FROM n",
		"Customer": "INSERT INTO customers SELECT 100+i,'bulk',NULL,'a',NULL FROM n",
	} {
		if _, err := my.db[resource].Exec("WITH RECURSIVE n(i) AS (VALUES(0) UNION ALL SELECT i+1 FROM n WHERE i<99) " + statement); err != nil {
			t.Fatal(err)
		}
	}
}
func TestHundredOrders(t *testing.T) {
	f := setup(t, true)
	f.populate(t)
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	f.selects.Store(0)
	got := request(t, h, "staff", "{orders(limit:100,after:99){customer{name}}}", nil)
	if strings.Count(got, "bulk") != 100 || f.httpCalls.Load() != 1 || f.selects.Load() != 2 {
		t.Fatalf("calls=%d SQL=%d: %s", f.httpCalls.Load(), f.selects.Load(), got)
	}
}
func BenchmarkJoin(b *testing.B) {
	f := setup(b, true)
	f.populate(b)
	h, err := gateway.Compose(b.Context(), f.config)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if got := request(b, h, "staff", "{orders(limit:100,after:99){customer{name}}}", nil); strings.Contains(got, "errors") {
			b.Fatal(got)
		}
	}
}

func TestRemoteChain(t *testing.T) {
	f := setup(t, true)
	f.config.Services[0] = gateway.Service{Name: "orders", URL: f.remoteOrders}
	f.config.Relations["crm.Customers.purchase"] = "orders.Orders.id"
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(h)
	defer server.Close()
	var full graphql.IntrospectionQueryResult
	q := graphql.NewSingleRequestQueryer(server.URL).WithHTTPClient(server.Client())
	if err := q.Query(t.Context(), &graphql.QueryInput{Query: graphql.IntrospectionQuery}, &full); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, typ := range full.Schema.Types {
		if typ.Name == "Orders" {
			for _, field := range typ.Fields {
				if field.Name == "customer" && field.Type.Name == "Customers" {
					found = true
				}
			}
		}
	}
	if !found {
		t.Fatal("full introspection missing customer")
	}
	upstream := gateway.Config{Services: []gateway.Service{{Name: "combined", URL: server.URL}}, Transport: server.Client().Transport}
	if _, err := gateway.Compose(t.Context(), upstream); err != nil {
		t.Fatal(err)
	}
	f.selects.Store(0)
	got := request(t, h, "staff", "{orders{customer{name purchase{id}}}}", nil)
	if strings.Contains(got, "errors") || !strings.Contains(got, `"purchase":{"id":"1"}`) || f.httpCalls.Load() != 3 || f.selects.Load() != 3 {
		t.Fatalf("calls=%d SQL=%d: %s", f.httpCalls.Load(), f.selects.Load(), got)
	}
	const filtered = `query Buyer($name:String!, $order:OrdersWhere){
		orders { buyer:customer(where:{name:{eq:$name}}){joinKey:name prior:purchase(where:$order){id}}}
	}`
	for _, test := range []struct {
		name, id, match string
		calls           int64
	}{
		{"Alice", "1", `"prior":{"id":"1"}`, 3},
		{"Alice", "2", `"prior":null`, 3},
		{"Bob", "1", `"buyer":null`, 2},
	} {
		f.httpCalls.Store(0)
		f.selects.Store(0)
		got := request(t, h, "staff", filtered, map[string]any{"name": test.name, "order": map[string]any{"id": map[string]any{"eq": test.id}}})
		parents := 2
		if test.calls == 2 {
			parents = 3
		}
		if strings.Contains(got, "errors") || strings.Count(got, test.match) != parents || f.selects.Load() != test.calls || f.httpCalls.Load() != test.calls {
			t.Fatalf("calls=%d SQL=%d: %s", f.httpCalls.Load(), f.selects.Load(), got)
		}
	}
	for _, service := range []string{"orders", "crm"} {
		cfg := f.config
		cfg.Relations = maps.Clone(cfg.Relations)
		cfg.Relations["orders.Orders.customer"] = service + ".Customers.bad"
		if _, err := gateway.Compose(t.Context(), cfg); err == nil {
			t.Fatal("accepted missing target key")
		}
	}
}

func TestParallelJoin(t *testing.T) {
	f := setup(t, true)
	h, err := gateway.Compose(t.Context(), f.config)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 10 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			name, want := "Alice", `"joinKey":"Alice"`
			if i%2 == 1 {
				name, want = "Bob", `"customer":null`
			}
			got := request(t, h, "staff", `query Find($name:String!){orders(id:1){customer(where:{name:{eq:$name}}){joinKey:name}}}`, map[string]any{"name": name})
			if strings.Contains(got, "errors") || !strings.Contains(got, want) {
				t.Fatal(got)
			}
		})
	}
}

func TestSubscriptionSQLCount(t *testing.T) {
	var selects atomic.Int64
	driver := fmt.Sprintf("subscription-%d", drivers.Add(1))
	sql.Register(driver, countDriver{&selects})
	db, err := sql.Open(driver, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE parents(id INTEGER PRIMARY KEY); CREATE TABLE children(id INTEGER PRIMARY KEY,parent_id INTEGER REFERENCES parents); INSERT INTO parents VALUES (1)"); err != nil {
		t.Fatal(err)
	}
	// Release each snapshot separately so an extra timer tick cannot skew the count.
	ticks := make(chan struct{}, 1)
	cfg := engine.Config{Refresh: 10 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if a.Resource == "Parent" {
			select {
			case <-ticks:
			case <-ctx.Done():
				return engine.Grant{}, ctx.Err()
			}
		}
		return engine.Grant{}, nil
	}}
	e, err := engine.New(t.Context(), db, sqlite.Dialect{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	selects.Store(0)
	stream, err := e.Subscribe(ctx, `subscription{parents{id children{id}}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 2; i++ {
		ticks <- struct{}{}
		select {
		case event := <-stream:
			if event == nil || len(event.Errors) > 0 {
				t.Fatal(event)
			}
			row := event.Data.(map[string]any)["parents"].([]any)[0].(map[string]any)
			if len(row["children"].([]any)) != i-1 || selects.Load() != int64(i) {
				t.Fatal(row, selects.Load())
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if i == 1 {
			if _, err := db.Exec("INSERT INTO children VALUES(1,1)"); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func BenchmarkJoinedAliases(b *testing.B) {
	benchmarkJoinedAliases(b, `{orders(limit:100,after:99){buyer:customer{name} match:customer(where:{name:{eq:"bulk"}}){id}}}`, nil)
}
func BenchmarkJoinedVariables(b *testing.B) {
	benchmarkJoinedAliases(b, `query($filter:CustomersWhere!){orders(limit:100,after:99){buyer:customer{name} match:customer(where:$filter){id}}}`, map[string]any{"filter": map[string]any{"name": map[string]any{"eq": "bulk"}}})
}
func benchmarkJoinedAliases(b *testing.B, doc string, vars map[string]any) {
	f := setup(b, true)
	f.populate(b)
	h, err := gateway.Compose(b.Context(), f.config)
	if err != nil {
		b.Fatal(err)
	}
	f.selects.Store(0)
	f.httpCalls.Store(0)
	b.ReportAllocs()
	for b.Loop() {
		got := request(b, h, "staff", doc, vars)
		if strings.Contains(got, "errors") || strings.Count(got, "bulk") != 100 || strings.Count(got, `"match":{"id"`) != 100 {
			b.Fatal(got)
		}
	}
	if f.httpCalls.Load() != int64(b.N) || f.selects.Load() != 2*int64(b.N) {
		b.Fatal(f.httpCalls.Load(), f.selects.Load(), b.N)
	}
	b.ReportMetric(float64(f.httpCalls.Load())/float64(b.N), "HTTP/op")
	b.ReportMetric(float64(f.selects.Load())/float64(b.N), "SQL/op")
}
