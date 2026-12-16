// 商品示例共用一份内存 SQLite 数据，支持命令行查询和控制台。
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"log"
	"os"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	_ "github.com/mattn/go-sqlite3"
)

const catalogQuery = `{ products { id name category { name } tags { name } } summary:products{ countRows sumPrice } }`

func main() {
	tenant := flag.String("tenant", "A", "演示租户 A 或 B")
	query := flag.String("query", catalogQuery, "单个 GraphQL 操作")
	console := flag.Bool("console", false, "启动本地配置控制台")
	flag.Parse()

	db, err := sql.Open("sqlite3", "file:catalog?mode=memory&cache=shared&_busy_timeout=5000")
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
CREATE TABLE categories(id INTEGER PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE products(id INTEGER PRIMARY KEY, tenant_id TEXT NOT NULL, name TEXT NOT NULL, price SMALLINT NOT NULL,
                      category_id INTEGER REFERENCES categories(id), cost_note TEXT, cost_price SMALLINT, stock INTEGER NOT NULL DEFAULT 0);
CREATE TABLE tags(id INTEGER PRIMARY KEY, name TEXT NOT NULL);
CREATE TABLE product_tags(product_id INTEGER NOT NULL REFERENCES products(id), tag_id INTEGER NOT NULL REFERENCES tags(id),
                          PRIMARY KEY(product_id, tag_id));
INSERT INTO categories VALUES (1, '文具');
INSERT INTO products(id, tenant_id, name, price, category_id, cost_price) VALUES (1, 'A', '铅笔', 3, 1, 3), (2, 'B', '钢笔', 15, 1, 8);
INSERT INTO tags VALUES (1, '新品');
INSERT INTO product_tags VALUES (1, 1);`)
	if err != nil {
		log.Fatal(err)
	}
	if *console {
		err = serveConsole(db)
	} else {
		err = queryCatalog(db, *tenant, *query)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func queryCatalog(db *sql.DB, tenant, query string) error {
	if tenant == "" {
		return errors.New("missing session")
	}
	ctx := context.Background()
	e, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{
		Policy: func(_ context.Context, access engine.Access) (engine.Grant, error) {
			switch access.Action {
			case "get", "list", "count", "stats", "create", "update", "delete", "setProductTags":
				return engine.Grant{Tenant: tenant}, nil
			default:
				return engine.Grant{}, errors.New("action denied")
			}
		},
		Discovery: &engine.Discovery{
			Exclude: []string{"products.cost_note", "products.cost_price"},
			Overrides: []engine.Resource{{Table: "products", Joins: map[string]engine.Join{
				"category": {Column: "category_id", Table: "categories"},
			}}},
		},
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
