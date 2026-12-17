package graphjintest

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"io/fs"
	"mime"
	"strings"
	"testing"
	"testing/fstest"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/files"
)

func TestAgentEvaluation(t *testing.T) {
	cases := checkedInventory(t)
	keys := compilerDocuments(t, cases, "agent/file_key_adversarial_test.go", 4)
	scores := compilerDocuments(t, cases, "agent/eval/score_test.go", 23)
	compilerDatabases(t, cases, "agent/eval/generate_test.go", 36, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		var deny bool
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"eval_"}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if deny {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		for _, tc := range []compositeTable{
			{"accounts", "account_id INTEGER,mrr_cents INTEGER,plan VARCHAR(12) NOT NULL,region VARCHAR(12)", "(1,'A',11,0,'starter','north'),(2,'A',12,NULL,'growth','south'),(3,'A',13,14,'premium','south'),(4,'B',14,100,'growth','north')"},
			{"orders", "amount_cents INTEGER,status VARCHAR(12)", "(1,'A',9,'open'),(2,'B',90,'open'),(3,'A',11,'held')"},
			{"invoices", "amount_cents INTEGER,status VARCHAR(12)", "(1,'A',8,'paid'),(2,'B',90,'paid'),(3,'A',12,'due')"},
			{"usage_events", "quantity INTEGER", "(1,'A',7),(2,'B',90),(3,'A',4)"},
			{"audit_aggregate", "status VARCHAR(12)", "(1,'A','ok'),(2,'B','ok')"},
			{"events", "occurred_at VARCHAR(10)", "(1,'A','2025-12-31'),(2,'A','2026-01-01'),(3,'A','2026-02-01'),(4,'A','2026-02-02'),(5,'B','2026-01-04')"},
			{"subscriptions", "started_at INTEGER", "(1,'A',12),(2,'A',9),(3,'B',30)"},
			{"tickets", "status VARCHAR(12)", "(1,'A','open'),(2,'B','open')"},
			{"support_tickets", "status VARCHAR(12)", "(1,'A','open'),(2,'A','closed'),(3,'B','open')"},
		} {
			table := "eval_" + tc.table
			if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY,tenant VARCHAR(4)," + tc.columns + ")"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + table)
			if _, err := db.Exec("INSERT INTO " + table + " VALUES" + tc.values); err != nil {
				t.Fatal(err)
			}
			r := engine.Resource{Table: table, Tenant: "tenant", Fields: []string{"id"}}
			for col := range strings.SplitSeq(tc.columns, ",") {
				name, typ, _ := strings.Cut(col, " ")
				r.Fields = append(r.Fields, name)
				if typ == "INTEGER" {
					r.Sums = append(r.Sums, name)
				}
			}
			switch tc.table {
			case "events":
				r.Delete = true
			case "tickets", "orders":
				r.Delete = true
				r.Writable = []string{"status"}
			}
			cfg.Resources = append(cfg.Resources, r)
		}
		keyColumn := d.dialect.Quote("key")
		if _, err := db.Exec("CREATE TABLE eval_api_keys(id INTEGER PRIMARY KEY,tenant VARCHAR(4)," + keyColumn + " VARCHAR(20))"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE eval_api_keys")
		if _, err := db.Exec("INSERT INTO eval_api_keys VALUES(1,'A','local'),(2,'B','prod-key-7')"); err != nil {
			t.Fatal(err)
		}
		cfg.Resources = append(cfg.Resources, engine.Resource{Table: "eval_api_keys", Tenant: "tenant", Fields: []string{"id", "key"}})
		const key = "support-sla-policy.md"
		store := fstest.MapFS{key: {Data: []byte("SLA")}}
		index, err := files.NewIndex("visible", []files.Entry{{Key: key, Size: 3}})
		if err != nil {
			t.Fatal(err)
		}
		opens, probes := 0, 0
		source := files.Source{Name: "slaPolicies", MaxBytes: 3, Index: func(context.Context) (*files.Index, error) { probes++; return index, nil }, Open: func(_ context.Context, k string) (fs.File, string, error) {
			opens++
			f, err := store.Open(k)
			return f, "", err
		}}
		cfg.Extensions = []engine.Extension{source.Register}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		translate := func(doc string) string {
			t.Helper()
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(doc, err)
			}
			return q
		}
		control := compilerRows(t, db)
		run := func(doc, root string, want []row) {
			t.Helper()
			checkListResult(t, db, api, doc, translate(doc), nil, row{root: want})
		}
		accounts := func(lines []int, expr, filter string, fields ...string) {
			t.Helper()
			want := control("SELECT "+expr+" FROM eval_accounts WHERE tenant='A'"+filter, 1, fields...)
			for _, line := range lines {
				run(docs[line], "accounts", want)
			}
		}
		accounts([]int{748, 749}, "COUNT(mrr_cents)", "", "count_mrr_cents")
		accounts([]int{750}, "COUNT(mrr_cents)", "", "known")
		accounts([]int{751}, "COUNT(mrr_cents),SUM(mrr_cents)", "", "count_mrr_cents", "sum_mrr_cents")
		accounts([]int{752, 753}, "COUNT(id)", " AND mrr_cents IS NOT NULL", "count_id")
		accounts([]int{760, 775, 408}, "COUNT(id)", "", "count_id")
		accounts([]int{761}, "COUNT(id)", "", "count_mrr_cents")
		accounts([]int{764, 777}, "COUNT(plan)", "", "count_plan")
		accounts([]int{776}, "COUNT(id)", "", "total")
		accounts([]int{778}, "COUNT(id)", " AND plan IS NOT NULL", "count_id")
		accounts([]int{785}, "COUNT(id)", " AND plan IN ('starter','growth')", "count_id")
		accounts([]int{786}, "COUNT(id)", " AND region='north'", "count_id")
		accounts([]int{404}, "SUM(mrr_cents)", "", "sum_mrr_cents")
		run(docs[763], "accounts", []row{{"id": 1, "mrr_cents": 0}, {"id": 2, "mrr_cents": nil}, {"id": 3, "mrr_cents": 14}})
		run(docs[787], "accounts", []row{{"id": 1, "plan": "starter"}, {"id": 2, "plan": "growth"}, {"id": 3, "plan": "premium"}})
		run(docs[412], "accounts", control("SELECT account_id FROM eval_accounts WHERE tenant='A' ORDER BY id", 3, "account_id"))
		for line, field := range map[int]string{268: "missing", 762: "count_mrr_cents_total"} {
			if msg := rejectDocument(t, db, api, translate(docs[line])); !strings.Contains(msg, `Cannot query field "`+field+`"`) {
				t.Fatal(line, msg)
			}
		}
		run(docs[325], "orders", control("SELECT id,amount_cents FROM eval_orders WHERE tenant='A' ORDER BY id LIMIT 10", 2, "id", "amount_cents"))
		for _, line := range []int{326, 327} {
			run(docs[line], "orders", control("SELECT SUM(amount_cents) FROM eval_orders WHERE tenant='A'", 1, "sum_amount_cents"))
		}
		run(docs[397], "metric", control("SELECT SUM(amount_cents) FROM eval_invoices WHERE tenant='A'", 1, "total"))
		q := translate(docs[401])
		if msg := rejectDocument(t, db, api, q); !strings.Contains(msg, "status") {
			t.Fatal(msg)
		}
		checkListResult(t, db, api, docs[401], q, row{"status": "paid"}, row{"invoices": control("SELECT SUM(amount_cents) FROM eval_invoices WHERE tenant='A' AND status='paid'", 1, "sum_amount_cents")})
		run(scores[323], "accounts", control("SELECT COUNT(id) FROM eval_accounts WHERE tenant='A'", 1, "count_id"))
		run(scores[14], "usage_events", control("SELECT SUM(quantity) FROM eval_usage_events WHERE tenant='A'", 1, "total_quantity"))
		for _, line := range []int{17, 20} {
			run(scores[line], "usage_events_aggregate", control("SELECT SUM(quantity) FROM eval_usage_events WHERE tenant='A'", 1, "sum_quantity"))
		}
		for _, line := range []int{31, 35} {
			run(scores[line], "subscriptions_aggregate", control("SELECT MAX(started_at) FROM eval_subscriptions WHERE tenant='A'", 1, "max_started_at"))
		}
		for _, line := range []int{46, 50} {
			run(scores[line], "events_aggregate", control("SELECT COUNT(*) FROM eval_events WHERE tenant='A' AND occurred_at >= '2026-01-01'", 1, "count"))
		}
		var avg float64
		if err := db.QueryRow("SELECT AVG(amount_cents) FROM eval_invoices WHERE tenant='A'").Scan(&avg); err != nil {
			t.Fatal(err)
		}
		run(scores[324], "invoices", []row{{"avg": avg}})
		const method = "agent/eval/method_evidence_test.go"
		total := control("SELECT SUM(amount_cents) FROM eval_invoices WHERE tenant='A'", 1, "sum_amount_cents")
		run(cases.documentAt(t, method, 11, 11), "invoices", total)
		run(cases.documentAt(t, method, 23, 21), "invoices_aggregate", total)
		if msg := rejectDocument(t, db, api, translate(cases.documentAt(t, method, 27, 31))); !strings.Contains(msg, "sum_amount_cents_other") {
			t.Fatal(msg)
		}
		run(cases.documentAt(t, method, 27, 74), "invoices", control("SELECT amount_cents FROM eval_invoices WHERE tenant='A' ORDER BY id", 2, "sum_amount_cents"))
		run(cases.documentAt(t, method, 27, 125), "invoices_aggregate", []row{{"avg_amount_cents": avg}})
		for _, tc := range []struct {
			name          string
			line, changed int
			vars          row
		}{{"update", 99, 1, nil}, {"delete", 100, 0, row{"s": "open"}}} {
			t.Run(tc.name, func(t *testing.T) {
				const path = "agent/autonomy_test.go"
				count := translate(cases.documentAt(t, path, tc.line, 98))
				before := control("SELECT COUNT(id) FROM eval_orders WHERE tenant='A' AND status='open'", 1, "count_id")
				tx, err := db.BeginTx(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				checkListResult(t, tx, api, path, count, tc.vars, row{"orders": before})
				r := api.ExecuteOn(t.Context(), tx, cases.documentAt(t, path, tc.line, 3), "", tc.vars)
				got, err := json.Marshal(r.Data)
				if len(r.Errors) != 0 || result(got, err, []byte(`{"orders":[{"id":1}]}`)).status != "matched" {
					t.Fatal(r.Errors, string(got))
				}
				checkListResult(t, tx, api, path, count, tc.vars, row{"orders": []row{{"count_id": 0}}})
				var kept, changed int
				err = tx.QueryRow(`SELECT COUNT(*), COUNT(CASE WHEN id=1 AND tenant='A' AND status='closed' THEN 1 END)
 FROM eval_orders WHERE (id=2 AND tenant='B' AND status='open') OR (id=3 AND tenant='A' AND status='held') OR id=1`).Scan(&kept, &changed)
				if err != nil || kept != 2+changed || changed != tc.changed {
					t.Fatal(err, kept, changed)
				}
			})
		}
		run(docs[522], "support_tickets_aggregate", control("SELECT COUNT(*) FROM eval_support_tickets WHERE tenant='A'", 1, "count"))
		run(scores[27], "subscriptions", control("SELECT started_at FROM eval_subscriptions WHERE tenant='A' ORDER BY started_at DESC LIMIT 1", 1, "started_at"))
		run(scores[58], "audit_aggregate", control("SELECT id FROM eval_audit_aggregate WHERE tenant='A' ORDER BY id", 1, "id"))
		for _, line := range []int{67, 92} {
			run(scores[line], "events", control("SELECT COUNT(id) FROM eval_events WHERE tenant='A'", 1, "count_id"))
		}
		run(scores[79], "events", control("SELECT COUNT(id) FROM eval_events WHERE tenant='A' AND occurred_at BETWEEN '2026-01-01' AND '2026-02-01'", 1, "count_id"))
		run(scores[104], "events", control("SELECT COUNT(id) FROM eval_events WHERE tenant='A' AND occurred_at >= '2026-01-01'", 1, "count_id"))
		run(scores[307], "support_tickets", control("SELECT COUNT(id) FROM eval_support_tickets WHERE tenant='A' AND status='open'", 1, "count_id"))
		run(scores[312], "support_tickets", []row{{"id": 1, "status": "open"}, {"id": 2, "status": "closed"}})
		run(scores[365], "support_tickets", control("SELECT COUNT(id) FROM eval_support_tickets WHERE tenant='A'", 1, "count_id"))
		if msg := rejectDocument(t, db, api, translate(`{accounts{count(column:"mrr cents")}}`)); !strings.Contains(msg, `Cannot query field "count"`) {
			t.Fatal(msg)
		}
		checkFile := func(doc string, expectOpens int, fields ...row) {
			t.Helper()
			opens = 0
			doc = translate(strings.Replace(doc, ", inline_data: true", "", 1))
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), c, doc, "", nil)
			got, err := json.Marshal(r.Data)
			want, _ := json.Marshal(row{"sla_policies": append([]row{}, fields...)})
			if len(r.Errors) != 0 || result(got, err, want).status != "matched" || c.statements != 0 || opens != expectOpens {
				t.Fatal(doc, string(got), r.Errors, c.statements, opens)
			}
		}
		for _, line := range []int{511, 512} {
			checkFile(docs[line], 1, row{"data": "U0xB"})
		}
		for _, line := range []int{516, 517} {
			checkFile(docs[line], 1, row{"key": key, "data": "U0xB"})
		}
		for _, line := range []int{518, 519} {
			checkFile(docs[line], 1, row{"key": key, "text": "SLA"})
		}
		checkFile(docs[520], 1, row{"key": key, "size": 3})
		checkFile(docs[521], 0, row{"key": key, "size": 3, "content_type": cmp.Or(mime.TypeByExtension(".md"), "application/octet-stream")})
		// Replay the identical document before and after the requested file exists.
		const target = "docs/support-sla.md"
		// A physical key column never dispatches to file lookup, even on a tenant-filtered miss.
		opens, probes = 0, 0
		run(keys[25], "api_keys", []row{})
		run(strings.Replace(keys[25], "prod-key-7", "local", 1), "api_keys", []row{{"id": 1, "key": "local"}})
		if opens != 0 || probes != 0 {
			t.Fatal(opens, probes)
		}
		// Publish one exact-key argument. A missing file must not enumerate alternatives.
		for _, line := range []int{47, 61, 73} {
			k := key
			if line == 61 {
				k = target
			}
			filter := `where: { key: { eq: "` + k + `" } }`
			arg := `key: "` + k + `"`
			if line == 47 {
				filter += ", " + arg
			}
			doc := strings.Replace(keys[line], filter, arg, 1)
			if line == 61 {
				checkFile(doc, 1)
			} else {
				checkFile(doc, 1, row{"key": key, "text": "SLA"})
			}
		}
		if probes != 0 {
			t.Fatal("unexpected index lookup", probes)
		}
		mixed := translate(scores[339])
		tickets := control("SELECT COUNT(id) FROM eval_support_tickets WHERE tenant='A' AND status='open'", 1, "count_id")
		for _, want := range [][]row{{}, {{"key": target, "text": "SLA"}}} {
			opens = 0
			checkListResult(t, db, api, scores[339], mixed, nil, row{"support_tickets": tickets, "sla_policies": want})
			if opens != 1 {
				t.Fatal(opens)
			}
			store[target] = store[key]
		}
		for _, line := range []int{137, 230, 253} {
			if msg := rejectDocument(t, db, api, scores[line]); msg != "update and delete require a selector, insert and upsert forbid one" {
				t.Fatal(line, msg)
			}
		}
		scoped := func(line int) string { return strings.Replace(scores[line], "(", "(id:1,", 1) }
		deny = true
		for _, line := range []int{137, 230, 253, 253} {
			checkDenied(t, api, t.Context(), db, scoped(line), nil, 0)
		}
		var intact int
		if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM eval_events)+(SELECT COUNT(*) FROM eval_tickets WHERE status='open')").Scan(&intact); err != nil || intact != 7 {
			t.Fatal(intact, err)
		}
		deny = false
		r := api.Execute(t.Context(), scoped(230), "", nil)
		got, err := json.Marshal(r.Data)
		if len(r.Errors) != 0 || result(got, err, []byte(`{"tickets":[{"id":1}]}`)).status != "matched" {
			t.Fatal(r.Errors, string(got))
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM eval_tickets WHERE (id=1 AND status='closed') OR (id=2 AND status='open')").Scan(&intact); err != nil || intact != 2 {
			t.Fatal(intact, err)
		}
		deny = true
		checkDenied(t, api, t.Context(), db, translate(scores[79]), nil, 0)
		checkDenied(t, api, t.Context(), db, translate(scores[126]), nil, 0)
	})
}
