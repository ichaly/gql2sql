package gateway_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/auth"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
)

func TestCasbinPolicy(t *testing.T) {
	m, err := model.NewModelFromString(auth.Model)
	if err != nil {
		t.Fatal(err)
	}
	e, err := casbin.NewSyncedEnforcer(m)
	if err != nil {
		t.Fatal(err)
	}
	const dom = "tenant:A"
	if _, err = e.AddGroupingPolicy("user:alice", "role:sales", dom); err != nil {
		t.Fatal(err)
	}
	allow := func(object, action string) {
		t.Helper()
		if _, err := e.AddPolicy("role:sales", dom, object, action); err != nil {
			t.Fatal(err)
		}
	}
	for _, rule := range [][2]string{
		{"orders.Order", "list"}, {"orders.Order", "stats"}, {"orders.Order", "update"},
		{"orders.Order.customer", "read"}, {"orders.Order.customerKey", "read"}, {"orders.Order.customer_id", "read"}, {"orders.Order.id", "filter"},
		{"crm.Customer", "list"}, {"crm.Customer.id", "filter"}, {"crm.Customer.id", "read"}, {"crm.Customer.name", "read"},
	} {
		allow(rule[0], rule[1])
	}
	c := auth.Config{Enforcer: e, Identify: func(ctx context.Context) (auth.Identity, error) {
		id, _ := ctx.Value(subject{}).(auth.Identity)
		return id, nil
	}, Scope: func(_ context.Context, id auth.Identity, module string, _ engine.Access) (map[string]any, error) {
		if module == "orders" {
			return map[string]any{"owner": id.User}, nil
		}
		return nil, nil
	}}
	ctx := context.WithValue(t.Context(), subject{}, auth.Identity{User: "alice", Tenant: "A"})
	build := func(module, ddl string, r engine.Resource) *engine.Engine {
		t.Helper()
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		if _, err = db.Exec(ddl); err != nil {
			t.Fatal(err)
		}
		p, err := c.Policy(module)
		if err != nil {
			t.Fatal(err)
		}
		eng, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{r}, Policy: p})
		if err != nil {
			t.Fatal(err)
		}
		return eng
	}
	orders := build("orders", `CREATE TABLE orders(id INTEGER PRIMARY KEY, tenant TEXT, owner TEXT, customer_id INTEGER, amount SMALLINT);
 INSERT INTO orders VALUES(1,'A','alice',1,5),(2,'A','other',2,5),(3,'B','alice',2,5)`, engine.Resource{Name: "Order", Table: "orders", Tenant: "tenant", Fields: []string{"id", "amount"}, Writable: []string{"amount"}, Sums: []string{"amount"}, References: map[string]string{"customer": "customer_id"}})
	crm := build("crm", `CREATE TABLE customers(id INTEGER PRIMARY KEY, tenant TEXT, name TEXT);
 INSERT INTO customers VALUES(1,'A','visible'),(2,'A','hidden')`, engine.Resource{Name: "Customer", Table: "customers", Tenant: "tenant", Fields: []string{"id", "name"}})
	h, err := gateway.Compose(ctx, gateway.Config{Services: []gateway.Service{{Name: "orders", Local: orders}, {Name: "crm", Local: crm}}, Relations: map[string]string{"orders.Orders.customer": "crm.Customers.id"}})
	if err != nil {
		t.Fatal(err)
	}
	query := func() string {
		return request(t, h, auth.Identity{User: "alice", Tenant: "A"}, "{orders{customer{name}}}", nil)
	}
	if got := query(); !strings.Contains(got, "visible") || strings.Contains(got, "hidden") || strings.Contains(got, "errors") {
		t.Fatal(got)
	}
	if _, err := e.RemovePolicy("role:sales", dom, "crm.Customer.name", "read"); err != nil {
		t.Fatal(err)
	}
	if got := query(); !strings.Contains(got, "errors") || strings.Contains(got, "visible") {
		t.Fatal(got)
	}
	check := func(doc string, want bool) {
		t.Helper()
		r := orders.Execute(ctx, doc, "", nil)
		if (len(r.Errors) == 0) != want {
			t.Fatalf("%s: %+v", doc, r)
		}
	}
	allow("orders.Order.amount", "filter")
	check("{orders(where:{amount:{eq:5}}){__typename}}", true)
	check("{orders(where:{amount:{eq:5}}){amount}}", false)
	check("{orders{sumAmount}}", false)
	check("mutation{orders(update:{amount:7},where:{id:{eq:1}}){__typename}}", false)
	allow("orders.Order.amount", "aggregate")
	check("{orders{sumAmount}}", true)
	allow("orders.Order.amount", "write")
	check("mutation{orders(update:{amount:7},where:{id:{eq:1}}){__typename}}", true)
	p, _ := c.Policy("orders")
	for _, id := range []auth.Identity{{User: "alice"}, {User: "alice", Tenant: "B"}, {Tenant: "A"}, {User: "role:sales", Tenant: "A"}} {
		if _, err := p(context.WithValue(ctx, subject{}, id), engine.Access{Resource: "Order", Action: "list"}); err == nil {
			t.Fatal("unexpected grant", id)
		}
	}
	if _, err := p(ctx, engine.Access{Resource: "Order", Action: "list", Custom: true}); err == nil {
		t.Fatal("custom action inherited list permission")
	}
	if _, err = e.AddGroupingPolicy("user:alice", "role:sales", "single"); err != nil {
		t.Fatal(err)
	}
	if _, err = e.AddPolicy("role:sales", "single", "orders.Order", "list"); err != nil {
		t.Fatal(err)
	}
	grant, err := p(context.WithValue(ctx, subject{}, auth.Identity{User: "alice"}), engine.Access{Resource: "Order", Action: "list"})
	if err != nil || grant.Tenant != "" {
		t.Fatal(grant, err)
	}
}

func BenchmarkCasbinPolicy(b *testing.B) {
	m, err := model.NewModelFromString(auth.Model)
	if err != nil {
		b.Fatal(err)
	}
	e, err := casbin.NewSyncedEnforcer(m)
	if err != nil {
		b.Fatal(err)
	}
	if _, err = e.AddGroupingPolicy("user:alice", "role:sales", "single"); err != nil {
		b.Fatal(err)
	}
	if _, err = e.AddPolicies([][]string{
		{"role:sales", "single", "crm.Customer", "list"},
		{"role:sales", "single", "crm.Customer.id", "read"},
		{"role:sales", "single", "crm.Customer.name", "read"},
		{"role:sales", "single", "crm.Customer.id", "filter"},
	}); err != nil {
		b.Fatal(err)
	}
	cfg := auth.Config{Enforcer: e, Identify: func(context.Context) (auth.Identity, error) { return auth.Identity{User: "alice"}, nil }}
	policy, err := cfg.Policy("crm")
	if err != nil {
		b.Fatal(err)
	}
	a := engine.Access{Resource: "Customer", Action: "list", Reads: []string{"id", "name"}, Filters: []string{"id"}}
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		if _, err := policy(ctx, a); err != nil {
			b.Fatal(err)
		}
	}
}
