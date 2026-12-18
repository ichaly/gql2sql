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
	"gitee.com/ichaly/gql2sql/examples/internal/products"
)

const catalogQuery = `{ products { id name category { name } tags { name } } summary:products{ countRows sumPrice } }`

func main() {
	tenant := flag.String("tenant", "A", "演示租户 A 或 B")
	query := flag.String("query", catalogQuery, "单个 GraphQL 操作")
	flag.Parse()

	db, err := products.Open()
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err = queryCatalog(db, *tenant, *query); err != nil {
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
