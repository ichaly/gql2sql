package gql2sql_test

import (
	"context"
	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestPublicContract(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE biz_shop_order_items(id INTEGER PRIMARY KEY, user_id SMALLINT, tenant_id TEXT); INSERT INTO biz_shop_order_items VALUES(1,3,'A'),(2,4,'B')")
	public := "orderItems"
	c := engine.Config{StripTablePrefixes: []string{"biz_", "biz_shop_"}, Refresh: time.Second, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if a.PublicField("user_id") != "userId" || a.PublicField("unknown") != "" {
			t.Error("missing policy column mapping")
		}
		if a.Resource != "BizShopOrderItems" || a.PublicName != public {
			t.Errorf("policy names: %q %q", a.Resource, a.PublicName)
		}
		return engine.Grant{Tenant: "A"}, nil
	}}
	e := setup(t, db, sqlite.Dialect{}, &c)
	ctx := t.Context()
	counter := &counting{Runner: db}
	for _, q := range []string{"{orderItems(id:null){id}}", "query($v:ID){orderItems(id:$v){id}}", "{orderItems(id:1,limit:2){id}}", "{orderItems_by_id(id:1){id}}", "{biz_shop_order_items{id}}", "{orderItems{user_id}}", "mutation{orderItems(id:null,where:{id:{eq:1}},delete:true){id}}", "mutation{orderItems(id:1,where:{id:{eq:1}},delete:true){id}}"} {
		if r := e.ExecuteOn(ctx, counter, q, "", map[string]any{"v": nil}); len(r.Errors) == 0 || counter.queries.Load()+counter.execs.Load() != 0 {
			t.Fatal(q, r)
		}
	}
	for _, q := range []string{"mutation{orderItems(id:1,update:{userId:9}){userId}}", "{orderItems(where:{userId:{eq:9}},orderBy:{userId:asc}){userId}}", "query($v:ID=1){orderItems(id:$v){userId}}"} {
		data := success(t, e.Execute(ctx, q, "", nil))
		if !reflect.DeepEqual(data["orderItems"], []any{map[string]any{"userId": 9}}) {
			t.Fatal(q, data)
		}
	}
	c.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "biz_shop_order_items", Operations: []string{"get"}}}}
	e = setup(t, db, sqlite.Dialect{}, &c)
	if len(e.Execute(ctx, "{orderItems{id}}", "", nil).Errors) == 0 {
		t.Fatal("get-only exposed list")
	}
	if got := success(t, e.Execute(ctx, "{orderItems(id:2){id}}", "", nil)); len(got["orderItems"].([]any)) != 0 {
		t.Fatal(got)
	}
	exec(t, db, "CREATE TABLE order_items(id INTEGER PRIMARY KEY)")
	if _, err := engine.New(ctx, db, sqlite.Dialect{}, c); err == nil {
		t.Fatal("missing prefix collision")
	}
	public = "shopLines"
	c.Discovery.Overrides[0].PublicName = public
	success(t, setup(t, db, sqlite.Dialect{}, &c).Execute(ctx, "{other:shopLines(id:1){id}}", "", nil))
}

func TestVariableDefaultIsolation(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY); INSERT INTO products VALUES(1),(2)")
	e := setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
	ctx := context.WithValue(t.Context(), identity{}, "A")
	for _, typ := range []string{"ID!", "ID"} {
		doc := "query($id:" + typ + "=1){products(id:$id){id}}"
		for _, id := range []string{"1", "2", "1"} {
			vars := map[string]any{}
			if id == "2" {
				vars["id"] = id
			}
			data := success(t, e.Execute(ctx, doc, "", vars))
			if !reflect.DeepEqual(data["products"], []any{map[string]any{"id": id}}) {
				t.Fatal(data)
			}
			if len(e.Execute(ctx, doc, "", map[string]any{"id": nil}).Errors) == 0 {
				t.Fatal("explicit null used the default")
			}
		}
	}
}

func TestResourceNameCollision(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE user(id INTEGER PRIMARY KEY);CREATE TABLE users(id INTEGER PRIMARY KEY);INSERT INTO user VALUES(1);INSERT INTO users VALUES(2)")
	names := map[string]string{"user": "User", "users": "Users"}
	cfg := engine.Config{Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if a.Resource != names[a.PublicName] {
			t.Fatalf("resource %q for %q", a.Resource, a.PublicName)
		}
		return engine.Grant{}, nil
	}}
	cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "users", Name: "User"}}}
	if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, cfg); err == nil || !strings.Contains(err.Error(), "Resource.Name") {
		t.Fatalf("expected actionable resource collision: %v", err)
	}
	cfg.Discovery = nil
	data := success(t, setup(t, db, sqlite.Dialect{}, &cfg).Execute(t.Context(), "{user{id} users{id}}", "", nil))
	if !reflect.DeepEqual(data, map[string]any{"user": []any{map[string]any{"id": "1"}}, "users": []any{map[string]any{"id": "2"}}}) {
		t.Fatal(data)
	}
}
