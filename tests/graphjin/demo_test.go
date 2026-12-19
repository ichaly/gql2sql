package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ettle/strcase"
)

// Replay the demo workload against the public schema. Hasura's alternate
// mutation roots must fail before SQL, even when the caller can write.
func TestDemoWorkload(t *testing.T) {
	cases := checkedInventory(t)
	failed := compilerDocuments(t, cases, "cmd/demo_failed_write_test.go", 2)
	integration := compilerDocuments(t, cases, "cmd/eval_integration_test.go", 5)
	training := compilerDocuments(t, cases, "cmd/training_tasks_test.go", 6)
	h := compilerDocuments(t, cases, "cmd/demo_hasura_mutation_test.go", 5)
	compilerDatabases(t, cases, "cmd/demo_sqlite_locking_test.go", 7, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("demo_")
		const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
		const fk = ",FOREIGN KEY(account_id) REFERENCES demo_accounts(id)"
		addAgentTables(t, db, &cfg,
			agentFixture{"accounts", head + "name VARCHAR(8),plan VARCHAR(8),mrr_cents INTEGER", "(1,'A','Oak','pro',50),(2,'A','Ash','free',10),(3,'B','Fir','pro',90)", "id name plan mrr_cents"},
			agentFixture{"support_tickets", head + "account_id INTEGER,subject VARCHAR(8),status VARCHAR(12),severity INTEGER,resolved_at VARCHAR(24),resolution_note VARCHAR(48)" + fk, "(1,'A',1,'sync','open',1,NULL,NULL),(2,'A',1,'bill','closed',2,NULL,NULL),(3,'A',1,'read','open',3,NULL,NULL),(4,'A',1,'send','open',4,NULL,NULL),(5,'B',1,'hidden','open',5,NULL,NULL)", "id account_id subject status severity resolved_at resolution_note"},
			agentFixture{"usage_events", head + "account_id INTEGER,kind VARCHAR(8),quantity INTEGER" + fk, "(1,'A',1,'add',2),(2,'A',3,'edit',5),(3,'B',1,'hide',8)", "id account_id kind quantity"},
			agentFixture{"invoices", head + "status VARCHAR(8),amount_cents INTEGER,attempts INTEGER", "(1,'A','failed',20,0),(2,'A','paid',30,0),(3,'B','failed',90,0)", "id status amount_cents attempts"},
			agentFixture{"subscriptions", head + "status VARCHAR(8),mrr_cents INTEGER", "(1,'A','active',10),(2,'A','active',20),(3,'B','active',90),(4,'A','paused',40)", "id status mrr_cents"},
			agentFixture{"users", head + "account_id INTEGER,name VARCHAR(32),email VARCHAR(64),role VARCHAR(16),last_login_at VARCHAR(24)", "(1,'B',3,'Other','other@example.com','admin',NULL)", "id account_id name email role last_login_at"},
			agentFixture{"payments", head + "invoice_id INTEGER,amount_cents INTEGER,reference VARCHAR(16),recorded_at VARCHAR(24)", "(1,'B',1,100,'base',NULL)", "id invoice_id amount_cents reference recorded_at"},
		)
		for i := range cfg.Resources {
			r := &cfg.Resources[i]
			switch r.Table {
			case "demo_invoices":
				r.Sums = []string{"amount_cents"}
				r.Writable = []string{"attempts"}
			case "demo_subscriptions":
				r.Sums = []string{"mrr_cents"}
			case "demo_payments", "demo_users":
				r.Writable = r.Fields[1:]
			case "demo_support_tickets":
				r.Writable = []string{"resolution_note", "resolved_at", "status"}
				fallthrough
			case "demo_usage_events":
				r.Relations = map[string]string{"accounts": "account_id"}
			}
		}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		read := func(doc, root string, want []row) {
			t.Helper()
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(doc, err)
			}
			checkListResult(t, db, api, doc, q, nil, row{root: want})
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, strcase.ToCamel(root)), db, q, nil, 0)
		}
		sqlRows := compilerRows(t, db)
		read(docs[149], "invoices", sqlRows("SELECT COUNT(id),SUM(amount_cents) FROM demo_invoices WHERE tenant='A' AND status='failed'", 1, "count_id", "sum_amount_cents"))
		read(docs[152], "subscriptions", sqlRows("SELECT COUNT(id),SUM(mrr_cents) FROM demo_subscriptions WHERE tenant='A' AND status='active'", 1, "count_id", "sum_mrr_cents"))
		accounts := exampleRows(t, db, "id name mrr_cents", "demo_accounts r WHERE tenant='A' ORDER BY mrr_cents DESC LIMIT 5", 2)
		accounts[0]["support_tickets"] = exampleRows(t, db, "id status severity", "demo_support_tickets r WHERE tenant='A' AND account_id=1 ORDER BY id LIMIT 3", 3)
		accounts[1]["support_tickets"] = []row{}
		read(docs[150], "accounts", accounts)
		const join = " r LEFT JOIN demo_accounts accounts ON accounts.id=r.account_id AND accounts.tenant=r.tenant WHERE r.tenant='A' "
		read(docs[151], "support_tickets", exampleRows(t, db, "id subject accounts.name accounts.plan", "demo_support_tickets"+join+"AND r.status='open' ORDER BY r.id LIMIT 20", 3))
		read(docs[153], "usage_events", exampleRows(t, db, "id kind quantity accounts.name", "demo_usage_events"+join+"ORDER BY r.id DESC LIMIT 25", 2))
		for line, root := range map[int]string{72: "update_support_tickets", 107: "insert_payments", 125: "update_support_tickets_by_pk", 140: "update_support_tickets"} {
			if msg := rejectDocument(t, db, api, h[line]); !strings.Contains(msg, root) {
				t.Fatal(line, msg)
			}
		}
		if msg := rejectDocument(t, db, api, "mutation{supportTickets(id:3,_inc:{id:1}){id}}"); !strings.Contains(msg, "_inc") {
			t.Fatal(msg)
		}
		write := func(q, root string, want []row) {
			t.Helper()
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, strcase.ToCamel(root)), db, q, nil, 0)
			r := api.Execute(t.Context(), q, "", nil)
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(row{root: want})
			if v := result(got, err, expected); len(r.Errors) > 0 || v.status != "matched" {
				t.Fatal(q, r.Errors, v, string(got))
			}
		}
		for _, tc := range []struct {
			doc, root string
			want      row
		}{
			{fmt.Sprintf(docs[158], 1, 0, 0), "support_tickets", row{"id": 1, "resolution_note": "stress 0-0"}},
			{fmt.Sprintf(docs[160], 2, 1), "invoices", row{"id": 2, "attempts": 1}},
		} {
			q, err := schema.explicit(tc.doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			write(q, tc.root, []row{tc.want})
		}
		write(`mutation{supportTickets(where:{id:{eq:1}},update:{status:"resolved"}){id status}}`, "supportTickets", []row{{"id": 1, "status": "resolved"}})
		read(h[97], "support_tickets", exampleRows(t, db, "id status", "demo_support_tickets r WHERE tenant='A' AND id=1 AND status='resolved'", 1))
		write(`mutation{payments(insert:{id:990901,invoiceId:1,amountCents:4242,reference:"HASURA-1",recordedAt:"2027-01-15T12:00:00Z"}){id reference}}`, "payments", []row{{"id": 990901, "reference": "HASURA-1"}})
		for _, id := range []int{2, 5, 99} {
			want := []row{}
			if id == 2 {
				want = []row{{"id": 2, "status": "pending"}}
			}
			write(fmt.Sprintf(`mutation{supportTickets(id:%d,update:{status:"pending"}){id status}}`, id), "supportTickets", want)
		}
		var n int
		if err := db.QueryRow(`SELECT
 (SELECT COUNT(*) FROM demo_support_tickets WHERE (id=1 AND resolution_note='stress 0-0' AND status='resolved') OR (id=2 AND status='pending') OR (id IN (3,4,5) AND status='open'))+
 (SELECT COUNT(*) FROM demo_invoices WHERE attempts=CASE WHEN id=2 THEN 1 ELSE 0 END)+
 (SELECT COUNT(*) FROM demo_payments WHERE tenant='A' AND id=990901 AND invoice_id=1 AND amount_cents=4242 AND reference='HASURA-1' AND recorded_at='2027-01-15T12:00:00Z')`).Scan(&n); err != nil || n != 9 {
			t.Fatal(err, n)
		}
		if msg := rejectDocument(t, db, api, integration[215]); !strings.Contains(msg, "definitely_missing") {
			t.Fatal(msg)
		}
		read(integration[106], "subscriptions", sqlRows("SELECT id FROM demo_subscriptions WHERE tenant='A' ORDER BY id LIMIT 1", 1, "id"))
		if registered, err := api.RegisteredDocuments(); err != nil || len(registered) != 0 {
			t.Fatal(err, registered)
		}
		for _, tc := range []struct {
			doc, root string
			id        int
		}{
			{integration[274], "payments", 990123}, {training[55], "payments", 990021}, {training[68], "users", 990031},
		} {
			q, err := schema.explicit(tc.doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			write(q, tc.root, []row{{"id": tc.id}})
		}
		if err := db.QueryRow(`SELECT
(SELECT COUNT(*) FROM demo_payments WHERE tenant='A' AND
 ((id=990123 AND invoice_id=1 AND amount_cents=123 AND reference='ROLE-CHECK' AND recorded_at='2027-01-15T12:00:00Z') OR
 (id=990021 AND invoice_id=2 AND amount_cents=25000 AND reference='TRAIN-WATCH-021' AND recorded_at='2027-01-20T09:30:00Z')))+
(SELECT COUNT(*) FROM demo_users WHERE tenant='A' AND id=990031 AND account_id=2 AND name='Priya Natarajan' AND email='priya.natarajan@example.com' AND role='admin' AND last_login_at='2027-01-18T08:00:00Z')`).Scan(&n); err != nil || n != 3 {
			t.Fatal(err, n)
		}
		for _, tc := range []struct{ doc, field string }{
			{`mutation{payments(insert:{id:900001,paymentReference:"DEEPORG-PAY-001",invoiceId:1,amountCents:480000,paidAt:"2027-01-15T12:00:00Z"}){id}}`, "paymentReference"},
			{`mutation{supportTickets(id:1,update:{status:"resolved",notes:"The 2.4.1 hotfix fixed it."}){id status}}`, "notes"},
		} {
			if msg := rejectDocument(t, db, api, tc.doc); !strings.Contains(msg, tc.field) {
				t.Fatal(msg)
			}
		}
		verify := func() {
			read(failed[65], "payments", sqlRows("SELECT COUNT(id) FROM demo_payments WHERE tenant='A' AND id=900001 AND reference='DEEPORG-PAY-001' AND recorded_at='2027-01-15T12:00:00Z'", 1, "count_id"))
			read(failed[236], "support_tickets", sqlRows("SELECT COUNT(id) FROM demo_support_tickets WHERE tenant='A' AND id=1 AND status='resolved' AND resolution_note LIKE '%2.4.1%'", 1, "count_id"))
		}
		verify()
		write(`mutation{payments(insert:{id:900001,invoiceId:1,amountCents:480000,reference:"DEEPORG-PAY-001",recordedAt:"2027-01-15T12:00:00Z"}){id}}`, "payments", []row{{"id": 900001}})
		write(`mutation{supportTickets(id:1,update:{status:"resolved",resolvedAt:"2027-01-15T12:00:00Z",resolutionNote:"The 2.4.1 hotfix fixed it."}){id}}`, "supportTickets", []row{{"id": 1}})
		verify()
		exampleRows(t, db, "id", "demo_payments r WHERE tenant='A' AND id=900001 AND invoice_id=1 AND amount_cents=480000", 1)
		exampleRows(t, db, "id", "demo_support_tickets r WHERE tenant='A' AND id=1 AND resolved_at='2027-01-15T12:00:00Z' AND resolution_note='The 2.4.1 hotfix fixed it.'", 1)
	})
}
