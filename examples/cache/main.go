// 使用两个引擎实例演示外部 SQL 提交后的缓存失效。
package main

import (
	"context"
	"database/sql"
	"fmt"
	"os"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/change"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/mattn/go-sqlite3"
)

func run() error {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE products(id INTEGER PRIMARY KEY)"); err != nil {
		return err
	}

	dialect := sqlite.Dialect{}
	clock, err := change.New(dialect, engine.Resource{Name: "Product", Table: "products"})
	if err != nil {
		return err
	}
	// 这里只迁移新建的样例库。实际部署把生成的 SQL 纳入一次性迁移。
	statements, err := clock.Migration("Product")
	if err != nil {
		return err
	}
	for _, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	config := engine.Config{Revision: clock.Revision, Policy: func(_ context.Context, access engine.Access) (engine.Grant, error) {
		if access.Action != "count" {
			return engine.Grant{}, fmt.Errorf("只开放计数")
		}
		return engine.Grant{}, nil
	}}
	var instances [2]*engine.Engine
	for i := range instances {
		instances[i], err = engine.New(ctx, db, dialect, config)
		if err != nil {
			return err
		}
	}
	for _, want := range []string{"0", "1"} {
		if want == "1" {
			if _, err := db.ExecContext(ctx, "INSERT INTO products(id) VALUES (?)", 1); err != nil {
				return err
			}
		}
		for i, instance := range instances {
			result := instance.Execute(ctx, "{ countProduct }", "", nil)
			data, ok := result.Data.(map[string]any)
			if len(result.Errors) > 0 || !ok || data["countProduct"] != want {
				return fmt.Errorf("计数与预期不符：%+v", result)
			}
			fmt.Printf("实例 %d 读取到 %s 件商品\n", i+1, want)
		}
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
