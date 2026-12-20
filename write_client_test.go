//go:build graphql_client

package gql2sql_test

import (
	"database/sql"
	"encoding/json"
	"strconv"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/examples/tree"
	gql "github.com/gql-go/graphql"
)

type guideTable struct{ name, cols string }
type guideCount struct {
	query string
	want  int
}

func guideTables(t *testing.T, db *sql.DB, tables ...guideTable) {
	t.Helper()
	for _, table := range tables {
		exec(t, db, "CREATE TABLE "+table.name+"(tenant_id VARCHAR(8) NOT NULL,"+table.cols+")")
		t.Cleanup(func() { exec(t, db, "DROP TABLE "+table.name) })
	}
}

func guideCounts(t *testing.T, db *sql.DB, counts ...guideCount) {
	t.Helper()
	for _, tc := range counts {
		var got int
		if err := db.QueryRow(tc.query).Scan(&got); err != nil || got != tc.want {
			t.Fatal(tc.query, got, tc.want, err)
		}
	}
}

func TestWriteGuideClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := generatedKeyType(d)
		guideTables(t, db,
			guideTable{"nodes", "id INTEGER PRIMARY KEY,name VARCHAR(32),parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES nodes(id)"},
			guideTable{"folders", "id " + key + ",name VARCHAR(32) NOT NULL"},
			guideTable{"entries", "id " + key + ",folder_id INTEGER,name VARCHAR(32),title VARCHAR(32),FOREIGN KEY(folder_id) REFERENCES folders(id)"},
			guideTable{"notes", "id " + key + ",entry_id INTEGER,name VARCHAR(32),FOREIGN KEY(entry_id) REFERENCES entries(id)"},
			guideTable{"variants", "id INTEGER PRIMARY KEY,product SMALLINT,sku SMALLINT,title VARCHAR(32),UNIQUE(product,sku)"},
			guideTable{"orders", "id INTEGER PRIMARY KEY,product SMALLINT,sku SMALLINT,note VARCHAR(32),FOREIGN KEY(product,sku) REFERENCES variants(product,sku)"},
		)
		exec(t, db, "INSERT INTO nodes VALUES('A',1,'original',NULL),('A',2,'old',1),('A',3,'old',1),('A',4,'old',2),('B',5,'old',1)")
		exec(t, db, "INSERT INTO folders(tenant_id,name) VALUES('A','start')")
		exec(t, db, "INSERT INTO entries(tenant_id,folder_id,title) VALUES('A',1,'first'),('A',1,'old')")
		exec(t, db, "INSERT INTO entries(tenant_id,id,title) VALUES('A',10,'ten'),('A',11,'eleven'),('A',12,'twelve'),('B',13,'hidden')")
		exec(t, db, "INSERT INTO variants VALUES('A',8,1,2,'old'),('A',9,2,2,'other')")
		exec(t, db, "INSERT INTO orders VALUES('A',1,2,2,'old'),('A',2,1,2,'old'),('A',3,1,2,'old'),('B',4,1,2,'old')")
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{CompositeReads: true, Overrides: []engine.Resource{{Table: "nodes", Acyclic: []string{"parent_id"}}}}}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		cfg.Actions = map[string]engine.Action{"moveNodes": tree.Move(d, "Nodes", engine.Tree{Table: "nodes", Key: "id", Parent: "parent_id", Tenant: "tenant_id"})}
		cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "nodes", Writable: []string{"name"}}}}
		tree := setup(t, db, d, &cfg)
		defer tree.Retire()
		runClient(t, map[string]*engine.Engine{"/graphql": api, "/tree": tree}, "writes")
		guideCounts(t, db,
			guideCount{"SELECT COUNT(*) FROM folders", 3},
			guideCount{"SELECT COUNT(*) FROM entries WHERE folder_id=1 AND id IN (1,12) AND tenant_id='A'", 2},
			guideCount{"SELECT COUNT(*) FROM entries WHERE folder_id IS NULL AND id IN (2,13)", 2},
			guideCount{"SELECT COUNT(*) FROM entries e JOIN folders f ON e.folder_id=f.id WHERE f.name='归档' AND e.id IN(10,11)", 2},
			guideCount{"SELECT COUNT(*) FROM notes n JOIN entries e ON n.entry_id=e.id JOIN folders f ON e.folder_id=f.id WHERE f.name='工作' AND e.name='材料' AND n.name IN('校对','归档')", 2},
			guideCount{"SELECT COUNT(*) FROM nodes WHERE id=1 AND parent_id IS NULL AND name='R'", 1},
			guideCount{"SELECT COUNT(*) FROM nodes WHERE (tenant_id='B' AND id=5 AND parent_id=1 AND name='old') OR (id=3 AND parent_id=6) OR (id=4 AND parent_id=1 AND name='L')", 3},
			guideCount{"SELECT COUNT(*) FROM orders WHERE (note='old' AND id IN (1,4)) OR (id=2 AND note='first') OR (id=3 AND note='done')", 4},
			guideCount{"SELECT COUNT(*) FROM variants WHERE (id=8 AND title='last') OR (id=9 AND title='other')", 2},
		)
	})
}

func TestProductGuideClient(t *testing.T) {
	allDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := generatedKeyType(d)
		guideTables(t, db,
			guideTable{"categories", "id INTEGER PRIMARY KEY,name VARCHAR(32) NOT NULL,parent_id INTEGER,FOREIGN KEY(parent_id) REFERENCES categories(id)"},
			guideTable{"articles", "id INTEGER PRIMARY KEY,title VARCHAR(32)"},
			guideTable{"vendors", "id INTEGER PRIMARY KEY,floor_price SMALLINT"},
			guideTable{"offers", "id INTEGER PRIMARY KEY,price SMALLINT,unit_price SMALLINT,vendor_id INTEGER,FOREIGN KEY(vendor_id) REFERENCES vendors(id)"},
			guideTable{"visits", "id INTEGER PRIMARY KEY,team_id VARCHAR(4),created_at DATE"},
			guideTable{"product_variants", "product_id SMALLINT,variant_id SMALLINT,variant_name VARCHAR(32),sku VARCHAR(12),PRIMARY KEY(product_id,variant_id)"},
			guideTable{"products", "id " + key + ",name VARCHAR(32) NOT NULL,price SMALLINT,stock SMALLINT,sort_order INT4,category_id INTEGER,FOREIGN KEY(category_id) REFERENCES categories(id)"},
			guideTable{"contacts", "id " + key + ",email VARCHAR(64) NOT NULL,name VARCHAR(32) NOT NULL,UNIQUE(tenant_id,email)"},
			guideTable{"tags", "id INTEGER PRIMARY KEY,name VARCHAR(32)"},
			guideTable{"product_tags", "product_id INTEGER NOT NULL,tag_id INTEGER NOT NULL,PRIMARY KEY(product_id,tag_id)"},
			guideTable{"users", "id INTEGER PRIMARY KEY"},
			guideTable{"roles", "id INTEGER PRIMARY KEY,name VARCHAR(32)"},
			guideTable{"user_roles", "user_id INTEGER NOT NULL,role_id INTEGER NOT NULL,PRIMARY KEY(user_id,role_id)"},
			guideTable{"bindings", "rule_id " + key + ",owner_id INTEGER NOT NULL,group_id INTEGER NOT NULL,priority SMALLINT,UNIQUE(owner_id,group_id)"},
			guideTable{"shelves", "id INTEGER PRIMARY KEY,name VARCHAR(32)"},
			guideTable{"books", "id INTEGER PRIMARY KEY,title VARCHAR(32) NOT NULL,note VARCHAR(32),shelf_id INTEGER,FOREIGN KEY(shelf_id) REFERENCES shelves(id)"},
			guideTable{"revisions", "id INTEGER PRIMARY KEY,book_id INTEGER,title VARCHAR(32),note VARCHAR(32),shelf_id INTEGER"},
		)
		exec(t, db, "INSERT INTO categories VALUES('A',7,'器物',NULL),('A',8,'茶具',7),('B',10,'hidden',7)")
		exec(t, db, "INSERT INTO articles VALUES('A',1,'article'),('B',2,'private')")
		exec(t, db, "INSERT INTO vendors VALUES('A',1,5),('B',2,100)")
		exec(t, db, "INSERT INTO offers VALUES('A',1,2,10,1),('A',2,1,20,2),('B',3,1,5,2)")
		exec(t, db, "INSERT INTO visits VALUES('A',1,'a','2025-01-01'),('A',2,'a','2025-01-02'),('A',3,'b','2025-01-01'),('B',5,'c','2025-01-01')")
		exec(t, db, "INSERT INTO product_variants VALUES('A',1,2,'blue','B2'),('B',1,3,'hidden','B3')")
		exec(t, db, `INSERT INTO products(tenant_id,name,price,stock,sort_order) VALUES
  ('A','tea',8,42,1),('A','tea_one',9,16,2),('A','tea_two%',10,1,3),('A','reserve',10,1,4),
  ('B','private',3,42,1),('B','other',4,16,2),('B','extra',5,12,3),('A','last',5,0,4)`)
		exec(t, db, "DELETE FROM products WHERE id=4")
		exec(t, db, "UPDATE products SET category_id=8 WHERE id IN (2,3)")
		exec(t, db, "INSERT INTO tags VALUES('A',2,'手作'),('A',4,'精选'),('A',5,'sale'),('A',6,'new'),('B',7,'hidden')")
		exec(t, db, "INSERT INTO product_tags VALUES('A',1,2),('A',1,4),('B',5,7)")
		exec(t, db, "INSERT INTO users VALUES('A',1),('B',2)")
		exec(t, db, "INSERT INTO roles VALUES('A',3,'editor'),('B',4,'other')")
		exec(t, db, "INSERT INTO user_roles VALUES('A',1,3),('B',2,4)")
		exec(t, db, "INSERT INTO bindings VALUES('A',17,1,2,NULL),('A',21,1,4,1)")
		exec(t, db, "INSERT INTO shelves VALUES('A',1,'open')")
		exec(t, db, "INSERT INTO books VALUES('A',1,'now','current',NULL),('B',2,'other',NULL,NULL)")
		exec(t, db, "INSERT INTO revisions VALUES('A',1,1,'old',NULL,1),('B',2,1,'private',NULL,1)")
		guideCounts(t, db,
			guideCount{"SELECT COUNT(*) FROM offers o JOIN vendors v ON o.vendor_id=v.id AND v.tenant_id=o.tenant_id WHERE o.tenant_id='A' AND o.price<v.floor_price AND o.id=1", 1},
			guideCount{"SELECT COUNT(*) FROM products WHERE tenant_id='A' AND category_id=8", 2},
			guideCount{"SELECT SUM(DISTINCT price) FROM products WHERE tenant_id='A'", 32},
			guideCount{"SELECT SUM(stock) FROM products WHERE tenant_id='A'", 59},
		)
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{CompositeReads: true, Overrides: []engine.Resource{
			{Table: "offers", Conditional: []string{"id", "unit_price"}},
			{Table: "products", SortField: "sort_order"},
			{Table: "bindings", Operations: []string{"list", "get", "update"}, Writable: []string{"priority"}},
			{Table: "revisions", Operations: []string{"list"}},
		}}, Many: []engine.Many{
			{Table: "product_tags", Tenant: "tenant_id", Set: "setProductTags", From: engine.End{Table: "products", Column: "product_id"}, To: engine.End{Table: "tags", Column: "tag_id"}},
			{Table: "user_roles", Tenant: "tenant_id", From: engine.End{Table: "users", Column: "user_id"}, To: engine.End{Table: "roles", Column: "role_id"}},
		}, Extensions: []engine.Extension{func(s *engine.Schema) error {
			return s.Restore("books", "revisions", "book_id", "title", "note", "shelf_id")
		}}}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		_, stats := d.(catalog.Statistics)
		_, regex := d.(catalog.Regexp)
		runClient(t, map[string]*engine.Engine{"/graphql": api}, "products", strconv.FormatBool(stats), strconv.FormatBool(regex))
		guideCounts(t, db,
			guideCount{"SELECT COUNT(*) FROM products", 11},
			guideCount{"SELECT COUNT(*) FROM products WHERE (id=1 AND name='new' AND price=38 AND stock=41 AND category_id=8) OR (id=2 AND price=38 AND stock=16) OR (id=5 AND tenant_id='B' AND stock=42 AND price=3) OR (id=8 AND sort_order=3) OR (id=3 AND sort_order=4)", 5},
			guideCount{"SELECT COUNT(*) FROM products p JOIN categories c ON p.category_id=c.id WHERE p.id=4 AND p.name='米' AND c.name='粮食' AND c.tenant_id=p.tenant_id", 1},
			guideCount{"SELECT COUNT(*) FROM products WHERE name='样品' AND price=8 AND tenant_id='A'", 1},
			guideCount{"SELECT COUNT(*) FROM contacts WHERE email='a@example.invalid' AND name='Ada'", 1},
			guideCount{"SELECT COUNT(*) FROM bindings WHERE (rule_id=17 AND priority=1) OR (rule_id=21 AND priority=2)", 2},
			guideCount{"SELECT COUNT(*) FROM product_tags", 4},
			guideCount{"SELECT COUNT(*) FROM product_tags WHERE (tenant_id='A' AND ((product_id=1 AND tag_id=5) OR (product_id=3 AND tag_id IN (5,6)))) OR (tenant_id='B' AND product_id=5 AND tag_id=7)", 4},
			guideCount{"SELECT COUNT(*) FROM books WHERE (id=1 AND title='old' AND note IS NULL AND shelf_id=1) OR (id=2 AND title='other' AND tenant_id='B')", 2},
		)
	})
}

func TestProjectionGuideClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		kind, data := "VARCHAR(32)", "'[9,9]'"
		labels := engine.Array{Type: gql.Int, Table: "labels"}
		if _, ok := d.(postgres.Dialect); ok {
			kind, data = "INTEGER[]", "ARRAY[9,9]"
			labels.Type = nil
		}
		guideTables(t, db,
			guideTable{"readings", "id INTEGER PRIMARY KEY,sensor SMALLINT,stamp SMALLINT,reading SMALLINT"},
			guideTable{"categories", "id INTEGER PRIMARY KEY,name VARCHAR(32)"},
			guideTable{"labels", "id INTEGER PRIMARY KEY"},
			guideTable{"products", "id INTEGER PRIMARY KEY,label_ids " + kind + ",category_id INTEGER,FOREIGN KEY(category_id) REFERENCES categories(id)"},
			guideTable{"feed", "id INTEGER PRIMARY KEY,kind VARCHAR(16),item_id INTEGER"},
			guideTable{"profiles", "id INTEGER PRIMARY KEY,category_counts JSON"},
		)
		exec(t, db, "INSERT INTO readings VALUES('A',1,1,1,4),('A',2,1,1,8),('A',3,1,2,6),('A',4,1,3,10),('B',5,1,1,100)")
		exec(t, db, "INSERT INTO categories VALUES('A',1,'Books'),('B',2,'Books'),('A',3,'饮品')")
		exec(t, db, "INSERT INTO labels VALUES('A',9)")
		exec(t, db, "INSERT INTO products VALUES('A',1,"+data+",3),('A',2,"+data+",1),('B',3,"+data+",3)")
		exec(t, db, "INSERT INTO feed VALUES('A',1,'product',1),('A',2,'category',3),('A',3,'product',3),('A',4,'product',2)")
		exec(t, db, `INSERT INTO profiles VALUES('A',1,'[{"category_id":2,"amount":6},{"category_id":1,"amount":3}]'),('B',2,'[]')`)
		window := func(column, fn, order string, frame *engine.WindowFrame) engine.Computed {
			return engine.Computed{Column: column, Description: fn, Window: &engine.Window{Function: fn, PartitionBy: []string{"sensor"}, OrderBy: []engine.WindowOrder{{Column: order, Descending: fn == "rank"}}, Frame: frame}}
		}
		cfg := engine.Config{Policy: policy, Discovery: &engine.Discovery{Overrides: []engine.Resource{
			{Table: "readings", Computed: map[string]engine.Computed{
				"readingRank": window("reading", "rank", "reading", nil),
				"movingAvg":   window("reading", "avg", "stamp", &engine.WindowFrame{Start: new(-2), End: new(0)}),
				"periodRank":  window("sumReading", "rank", "sumReading", nil),
				"cumulative":  window("sumReading", "sum", "stamp", nil),
			}},
			{Table: "products", Arrays: map[string]engine.Array{"label_ids": labels}},
			{Table: "feed", Writable: []string{}, Operations: []string{"list", "get", "count"}, Polymorphic: map[string]engine.Polymorphic{"subject": {Kind: "kind", ID: "item_id", Targets: map[string]string{"product": "products", "category": "categories"}}}},
			{Table: "profiles", Writable: []string{"category_counts"}, JSONRows: map[string]engine.JSONRows{"category_counts": {
				Fields: map[string]engine.JSONKey{"category_id": {Type: gql.Int}, "amount": {Type: gql.Int, Aggregate: true}},
				Joins:  map[string]engine.Join{"category": {Table: "categories", Column: "category_id"}},
			}}},
		}}}
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		// Preserve the driver's decimal scale when comparing GraphQL strings.
		averages, err := db.Query(`SELECT AVG(reading) OVER(PARTITION BY sensor ORDER BY stamp,id ROWS BETWEEN 2 PRECEDING AND CURRENT ROW) FROM readings WHERE tenant_id='A' ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer averages.Close()
		var means []string
		for averages.Next() {
			var value string
			if err := averages.Scan(&value); err != nil {
				t.Fatal(err)
			}
			means = append(means, value)
		}
		if err := averages.Err(); err != nil || len(means) != 4 {
			t.Fatal(err, means)
		}
		runClient(t, map[string]*engine.Engine{"/graphql": api}, "projections", means...)
		var raw []byte
		if err := db.QueryRow("SELECT category_counts FROM profiles WHERE id=1 AND tenant_id='A'").Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var rows []map[string]int
		if err := json.Unmarshal(raw, &rows); err != nil || len(rows) != 2 || len(rows[0]) != 2 || len(rows[1]) != 2 || rows[0]["category_id"] != 1 || rows[1]["category_id"] != 1 || rows[0]["amount"] != 4 || rows[1]["amount"] != 2 {
			t.Fatal(err, string(raw))
		}
	})
}
