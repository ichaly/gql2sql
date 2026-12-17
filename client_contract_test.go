//go:build graphql_client

package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/sqlite/extended"
	"gitee.com/ichaly/gql2sql/internal/testclient"
)

// Use an independent client over HTTP, including the actual subscription transport.
func TestGraphQLClient(t *testing.T) {
	clientDatabases(t, checkGraphQLClient)
}

func clientDatabases(t *testing.T, check func(*testing.T, *sql.DB, catalog.Dialect)) {
	testDatabases(t, check)
	t.Run("extended", func(t *testing.T) {
		db := database(t, extended.Driver, ":memory:")
		db.SetMaxOpenConns(1)
		check(t, db, extended.Dialect{})
	})
}

func checkGraphQLClient(t *testing.T, db *sql.DB, d catalog.Dialect) {
	exec(t, db, "CREATE TABLE client_categories(id VARCHAR(16) PRIMARY KEY,tenant VARCHAR(4) NOT NULL,title VARCHAR(64) NOT NULL)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE client_categories") })
	exec(t, db, "CREATE TABLE client_order_items(id VARCHAR(16) PRIMARY KEY,tenant VARCHAR(4) NOT NULL,category_id VARCHAR(16),unit_price SMALLINT NOT NULL,internal_note VARCHAR(64), FOREIGN KEY(category_id) REFERENCES client_categories(id))")
	t.Cleanup(func() { exec(t, db, "DROP TABLE client_order_items") })
	exec(t, db, "INSERT INTO client_categories VALUES ('a','A','Office'),('b','B','Other')")
	exec(t, db, "INSERT INTO client_order_items VALUES ('x','A','a',5,'private'),('y','A',NULL,9,NULL),('z','B','b',3,NULL)")
	cfg := engine.Config{
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			g, err := policy(ctx, a)
			if g.Tenant == "B" && a.Action == "update" {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return g, err
		},
		Refresh: 25 * time.Millisecond, DefaultLimit: 12, StripTablePrefixes: []string{"client_"},
		Resources: []engine.Resource{
			{Table: "client_categories", Tenant: "tenant", Fields: []string{"id", "title"}},
			{Table: "client_order_items", Tenant: "tenant", Fields: []string{"id", "category_id", "unit_price"}, Writable: []string{"category_id", "unit_price"}, Relations: map[string]string{"category": "category_id"}, Delete: true, Sums: []string{"unit_price"}},
		},
	}
	api := setup(t, db, d, &cfg)
	defer api.Retire()
	locked, err := api.WithDocuments([]string{"query List { orderItems(orderBy:{id:asc}) { id } }"})
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Retire()
	cfg.ReadOnly = true
	read := setup(t, db, d, &cfg)
	defer read.Retire()
	endpoints := map[string]*engine.Engine{"/graphql": api, "/read": read, "/locked": locked}
	_, regex := d.(catalog.Regexp)
	_, stats := d.(catalog.Statistics)
	var squares float64
	if err := db.QueryRow(`SELECT SUM((unit_price-m)*(unit_price-m)) FROM client_order_items
 CROSS JOIN (SELECT AVG(unit_price) AS m FROM client_order_items WHERE tenant='A') means
 WHERE tenant='A'`).Scan(&squares); err != nil || squares != 8 {
		t.Fatal(err, squares)
	}
	runClient(t, endpoints, "engine", strconv.FormatBool(regex), strconv.FormatBool(stats), strconv.FormatFloat(squares, 'g', -1, 64))
	// The failed second root must roll back the first, and neither tenant nor
	// the private column may change during the authorized writes.
	var total, matched int
	err = db.QueryRow(`SELECT COUNT(*), COUNT(CASE WHEN
   (id='x' AND tenant='A' AND category_id='a' AND unit_price=7 AND internal_note='private') OR
   (id='y' AND tenant='A' AND category_id IS NULL AND unit_price=9 AND internal_note IS NULL) OR
   (id='z' AND tenant='B' AND category_id='b' AND unit_price=3 AND internal_note IS NULL)
   THEN 1 END) FROM client_order_items`).Scan(&total, &matched)
	if err != nil || total != 3 || matched != 3 {
		t.Fatal(total, matched, err)
	}
}

func runClient[T http.Handler](t *testing.T, endpoints map[string]T, name string, args ...string) {
	t.Helper()
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant := r.Header.Get("X-Tenant")
		e, ok := endpoints[r.URL.Path]
		if !ok || tenant != "A" && tenant != "B" {
			http.NotFound(w, r)
			return
		}
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, tenant)))
	})
	testclient.Run(t, handler, "cms/tests/"+name+".mjs", args...)
}

// Verify the exact Markdown operations and variables used by TestSpecification.
// Optional capabilities are checked only on the engine that publishes them.
func checkSpecClient(t *testing.T, e *engine.Engine, docs map[string][]string, ids ...string) {
	t.Helper()
	if len(ids) == 0 {
		for id := range docs {
			switch id {
			case "X03", "C01", "C03", "H05", "G01", "S01", "B03":
				continue
			}
			ids = append(ids, id)
		}
		if len(ids) != 65 {
			t.Fatal("unexpected default case count", len(ids))
		}
	}
	cases := map[string][2]string{}
	for _, id := range ids {
		m := docs[id]
		if m == nil {
			t.Fatal("missing case", id)
		}
		cases[id] = [2]string{m[2], m[3]}
	}
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	testclient.Run(t, e, "cms/tests/spec.mjs", string(data))
}

func TestGuideClient(t *testing.T) {
	clientDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []struct{ name, fields, rows string }{
			{"users", "name VARCHAR(8)", "(7,'A','Ada'),(8,'B','Bob')"},
			{"customers", "user_id INTEGER,FOREIGN KEY(user_id) REFERENCES users(id)", "(11,'A',7),(12,'B',8)"},
			{"products", "name VARCHAR(32),country_code VARCHAR(8),stock SMALLINT,price SMALLINT", "(1,'A','Tea','CN',4,10),(2,'A','Cup','CN',2,20),(3,'B','Book','US',8,99)"},
			{"purchases", "quantity SMALLINT,product_id INTEGER,customer_id INTEGER,FOREIGN KEY(product_id) REFERENCES products(id),FOREIGN KEY(customer_id) REFERENCES customers(id)", "(1,'A',3,1,11),(2,'A',1,2,11),(3,'B',7,3,12)"},
		} {
			exec(t, db, "CREATE TABLE "+table.name+"(id INTEGER PRIMARY KEY,tenant_id VARCHAR(4),"+table.fields+")")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
			exec(t, db, "INSERT INTO "+table.name+" VALUES"+table.rows)
		}
		cfg := engine.Config{Policy: policy, Refresh: time.Second, Discovery: &engine.Discovery{Overrides: []engine.Resource{
			{Table: "users", Sums: []string{"id"}},
			{Table: "customers", Sums: []string{"id"}},
			{Table: "products", Loaders: map[string]engine.Loader{"label": {Key: "name", Load: func(_ context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
				labels := make(map[string]any, len(keys))
				for _, key := range keys {
					labels[key] = "Label: " + key
				}
				return labels, nil
			}}}},
		}}}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		var amount, quantity, weighted, stock int
		err := db.QueryRow(`SELECT SUM(p.quantity*i.price),SUM(p.quantity),SUM(p.quantity*u.id),(SELECT SUM(stock*price) FROM products WHERE stock>=4 AND tenant_id='A')
   FROM purchases p JOIN products i ON i.id=p.product_id AND i.tenant_id=p.tenant_id
   JOIN customers c ON c.id=p.customer_id AND c.tenant_id=p.tenant_id JOIN users u ON u.id=c.user_id AND u.tenant_id=p.tenant_id
   WHERE p.tenant_id='A'`).Scan(&amount, &quantity, &weighted, &stock)
		if err != nil || amount != 50 || quantity != 4 || weighted != 28 || stock != 40 {
			t.Fatal(err, amount, quantity, weighted, stock)
		}
		_, stats := d.(catalog.Statistics)
		runClient(t, map[string]*engine.Engine{"/graphql": api}, "inventory", strconv.FormatBool(stats))
	})
}

func checkOperationGuide(t *testing.T, e *engine.Engine, group string, args ...string) {
	t.Helper()
	runClient(t, map[string]*engine.Engine{"/graphql": e}, "dialect", append([]string{group}, args...)...)
}

func checkWatchGuide(t *testing.T, e *engine.Engine, args ...string) {
	t.Helper()
	runClient(t, map[string]*engine.Engine{"/graphql": e}, "watch-guide", args...)
}
