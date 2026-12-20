// 两个独立的只读引擎，分别提供文章和作者，由网关组合跨库关系。
package main

import (
	"context"
	"database/sql"
	"flag"
	"log"
	"net/http"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	_ "modernc.org/sqlite"
)

type tenantKey struct{}

func readers(visibleColumn string) engine.Policy {
	return func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		tenant, _ := ctx.Value(tenantKey{}).(string)
		if tenant == "" || (a.Action != "get" && a.Action != "list") {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		return engine.Grant{Tenant: tenant, Match: map[string]any{visibleColumn: 1}}, nil
	}
}

func routes(ctx context.Context, contentDB, peopleDB *sql.DB) (http.Handler, error) {
	content, err := engine.New(ctx, contentDB, sqlite.Dialect{}, engine.Config{
		ReadOnly: true, Policy: readers("published"), Refresh: time.Second,
		Resources: []engine.Resource{{
			Table: "articles", Tenant: "tenant_id", Fields: []string{"id", "title"},
			Operations: []string{"get", "list"}, References: map[string]string{"author": "author_id"},
		}},
		Extensions: []engine.Extension{cmsmeta.Register(map[string]cmsmeta.Collection{
			"articles": {Display: "title", Zh: "文章", En: "Articles"},
		}, nil)},
	})
	if err != nil {
		return nil, err
	}
	people, err := engine.New(ctx, peopleDB, sqlite.Dialect{}, engine.Config{
		ReadOnly: true, Policy: readers("active"),
		Resources: []engine.Resource{{
			Table: "authors", Tenant: "tenant_id", Fields: []string{"id", "name"},
			Operations: []string{"get", "list"},
		}},
	})
	if err != nil {
		return nil, err
	}

	combined, err := gateway.Compose(ctx, gateway.Config{
		Services: []gateway.Service{
			{Name: "content", Local: content},
			{Name: "people", Local: people},
		},
		Relations: map[string]string{"content.Articles.author": "people.Authors.id"},
	})
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.Handle("/content/graphql", content)
	mux.Handle("/people/graphql", people)
	mux.Handle("/graphql", combined)
	return mux, nil
}

const articles = `
CREATE TABLE articles(id INTEGER PRIMARY KEY, tenant_id TEXT, title TEXT, author_id INTEGER, published INTEGER);
INSERT INTO articles VALUES (1,'A','入门指南',10,1),(2,'A','旧版手册',20,1),(3,'A','草稿',10,0),(4,'B','产品目录',30,1);`

const authors = `
CREATE TABLE authors(id INTEGER PRIMARY KEY, tenant_id TEXT, name TEXT, active INTEGER);
INSERT INTO authors VALUES (10,'A','小林',1),(20,'A','小何',0),(30,'B','小周',1);`

func database(seed string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(seed); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// 本机演示由启动参数固定租户。实际宿主应从已验证的会话中取租户。
func demo(api http.Handler, tenant string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), tenantKey{}, tenant)))
	})
}

func serve(tenant string) error {
	content, err := database(articles)
	if err != nil {
		return err
	}
	defer content.Close()
	people, err := database(authors)
	if err != nil {
		return err
	}
	defer people.Close()
	api, err := routes(context.Background(), content, people)
	if err != nil {
		return err
	}
	const addr = "127.0.0.1:18680"
	log.Printf("组合入口 http://%s/graphql", addr)
	return http.ListenAndServe(addr, demo(api, tenant))
}

func main() {
	tenant := flag.String("tenant", "A", "本机演示租户 A 或 B")
	flag.Parse()
	if err := serve(*tenant); err != nil {
		log.Fatal(err)
	}
}
