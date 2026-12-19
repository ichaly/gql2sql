package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// The five pinned examples must appear on the public fields and run unchanged after renaming.
func TestCompilerTableLinks(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/internal/catalog/table_links_test.go", 5, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"card_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{TableRelationNames: true, Exclude: exclude}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		exec("CREATE TABLE card_accounts(id INTEGER PRIMARY KEY,name VARCHAR(20),plan VARCHAR(20))")
		defer exec("DROP TABLE card_accounts")
		exec("CREATE TABLE card_subscriptions(id INTEGER PRIMARY KEY,account_id INTEGER,status VARCHAR(20),mrr_cents INTEGER,FOREIGN KEY(account_id) REFERENCES card_accounts(id))")
		defer exec("DROP TABLE card_subscriptions")
		exec("INSERT INTO card_accounts VALUES(1,'June','plus'),(2,'May','basic'),(3,'Lee','trial')")
		exec("INSERT INTO card_subscriptions VALUES(1,1,'active',100),(2,2,'paused',50),(3,1,'active',200),(4,1,'active',100),(5,1,'active',150),(6,1,'active',120),(7,1,'active',90)")
		cfg.Extensions = []engine.Extension{func(s *engine.Schema) error {
			_, err := s.Display("card_accounts", "name")
			return err
		}}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Schema struct {
				Types []struct {
					Name   string
					Fields []struct{ Name, Description string }
				}
			} `json:"__schema"`
		}
		raw, err := api.Introspect(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if err = json.Unmarshal(raw, &schema); err != nil {
			t.Fatal(err)
		}
		descriptions := map[string]string{}
		for _, typ := range schema.Schema.Types {
			for _, f := range typ.Fields {
				descriptions[typ.Name+"."+f.Name] = f.Description
			}
		}
		names := strings.NewReplacer("count_id", "countId", "sum_mrr_cents", "sumMrrCents", "mrr_cents", "mrrCents")
		check := func(line int, root string, want []row) {
			t.Helper()
			path := map[int]string{103: "Query.subscriptions", 106: "Query.subscriptions", 110: "Query.accounts", 144: "Subscriptions.accounts", 153: "Accounts.subscriptions"}[line]
			doc := names.Replace(docs[line])
			if !strings.Contains(descriptions[path], "`"+doc+"`") {
				t.Fatal(path, doc, descriptions[path])
			}
			checkListResult(t, db, api, docs[line], doc, nil, row{root: want})
		}
		rows, err := db.Query("SELECT s.id,s.status,s.mrr_cents,a.name FROM card_subscriptions s JOIN card_accounts a ON s.account_id=a.id ORDER BY s.id LIMIT 10")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var subs, links []row
		for rows.Next() {
			var id, cents int
			var status, name string
			if err := rows.Scan(&id, &status, &cents, &name); err != nil {
				t.Fatal(err)
			}
			parent := row{"name": name}
			subs = append(subs, row{"id": id, "status": status, "mrrCents": cents, "accounts": parent})
			links = append(links, row{"id": id, "accounts": parent})
		}
		if rows.Err() != nil || len(subs) != 7 {
			t.Fatal(rows.Err(), subs)
		}
		check(103, "subscriptions", subs)
		check(144, "subscriptions", links)
		control := compilerRows(t, db)
		check(106, "subscriptions", control("SELECT COUNT(id),SUM(mrr_cents) FROM card_subscriptions", 1, "countId", "sumMrrCents"))
		var accounts, children []row
		for i, n := range []int{5, 1, 0} {
			var name, plan string
			id := i + 1
			if err := db.QueryRow("SELECT name,plan FROM card_accounts WHERE id="+d.dialect.Bind(1), id).Scan(&name, &plan); err != nil {
				t.Fatal(err)
			}
			accounts = append(accounts, row{"id": id, "name": name, "plan": plan})
			ids := control("SELECT id FROM card_subscriptions WHERE account_id="+strconv.Itoa(id)+" ORDER BY id LIMIT 5", n, "id")
			children = append(children, row{"name": name, "subscriptions": append([]row{}, ids...)})
		}
		check(110, "accounts", accounts)
		check(153, "accounts", children)
	})
}

// GraphJin's agent adds names in a second document. Each public selection
// must stand on its own, including when the display field is denied.
func TestAgentNames(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/naming_test.go", 20, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		deny := false
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"label_"}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if deny && a.PublicName == "accounts" && slices.Contains(a.Reads, "name") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{}, nil
		}}
		exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{TableRelationNames: true, Exclude: exclude}
		for _, tc := range []struct{ table, columns, values string }{
			{"accounts", "name VARCHAR(16),status VARCHAR(16),last_active_at VARCHAR(16)", "(1,'June','active','2026-11-01'),(2,'May','trial','2026-11-05')"},
			{"users", "full_name VARCHAR(20)", "(5,'Mira Wang')"},
			{"plans", "name VARCHAR(16)", "(6,'Standard'),(7,'Premium')"},
			{"subscriptions", "account_id INTEGER,renews_at VARCHAR(16),plan VARCHAR(16),plan_id INTEGER,FOREIGN KEY(account_id) REFERENCES label_accounts(id),FOREIGN KEY(plan_id) REFERENCES label_plans(id)", "(3,1,'2026-11-06','std',6),(4,2,'2026-11-08','plus',7)"},
			{"invoices", "account_id INTEGER,subscription_id INTEGER,status VARCHAR(16),amount_cents INTEGER,FOREIGN KEY(account_id) REFERENCES label_accounts(id),FOREIGN KEY(subscription_id) REFERENCES label_subscriptions(id)", "(8,2,4,'failed',3800),(9,2,4,'paid',200)"},
			{"support_tickets", "account_id INTEGER,user_id INTEGER,FOREIGN KEY(account_id) REFERENCES label_accounts(id),FOREIGN KEY(user_id) REFERENCES label_users(id)", "(25,1,5),(29,2,5)"},
		} {
			table := "label_" + tc.table
			if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY," + tc.columns + ")"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + table)
			if _, err := db.Exec("INSERT INTO " + table + " VALUES" + tc.values); err != nil {
				t.Fatal(err)
			}
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var first, second, renew, last, status, full, plan, title string
		var total int
		const labels = `SELECT a.name,b.name,s.renews_at,b.last_active_at,a.status,u.full_name,s.plan,p.name,i.amount_cents
FROM label_support_tickets t
JOIN label_accounts a ON a.id=t.account_id
JOIN label_users u ON u.id=t.user_id
JOIN label_subscriptions x ON x.account_id=a.id
JOIN label_plans p ON p.id=x.plan_id
JOIN label_subscriptions s ON s.renews_at>='2026-11-07'
JOIN label_accounts b ON b.id=s.account_id
JOIN label_invoices i ON i.subscription_id=s.id AND i.status='failed'
WHERE t.id=25 ORDER BY s.renews_at LIMIT 1`
		if err := db.QueryRow(labels).Scan(&first, &second, &renew, &last, &status, &full, &plan, &title, &total); err != nil {
			t.Fatal(err)
		}
		public := strings.NewReplacer("account_id", "accountId", "user_id", "userId", "renews_at", "renewsAt", "last_active_at", "lastActiveAt", "support_tickets", "supportTickets", "full_name", "fullName", "amount_cents", "amountCents", "order_by", "orderBy", "first:", "limit:", "account {", "account:accounts {")
		run := func(line int, want row) {
			t.Helper()
			var vars row
			if line == 164 || line == 165 {
				vars = row{"today": "2026-11-07"}
			}
			checkListResult(t, db, api, strconv.Itoa(line), public.Replace(docs[line]), vars, want)
		}
		pair := func(before, after int, root string, plain, named row) {
			t.Helper()
			run(before, row{root: []row{plain}})
			run(after, row{root: []row{named}})
		}
		june, may := row{"name": first}, row{"name": second}
		for _, lines := range [][2]int{{84, 100}, {162, 163}, {164, 165}} {
			pair(lines[0], lines[1], "subscriptions", row{"accountId": 2, "renewsAt": renew}, row{"accountId": 2, "renewsAt": renew, "accounts": may})
		}
		pair(166, 167, "soonest", row{"accountId": 1}, row{"accountId": 1, "accounts": june})
		pair(168, 169, "accounts", row{"id": 2, "lastActiveAt": last}, row{"id": 2, "lastActiveAt": last, "name": second})
		run(170, row{"a": []row{{"accountId": 1}}, "b": []row{{"accountId": 2}}})
		run(172, row{"a": []row{{"accountId": 1, "accounts": june}}, "b": []row{{"accountId": 2, "accounts": may}}})
		account := row{"id": 1, "status": status}
		named := row{"id": 1, "status": status, "name": first}
		pair(173, 175, "supportTickets",
			row{"id": 25, "accountId": 1, "account": account},
			row{"id": 25, "accountId": 1, "account": named})
		pair(176, 178, "supportTickets",
			row{"id": 29, "accounts": row{"id": 2, "invoices": []row{{"id": 8, "amountCents": total}}}},
			row{"id": 29, "accounts": row{"id": 2, "name": second, "invoices": []row{{"id": 8, "amountCents": total, "subscriptions": row{"plan": plan}}}}})
		pair(196, 202, "accounts",
			row{"name": first, "subscriptions": []row{{"accountId": 1}}},
			row{"name": first, "subscriptions": []row{{"accountId": 1, "plans": row{"name": title}}}})
		pair(216, 217, "supportTickets",
			row{"id": 25, "accountId": 1, "userId": 5, "account": account},
			row{"id": 25, "accountId": 1, "userId": 5, "account": named, "users": row{"fullName": full}})
		deny = true
		checkDenied(t, api, t.Context(), db, public.Replace(docs[100]), nil, 0)
		run(84, row{"subscriptions": []row{{"accountId": 2, "renewsAt": renew}}})
	})
}
