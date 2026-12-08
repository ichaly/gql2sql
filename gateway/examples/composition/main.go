// 两个独立数据库通过一个 GraphQL 入口联查，共用 Casbin 角色策略。
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/auth"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/gateway"
	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
	_ "github.com/mattn/go-sqlite3"
)

type sessionKey struct{}

func run() error {
	m, err := model.NewModelFromString(auth.Model)
	if err != nil {
		return err
	}
	enforcer, err := casbin.NewSyncedEnforcer(m)
	if err != nil {
		return err
	}
	_, err = enforcer.AddGroupingPolicy("user:alice", "role:sales", "tenant:A")
	if err != nil {
		return err
	}
	rules := [][2]string{
		{"orders.Order", "list"},
		{"orders.Order.customer", "read"},
		{"orders.Order.customerKey", "read"},
		{"orders.Order.customer_id", "read"},
		{"crm.Customer", "list"},
		{"crm.Customer.id", "read"},
		{"crm.Customer.id", "filter"},
		{"crm.Customer.name", "read"},
	}
	for _, rule := range rules {
		if _, err = enforcer.AddPolicy("role:sales", "tenant:A", rule[0], rule[1]); err != nil {
			return err
		}
	}
	permissions := auth.Config{Enforcer: enforcer, Identify: func(ctx context.Context) (auth.Identity, error) {
		id, ok := ctx.Value(sessionKey{}).(auth.Identity)
		if !ok {
			return id, errors.New("missing session")
		}
		return id, nil
	}}
	ctx := context.Background()
	var services []gateway.Service
	for _, s := range []struct {
		name, sql string
		config    engine.Config
	}{
		{
			name: "orders",
			sql: `CREATE TABLE orders(id INTEGER PRIMARY KEY, tenant_id TEXT, customer_id INTEGER);
                  INSERT INTO orders VALUES(1,'A',7)`,
			config: engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{
				{Table: "orders", References: map[string]string{"customer": "customer_id"}},
			}}},
		},
		{
			name: "crm",
			sql: `CREATE TABLE customers(id INTEGER PRIMARY KEY, tenant_id TEXT, name TEXT);
                  INSERT INTO customers VALUES(7,'A','Alice')`,
		},
	} {
		db, err := sql.Open("sqlite3", ":memory:")
		if err != nil {
			return err
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		if _, err = db.Exec(s.sql); err != nil {
			return err
		}
		s.config.Policy, err = permissions.Policy(s.name)
		if err != nil {
			return err
		}
		e, err := engine.New(ctx, db, sqlite.Dialect{}, s.config)
		if err != nil {
			return err
		}
		services = append(services, gateway.Service{Name: s.name, Local: e})
	}
	handler, err := gateway.Compose(ctx, gateway.Config{Services: services, Relations: map[string]string{"orders.Order.customer": "crm.Customer.id"}})
	if err != nil {
		return err
	}
	ctx = context.WithValue(ctx, sessionKey{}, auth.Identity{User: "alice", Tenant: "A"})
	req := httptest.NewRequestWithContext(ctx, "POST", "/graphql", strings.NewReader(`{"query":"{listOrder{customer{name}}}"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	fmt.Println(strings.TrimSpace(w.Body.String()))
	if w.Code != 200 || strings.Contains(w.Body.String(), `"errors"`) {
		return errors.New("组合查询失败")
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
