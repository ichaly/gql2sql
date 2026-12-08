// 在临时 SQLite 数据库上演示发现、关系、租户和统计；每次运行重建样例数据。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/mattn/go-sqlite3"
)

const catalogQuery = `{ listProduct { id name category { name } tags { name } } statsProduct { count sum_price } }`

type sessionKey struct{}

func authorize(ctx context.Context, a engine.Access) (engine.Grant, error) {
	tenant, _ := ctx.Value(sessionKey{}).(string)
	if tenant == "" {
		return engine.Grant{}, errors.New("missing session")
	}
	switch a.Action {
	case "setProductTags", "get", "list", "count", "stats", "create", "update", "delete":
		return engine.Grant{Tenant: tenant}, nil
	default:
		return engine.Grant{}, errors.New("action denied")
	}
}

func run(tenant, query string) error {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 CREATE TABLE categories(id INTEGER PRIMARY KEY, name TEXT NOT NULL);
 CREATE TABLE products(id INTEGER PRIMARY KEY, tenant_id TEXT NOT NULL, name TEXT NOT NULL, price SMALLINT NOT NULL, category_id INTEGER REFERENCES categories(id), cost_note TEXT);
 CREATE TABLE tags(id INTEGER PRIMARY KEY,name TEXT NOT NULL);
 CREATE TABLE product_tags(product_id INTEGER NOT NULL,tag_id INTEGER NOT NULL,PRIMARY KEY(product_id,tag_id));
 INSERT INTO categories VALUES(1,'文具');
 INSERT INTO products VALUES(1,'A','铅笔',3,1,NULL),(2,'B','钢笔',15,1,NULL);
 INSERT INTO tags VALUES(1,'新品');
 INSERT INTO product_tags VALUES(1,1);`)
	if err != nil {
		return err
	}
	// CLI 选择演示会话。部署 HTTP 时须由宿主验证用户与租户。
	ctx := context.WithValue(context.Background(), sessionKey{}, tenant)
	e, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{
		Policy:    authorize,
		Discovery: &engine.Discovery{Exclude: []string{"products.cost_note"}},
		Many: []engine.Many{{
			Table: "product_tags", Set: "setProductTags",
			From: engine.End{Table: "products", Column: "product_id"},
			To:   engine.End{Table: "tags", Column: "tag_id"},
		}},
	})
	if err != nil {
		return err
	}
	result := e.Execute(ctx, query, "", nil)
	if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
		return err
	}
	if len(result.Errors) > 0 {
		return errors.New("GraphQL 执行失败")
	}
	return nil
}

func main() {
	tenant := flag.String("tenant", "A", "演示租户 A 或 B")
	query := flag.String("query", catalogQuery, "单个 GraphQL 操作")
	flag.Parse()
	if err := run(*tenant, *query); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
