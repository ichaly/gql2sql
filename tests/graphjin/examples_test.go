package graphjintest

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
)

// Pin the original dashboard documents. Expected projections and filters come
// from hand-written SQL, independently of the GraphQL selection and policy.
func checkDashboardExamples(t *testing.T, db *sql.DB, d database, cases inventory) {
	type row = map[string]any
	cfg := exampleConfig("dash_")
	const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
	addAgentTables(t, db, &cfg,
		agentFixture{"accounts", head + "name VARCHAR(12),plan VARCHAR(8),status VARCHAR(16),mrr_cents INTEGER,renewal_date INTEGER,last_active_at INTEGER",
			"(1,'A','Oak','pro','active',800,21,12),(2,'A','Ash','free','churn_risk',30,17,NULL),(3,'B','Fir','pro','active',9000,11,10),(4,'A','Elm','pro','churn_risk',400,14,9)",
			"id name plan status mrr_cents renewal_date last_active_at"},
		agentFixture{"subscriptions", head + "account_id INTEGER,plan VARCHAR(8),seats INTEGER,mrr_cents INTEGER,status VARCHAR(16),started_at INTEGER,renews_at INTEGER",
			"(1,'A',1,'pro',4,500,'active',1,21),(2,'A',4,'pro',7,700,'paused',2,14),(3,'B',3,'pro',99,9000,'active',3,11)",
			"id account_id plan seats mrr_cents status started_at renews_at"},
		agentFixture{"invoices", head + "account_id INTEGER,amount_cents INTEGER,status VARCHAR(16),attempts INTEGER,due_at INTEGER,last_attempt_at INTEGER",
			"(1,'A',1,600,'paid',1,10,10),(2,'A',2,30,'failed',3,11,15),(3,'B',3,9000,'failed',2,14,20),(4,'A',4,400,'failed',1,12,13)",
			"id account_id amount_cents status attempts due_at last_attempt_at"},
		agentFixture{"usage_events", head + "account_id INTEGER,kind VARCHAR(8),quantity INTEGER,occurred_at INTEGER",
			"(1,'A',1,'view',12,10),(2,'A',2,'write',0,14),(3,'B',3,'view',999,20)",
			"id account_id kind quantity occurred_at"},
		agentFixture{"support_tickets", head + "account_id INTEGER,user_id INTEGER,subject VARCHAR(16),severity VARCHAR(12),status VARCHAR(12),opened_at INTEGER,sla_due_at INTEGER",
			"(1,'A',1,1,'sync','low','open',9,20),(2,'A',2,2,'export','critical','open',10,11),(3,'B',3,3,'hidden','critical','open',1,3),(4,'A',2,2,'done','critical','closed',7,9)",
			"id account_id user_id subject severity status opened_at sla_due_at"},
		agentFixture{"users", head + "account_id INTEGER,name VARCHAR(12),email VARCHAR(32)",
			"(1,'A',1,'Li','li@example.org'),(2,'A',2,'Wu','wu@example.org'),(3,'B',3,'Fox','fox@example.org')",
			"id account_id name email"},
		agentFixture{"store", "store_key INTEGER PRIMARY KEY,tenant VARCHAR(2),name VARCHAR(12),status VARCHAR(12),square_meters INTEGER",
			"(5,'A','South','Closed',45),(2,'A','East','Open',33),(1,'B','West','Open',99)",
			"store_key name status square_meters"},
		agentFixture{"orders", "order_key INTEGER PRIMARY KEY,tenant VARCHAR(2),customer_key INTEGER,store_key INTEGER,order_date INTEGER,delivery_date INTEGER,currency_code VARCHAR(3)",
			"(1,'A',10,2,6,12,'CNY'),(2,'A',11,5,8,NULL,'USD'),(3,'B',12,1,9,10,'EUR')",
			"order_key customer_key store_key order_date delivery_date currency_code"},
		agentFixture{"sales", head + "product_key INTEGER,quantity INTEGER,unit_price INTEGER,net_price INTEGER",
			"(1,'A',9,20,3,55),(2,'A',7,8,7,56),(3,'B',2,999,5,4995),(4,'A',5,3,10,30),(5,'A',8,6,2,11),(6,'A',4,15,1,12),(7,'A',6,7,8,52)",
			"id product_key quantity unit_price net_price"},
	)
	for i, r := range cfg.Resources {
		for _, col := range r.Fields {
			switch col {
			case "mrr_cents", "seats", "amount_cents", "quantity":
				cfg.Resources[i].Sums = append(cfg.Resources[i].Sums, col)
			}
		}
	}
	check := exampleCheck(t, db, d, cfg, cases)
	for _, tc := range []struct{ name, table, key, expr, filter string }{
		{"active_account_mrr", "accounts", "sum_mrr_cents", "SUM(mrr_cents)", " AND status='active'"},
		{"active_subscription_mrr", "subscriptions", "sum_mrr_cents", "SUM(mrr_cents)", " AND status='active'"},
		{"active_subscription_seats", "subscriptions", "sum_seats", "SUM(seats)", " AND status='active'"},
		{"churn_risk_account_count", "accounts", "count_id", "COUNT(id)", " AND status='churn_risk'"},
		{"failed_invoice_amount", "invoices", "sum_amount_cents", "SUM(amount_cents)", " AND status='failed'"},
		{"failed_invoice_count", "invoices", "count_id", "COUNT(id)", " AND status='failed'"},
		{"open_critical_ticket_count", "support_tickets", "count_id", "COUNT(id)", " AND status='open' AND severity='critical'"},
		{"open_ticket_count", "support_tickets", "count_id", "COUNT(id)", " AND status='open'"},
		{"recent_usage_quantity", "usage_events", "sum_quantity", "SUM(quantity)", ""},
		{"subscription_seat_average", "subscriptions", "avg_seats", "AVG(seats)", ""},
	} {
		var value float64
		if err := db.QueryRow("SELECT " + tc.expr + " FROM dash_" + tc.table + " WHERE tenant='A'" + tc.filter).Scan(&value); err != nil {
			t.Fatal(err)
		}
		check("saas-ops", tc.name, row{tc.table: []row{{tc.key: value}}})
	}
	read := func(fields, table, clause string, n int) []row {
		t.Helper()
		return exampleRows(t, db, fields, "dash_"+table+" r WHERE tenant='A' "+clause, n)
	}
	check("saas-ops", "churn_risk_context", row{
		"accounts":     read("id name plan status mrr_cents renewal_date last_active_at", "accounts", "AND status='churn_risk' ORDER BY renewal_date LIMIT 20", 2),
		"invoices":     read("id account_id amount_cents status attempts due_at last_attempt_at", "invoices", "AND status='failed' ORDER BY last_attempt_at DESC LIMIT 20", 2),
		"usage_events": read("id account_id kind quantity occurred_at", "usage_events", "ORDER BY occurred_at DESC LIMIT 30", 2),
	})
	check("saas-ops", "mrr_summary_context", row{
		"subscriptions": read("id account_id plan seats mrr_cents status started_at renews_at", "subscriptions", "ORDER BY mrr_cents DESC LIMIT 20", 2),
		"accounts":      read("id name plan status mrr_cents", "accounts", "ORDER BY mrr_cents DESC LIMIT 20", 3),
		"invoices":      read("id account_id amount_cents status attempts due_at", "invoices", "ORDER BY due_at DESC LIMIT 20", 3),
	})
	check("saas-ops", "ticket_sla_context", row{
		"support_tickets": read("id account_id user_id subject severity status opened_at sla_due_at", "support_tickets", "AND status='open' ORDER BY sla_due_at LIMIT 20", 2),
		"accounts":        read("id name plan", "accounts", "ORDER BY id LIMIT 20", 3),
		"users":           read("id account_id name email", "users", "ORDER BY id LIMIT 20", 2),
	})
	check("contoso", "open_stores_count", row{
		"store": compilerRows(t, db)("SELECT COUNT(store_key) FROM dash_store WHERE tenant='A' AND status='Open'", 1, "count_store_key"),
	})
	check("contoso", "recent_orders_summary", row{
		"orders": read("order_key customer_key store_key order_date delivery_date currency_code", "orders", "ORDER BY order_date DESC LIMIT 10", 2),
	})
	check("contoso", "store_sales_summary", row{
		"store": read("store_key name status square_meters", "store", "ORDER BY store_key", 2),
	})
	check("contoso", "top_selling_products", row{
		"sales": read("product_key quantity unit_price net_price", "sales", "ORDER BY quantity DESC LIMIT 5", 5),
	})
}

// The reference SQL names the selected columns explicitly. A qualified column
// comes from a left join whose first selected field is non-null on visible rows.
func exampleRows(t *testing.T, db *sql.DB, fields, from string, count int) []map[string]any {
	t.Helper()
	keys := strings.Fields(fields)
	columns := make([]string, len(keys))
	for i, key := range keys {
		columns[i] = key
		if !strings.Contains(key, ".") {
			columns[i] = "r." + key
		}
	}
	rows, err := db.QueryContext(t.Context(), "SELECT "+strings.Join(columns, ",")+" FROM "+from)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	list := []row{}
	values := make([]any, len(keys))
	dest := make([]any, len(keys))
	for i := range values {
		dest[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			t.Fatal(err)
		}
		item := row{}
		for i, key := range keys {
			v := values[i]
			if b, ok := v.([]byte); ok {
				v = string(b)
			}
			if relation, field, ok := strings.Cut(key, "."); ok {
				if _, seen := item[relation]; !seen {
					if v == nil {
						item[relation] = nil
					} else {
						item[relation] = row{}
					}
				}
				if child, ok := item[relation].(row); ok {
					child[field] = v
				}
			} else {
				item[key] = v
			}
		}
		list = append(list, item)
	}
	if rows.Err() != nil || len(list) != count {
		t.Fatal(from, rows.Err(), len(list))
	}
	return list
}

type exampleDenied struct{}

func exampleConfig(prefix string) engine.Config {
	return engine.Config{NumericScalars: true, StripTablePrefixes: []string{prefix}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if ctx.Value(exampleDenied{}) == a.PublicName {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		return engine.Grant{Tenant: "A"}, nil
	}}
}

func exampleCheck(t *testing.T, db *sql.DB, d database, cfg engine.Config, cases inventory) func(string, string, map[string]any, ...string) {
	t.Helper()
	api := exampleEngine(t, db, d, cfg)
	schema, err := discover(t.Context(), api)
	if err != nil {
		t.Fatal(err)
	}
	return func(example, name string, want map[string]any, relations ...string) {
		t.Run(name, func(t *testing.T) {
			doc := cases.documentAt(t, "examples/"+example+"/queries/"+name+".graphql", 1, 1)
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkListResult(t, db, api, name, q, nil, want)
			for table := range want {
				relations = append(relations, table)
			}
			for _, key := range relations {
				checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, strcase.ToCamel(key)), db, q, nil, 0)
			}
		})
	}
}

func exampleEngine(t *testing.T, db *sql.DB, d database, cfg engine.Config) *engine.Engine {
	t.Helper()
	for i := range cfg.Resources {
		cfg.Resources[i].Tenant = "tenant"
	}
	api, err := engine.New(t.Context(), db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return api
}
