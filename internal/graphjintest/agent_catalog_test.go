package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

func TestAgentCatalog(t *testing.T) {
	cases := checkedInventory(t)
	repairs := compilerDocuments(t, cases, "agent/watch_subscription_repair_test.go", 12)
	compilerDatabases(t, cases, "agent/semantic_catalog_test.go", 17, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		key := map[string]string{"postgres": "SERIAL PRIMARY KEY", "mysql": "INTEGER PRIMARY KEY AUTO_INCREMENT", "sqlite": "INTEGER PRIMARY KEY"}[d.name]
		cfg := engine.Config{NumericScalars: true, Refresh: time.Second, StripTablePrefixes: []string{"card_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		for _, tc := range []struct{ table, cols, values string }{
			{"accounts", "id INTEGER PRIMARY KEY", "(1)"},
			{"production_orders", "id INTEGER PRIMARY KEY,product_name VARCHAR(30)", "(1,'Blend')"},
			{"products", "id " + key + ",name VARCHAR(12)", "(7,'tea'),(8,'coffee')"},
			{"customers", "id INTEGER PRIMARY KEY", "(1),(2)"},
			{"orders_products", "customer_id INTEGER NOT NULL,product_id INTEGER NOT NULL,PRIMARY KEY(customer_id,product_id),FOREIGN KEY(customer_id) REFERENCES card_customers(id),FOREIGN KEY(product_id) REFERENCES card_products(id)", "(1,7)"},
			{"gj_workflow_execution", "id " + key + ",workflow_name VARCHAR(30)", ""},
			{"support_tickets", "id INTEGER PRIMARY KEY,status VARCHAR(20)", "(1,'open')"},
			{"payments", "id INTEGER PRIMARY KEY,recorded_at VARCHAR(30)", "(1,'today')"},
			{"invoices", "id INTEGER PRIMARY KEY,status VARCHAR(10)", "(1,'paid'),(2,'failed')"},
			{"gj_watch", "id " + key + ",name VARCHAR(40)," + d.dialect.Quote("query") + " VARCHAR(512) NOT NULL,delivery_json VARCHAR(64)", ""},
		} {
			table := "card_" + tc.table
			exec("CREATE TABLE " + table + "(" + tc.cols + ")")
			defer db.Exec("DROP TABLE " + table)
			if tc.values != "" {
				exec("INSERT INTO " + table + " VALUES" + tc.values)
			}
		}
		delivery := gql.NewInputObject(gql.InputObjectConfig{Name: "WatchDelivery", Fields: gql.InputObjectConfigFieldMap{"kind": {Type: gql.NewNonNull(gql.String)}}})
		var api *engine.Engine
		var rejected error
		cfg.Discovery = &engine.Discovery{Exclude: exclude, TableRelationNames: true, Overrides: []engine.Resource{{Table: "card_gj_watch", TextInputs: map[string]engine.TextInput{
			"delivery_json": {Type: delivery, Description: "投递方式", Resolve: func(_ context.Context, _ engine.Runner, s string) (string, error) { return s, nil }},
			"query": {Description: "订阅文档", Resolve: func(ctx context.Context, _ engine.Runner, doc string) (string, error) {
				if _, err := api.PrepareSubscription(ctx, doc, "", nil); err != nil {
					rejected = err
					return "", err
				}
				return doc, nil
			}},
		}}}}
		api, err = engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer api.Retire()
		public := strings.NewReplacer("production_orders", "productionOrders", "product_name", "productName", "churn_risk", "churnRisk", "gj_workflow_execution", "gjWorkflowExecution", "workflow_name", "workflowName", "support_tickets", "supportTickets", "gj_watch", "gjWatch", "delivery_json", "deliveryJson", " invoices_cursor", "", "first: 25, after: $cursor", "limit: 25", "created_at", "createdAt")
		run := func(doc string, vars row, want row) {
			t.Helper()
			r := api.Execute(t.Context(), public.Replace(doc), "", vars)
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(want)
			if len(r.Errors) != 0 || result(got, err, expected).status != "matched" {
				t.Fatal(doc, r.Errors, string(got), string(expected))
			}
		}
		run(docs[342], nil, row{"productionOrders": []row{{"productName": "Blend"}}})
		if msg := rejectDocument(t, db, api, public.Replace(docs[365])); !strings.Contains(msg, `Cannot query field "churnRisk"`) {
			t.Fatal(msg)
		}
		run(docs[807], nil, row{"invoices": []row{{"id": 1, "status": "paid"}}})
		run(docs[1023], nil, row{"accounts": []row{{"id": 1}}})
		checkListResult(t, db, api, "955", docs[955], nil, row{"customers": []row{{"id": 1, "products": []row{{"id": 7}}}, {"id": 2, "products": []row{}}}})
		product := 1
		if d.name != "postgres" {
			product = 9
		}
		run(docs[417], nil, row{"products": []row{{"id": product}}})
		run(docs[439], nil, row{"gjWorkflowExecution": []row{{"id": 1}}})
		run(docs[1090], nil, row{"supportTickets": []row{{"id": 1}}})
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM card_products p CROSS JOIN card_gj_workflow_execution w CROSS JOIN card_support_tickets t WHERE p.name='x' AND w.workflow_name='daily_roast' AND t.status='resolved'").Scan(&n); err != nil || n != 1 {
			t.Fatal(err, n)
		}
		for _, doc := range []string{docs[1053], docs[1069], docs[1086], repairs[18], repairs[22], repairs[26], repairs[65], repairs[104], repairs[131], repairs[161]} {
			if msg := rejectDocument(t, db, api, doc); !strings.Contains(msg, "Syntax Error") {
				t.Fatal(doc, msg)
			}
		}
		if msg := rejectDocument(t, db, api, public.Replace(repairs[66])); !strings.Contains(msg, `"query"`) {
			t.Fatal(msg)
		}
		r := api.Execute(t.Context(), public.Replace(docs[491]), "", nil)
		if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "invalid value for query" || rejected == nil || !strings.Contains(rejected.Error(), `Cannot query field "createdAt"`) {
			t.Fatal(r.Errors, r.Data, rejected)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM card_gj_watch").Scan(&n); err != nil || n != 0 {
			t.Fatal(err, n)
		}
		frame := func(plan *engine.PreparedSubscription, want row) {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream, err := plan.Start(ctx)
			if err != nil {
				t.Fatal(err)
			}
			checkFrame(t, ctx, stream, want)
			stopStream(t, cancel, stream)
		}
		const failed = `subscription { invoices(where:{status:{eq:"failed"}}){id} }`
		for _, tc := range []struct {
			doc      string
			vars     row
			filtered bool
		}{
			{docs[1057], nil, true}, {docs[1061], nil, false}, {docs[1065], row{"name": "w", "query": failed}, true}, {docs[1077], nil, true}, {docs[1081], nil, false}, {repairs[52], nil, true}, {repairs[67], row{"q": failed}, true},
		} {
			run(tc.doc, tc.vars, row{"gjWatch": []row{{"id": n + 1}}})
			n++
			var stored string
			if err := db.QueryRow("SELECT "+d.dialect.Quote("query")+" FROM card_gj_watch WHERE id="+d.dialect.Bind(1), n).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			plan, err := api.PrepareSubscription(t.Context(), stored, "", nil)
			if err != nil || plan.Field != "invoices" {
				t.Fatal(err, stored)
			}
			want := []row{{"id": 1}, {"id": 2}}
			if tc.filtered {
				want = want[1:]
			}
			frame(plan, row{"invoices": want})
		}
		for _, tc := range []struct {
			doc  string
			want row
		}{
			{strings.NewReplacer("customer_tickets", "supportTickets", "count_id", "countId").Replace(repairs[185]), row{"supportTickets": []row{{"countId": 0}}}},
			{strings.Replace(repairs[192], "orders", "invoices", 1), row{"invoices": []row{{"id": 1, "status": "paid"}, {"id": 2, "status": "failed"}}}},
		} {
			plan, err := api.PrepareSubscription(t.Context(), tc.doc, "", nil)
			if err != nil {
				t.Fatal(tc.doc, err)
			}
			frame(plan, tc.want)
		}

	})
}
