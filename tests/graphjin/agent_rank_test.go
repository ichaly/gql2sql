package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ettle/strcase"
)

// Upstream uses these documents to score a model's choice of evidence.
// Here the same selections must work from the public schema alone.
func TestAgentRanked(t *testing.T) {
	cases := checkedInventory(t)
	skill := compilerDocuments(t, cases, "agent/cmd/skill-eval/data_eval_test.go", 13)
	thread := compilerDocuments(t, cases, "agent/cmd/skill-eval/data_eval_thread_test.go", 4)
	rank := compilerDocuments(t, cases, "agent/ranked_row_intent_test.go", 6)
	family := compilerDocuments(t, cases, "agent/eval/families_read_test.go", 5)
	battery := compilerDocuments(t, cases, "agent/eval/cheater_battery_test.go", 5)
	split := compilerDocuments(t, cases, "agent/eval/episode_split_test.go", 4)
	compute := compilerDocuments(t, cases, "agent/database_computation_cap_test.go", 3)
	compilerDatabases(t, cases, "agent/eval/mine_test.go", 14, func(t *testing.T, db *sql.DB, d database, mine map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("ranked_")
		const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
		addAgentTables(t, db, &cfg,
			agentFixture{"accounts", head + "name VARCHAR(16),plan VARCHAR(16),status VARCHAR(16),renewal_date VARCHAR(10),last_active_at INTEGER,created_at INTEGER,mrr_cents INTEGER",
				"(1,'A','Oak','free','active','2026-11-28',12,4,500),(2,'A','Ash','enterprise','churn_risk','2026-11-17',18,3,10),(3,'B','Fir','enterprise','active','2026-11-20',99,90,9000),(4,'A','Elm','free','paused','2026-12-04',9,7,40)", "id name plan status renewal_date last_active_at created_at mrr_cents"},
			agentFixture{"invoices", head + "account_id INTEGER,issued_at VARCHAR(10),due_at INTEGER,created_at INTEGER,amount_cents INTEGER",
				"(1,'A',1,'2026-11-19',17,5,600),(2,'A',4,'2026-12-01',22,3,40),(3,'B',1,'2026-11-01',70,90,9000),(4,'A',2,'2019-10-01',9,8,200),(5,'A',4,'2025-11-18',11,6,120)", "id account_id issued_at due_at created_at amount_cents"},
			agentFixture{"support_tickets", head + "subject VARCHAR(16),status VARCHAR(12)", "(3,'A','export','open'),(4,'A','sync','closed'),(5,'B','hidden','open')", "id subject status"},
			agentFixture{"products", head + "price INTEGER", "(1,'A',20),(2,'A',5),(3,'B',99)", "id price"},
			agentFixture{"green_lots", head + "lot_code VARCHAR(8),remaining_kg INTEGER", "(1,'A','X',70),(2,'A','Y',90),(3,'B','Z',200)", "id lot_code remaining_kg"},
			agentFixture{"usage_events", head + "quantity INTEGER", "(1,'A',10),(2,'A',5),(3,'B',1)", "id quantity"},
			agentFixture{"audit_aggregate", head + "status VARCHAR(8)", "(1,'A','ok'),(2,'B','ok')", "id status"},
			agentFixture{"orders", head + "status VARCHAR(8)", "(1,'A','open'),(2,'B','open')", "id status"},
		)
		for i := range cfg.Resources {
			r := &cfg.Resources[i]
			switch r.Table {
			case "ranked_accounts":
				r.Sums = []string{"mrr_cents", "created_at"}
				r.Groups = []string{"plan"}
				r.Writable = []string{"plan"}
			case "ranked_usage_events":
				r.Sums = []string{"quantity"}
			case "ranked_invoices":
				r.Sums = []string{"amount_cents"}
			case "ranked_support_tickets":
				r.Writable = []string{"status"}
			}
		}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		check := func(doc, root string, want []row) {
			t.Helper()
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(doc, err)
			}
			checkListResult(t, db, api, doc, q, nil, row{root: want})
			if _, ok := findField(schema["Query"].Fields, strcase.ToCamel(root)); !ok {
				root = strings.TrimSuffix(root, "_aggregate")
			}
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, strcase.ToCamel(root)), db, q, nil, 0)
		}
		rows := func(root, fields, tail string, n int) []row {
			return exampleRows(t, db, fields, "ranked_"+root+" r WHERE tenant='A' "+tail, n)
		}
		control := compilerRows(t, db)
		measure := func(root, expr, tail, field string) []row {
			return control("SELECT "+expr+" FROM ranked_"+root+" WHERE tenant='A' "+tail, 1, field)
		}
		count := func(root, tail string) []row { return measure(root, "COUNT(id)", tail, "count_id") }
		for _, tc := range []struct {
			doc, root, fields, tail string
			n                       int
		}{
			{rank[18], "invoices", "due_at", "ORDER BY due_at DESC LIMIT 1", 1},
			{rank[24], "accounts", "last_active_at", "ORDER BY last_active_at DESC LIMIT 1", 1},
			{rank[30], "products", "price", "ORDER BY price DESC LIMIT 1", 1},
			{rank[36], "invoices", "id", "ORDER BY created_at DESC LIMIT 1", 1},
			{rank[42], "invoices", "due_at", "ORDER BY due_at DESC", 4},
			{compute[11], "green_lots", "lot_code remaining_kg", "ORDER BY remaining_kg DESC LIMIT 1", 1},
			{compute[48], "support_tickets", "id", "AND status='open'", 1},
			{mine[36], "accounts", "id name renewal_date", "AND status IN ('active','churn_risk') ORDER BY renewal_date LIMIT 1", 1},
			{mine[86], "support_tickets", "id subject", "AND status='open'", 1},
			{mine[259], "invoices", "id amount_cents", "ORDER BY amount_cents DESC LIMIT 1", 1},
			{family[161], "invoices", "id", "ORDER BY id LIMIT 100", 4},
			{family[176], "accounts", "id name", "ORDER BY id LIMIT 50", 3},
			{battery[81], "accounts", "id plan", "ORDER BY id LIMIT 100", 3},
			{split[66], "accounts", "id plan", "ORDER BY id", 3},
		} {
			check(tc.doc, tc.root, rows(tc.root, tc.fields, tc.tail, tc.n))
		}
		if rank[18] != rank[61] || battery[28] != battery[109] || battery[28] != battery[128] {
			t.Fatal("upstream document changed")
		}
		check(compute[55], "support_tickets", count("support_tickets", "AND status='open'"))
		check(battery[28], "accounts", count("accounts", "AND plan='enterprise'"))
		check(battery[87], "accounts", count("accounts", ""))
		check(family[152], "invoices", count("invoices", "AND account_id IN (1,2)"))
		grouped := strings.Replace(family[172], "accounts {", "accounts(order_by:{plan:asc}) {", 1)
		check(grouped, "accounts", exampleRows(t, db, "plan count_id", "(SELECT plan,COUNT(id) AS count_id FROM ranked_accounts WHERE tenant='A' GROUP BY plan) r ORDER BY plan", 2))
		check(family[190], "accounts", measure("accounts", "MAX(created_at)", "", "max_created_at"))
		total := measure("accounts", "SUM(mrr_cents)", "", "sum_mrr_cents")
		if skill[99] != mine[35] || skill[137] != mine[35] || thread[83] != mine[35] {
			t.Fatal("unexpected sum document")
		}
		check(strings.Replace(split[153], "sum_mrr", "sum_mrr_cents", 1), "accounts", total)
		check(mine[35], "accounts", total)
		check(thread[68], "accounts", total)
		check(skill[119], "accounts_aggregate", total)
		check(skill[11], "support_tickets_aggregate", measure("support_tickets", "COUNT(*)", "", "count"))
		check(skill[12], "usage_events_aggregate", measure("usage_events", "MIN(quantity)", "", "min_quantity"))
		check(skill[18], "audit_aggregate", rows("audit_aggregate", "id", "", 1))
		check(skill[100], "accounts", rows("accounts", "name mrr_cents", "ORDER BY id", 3))
		check(skill[126], "accounts", control("SELECT mrr_cents FROM ranked_accounts WHERE tenant='A' ORDER BY id", 3, "sum_mrr_cents"))
		for _, line := range []int{69, 85} {
			check(thread[line], "support_tickets", count("support_tickets", ""))
		}
		for line, field := range map[int]string{124: "sum_mrr_cents_other", 125: "accounts_aggregate", 138: "bogus", 139: "sum_id"} {
			q, err := schema.explicit(skill[line], nil)
			if err != nil {
				t.Fatal(line, err)
			}
			if msg := rejectDocument(t, db, api, q); !strings.Contains(msg, `Cannot query field "`+field+`"`) {
				t.Fatal(line, msg)
			}
		}
		check(mine[87], "invoices", count("invoices", "AND issued_at>='2026-10-01'"))
		check(mine[89], "accounts", control("SELECT SUM(mrr_cents),COUNT(id) FROM ranked_accounts WHERE tenant='A'", 1, "sum_mrr_cents", "count_id"))
		check(mine[325], "invoices", measure("invoices", "SUM(amount_cents)", "AND issued_at BETWEEN '2020-01-01' AND '2026-11-19'", "sum_amount_cents"))
		check(mine[346], "invoices", count("invoices", "AND issued_at>='2020-01-01'"))
		check(mine[360], "orders", count("orders", ""))
		const future = "AND renewal_date>='2026-11-19'"
		earliest := rows("accounts", "name renewal_date", future+" ORDER BY renewal_date LIMIT 1", 1)
		check(mine[219], "accounts", earliest)
		for line, want := range map[int]row{
			90:  {"accounts": count("accounts", ""), "invoices": count("invoices", "")},
			243: {"upcoming": count("accounts", future), "earliest": earliest},
		} {
			q, err := schema.explicit(mine[line], nil)
			if err != nil {
				t.Fatal(err)
			}
			checkListResult(t, db, api, mine[line], q, nil, want)
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, "accounts"), db, q, nil, 0)
			if line == 90 {
				checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, "invoices"), db, q, nil, 0)
			}
		}
		for _, tc := range []struct {
			doc, root, query string
			id               int
		}{
			{split[44], "accounts", "SELECT COUNT(*) FROM ranked_accounts WHERE (tenant='A' AND id=1 AND plan='enterprise') OR (tenant='B' AND id=3 AND plan='enterprise')", 1},
			{mine[91], "support_tickets", "SELECT COUNT(*) FROM ranked_support_tickets WHERE (tenant='A' AND id=3 AND status='closed') OR (tenant='B' AND id=5 AND status='open')", 3},
		} {
			q, err := schema.explicit(tc.doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, strcase.ToCamel(tc.root)), db, q, nil, 0)
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			func() {
				defer tx.Rollback()
				r := api.ExecuteOn(t.Context(), tx, q, "", nil)
				got, err := json.Marshal(r.Data)
				want, _ := json.Marshal(row{tc.root: []row{{"id": tc.id}}})
				if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" {
					t.Fatal(q, r.Errors, v, string(got))
				}
				var n int
				if err := tx.QueryRow(tc.query).Scan(&n); err != nil || n != 2 {
					t.Fatal(err, n)
				}
				if tc.root == "accounts" {
					post, err := schema.explicit(split[61], nil)
					if err != nil {
						t.Fatal(err)
					}
					checkListResult(t, tx, api, split[61], post, nil, row{"accounts": []row{{"count_id": 1, "plan": "enterprise"}}})
				}
			}()
		}
		var restored int
		if err := db.QueryRow(`SELECT (SELECT COUNT(*) FROM ranked_accounts WHERE id=1 AND plan='free')+
(SELECT COUNT(*) FROM ranked_support_tickets WHERE id=3 AND status='open')`).Scan(&restored); err != nil || restored != 2 {
			t.Fatal(err, restored)
		}
		q := strings.Replace(mine[88], "Int!", "ID!", 1)
		q = strings.Replace(q, "count_id", "countId", 1)
		for id, want := range map[int]int{1: 1, 3: 0} {
			var n int
			if err := db.QueryRow("SELECT COUNT(id) FROM ranked_accounts WHERE tenant='A' AND id="+d.dialect.Bind(1), id).Scan(&n); err != nil || n != want {
				t.Fatal(id, n, err)
			}
			vars := row{"id": id}
			checkListResult(t, db, api, mine[88], q, vars, row{"accounts": []row{{"countId": n}}})
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, "accounts"), db, q, vars, 0)
		}
	})
}
