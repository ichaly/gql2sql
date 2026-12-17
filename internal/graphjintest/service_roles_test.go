package graphjintest

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// The host selects a published schema for table/column visibility. Within
// that schema the same cached document must reapply row grants on every call.
func TestServiceRoleScopes(t *testing.T) {
	cases := checkedInventory(t)
	access := compilerDocuments(t, cases, "cmd/agentic_access_test.go", 6)
	source := compilerDocuments(t, cases, "serv/source_mode_http_test.go", 13)
	compilerDatabases(t, cases, "cmd/agentic_roles_test.go", 10, func(t *testing.T, db *sql.DB, d database, roles map[int]string) {
		if !strings.Contains(source[267], "eq: 1") || !strings.Contains(source[268], "in: [2, 3]") {
			t.Fatal("source grants changed")
		}
		type row = map[string]any
		type roleKey struct{}
		cfg := exampleConfig("scope_")
		const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
		const link = "account_id INTEGER,FOREIGN KEY(account_id) REFERENCES scope_accounts(id)"
		addAgentTables(t, db, &cfg,
			agentFixture{"users", head + "name VARCHAR(8),account_id VARCHAR(8)", "(1,'A','Ann','acct_1'),(2,'A','Bob','acct_2'),(3,'A','Cam','acct_1'),(4,'B','Dan','acct_1')", "id name account_id"},
			agentFixture{"customers", head + "name VARCHAR(8)", "(1,'A','Oak'),(2,'B','Ash')", "id name"},
			agentFixture{"orders", head + "total INTEGER", "(1,'A',42),(2,'B',23)", "id total"},
			agentFixture{"deals", head + "region VARCHAR(8),owner_email VARCHAR(32),amount INTEGER", "(1,'A','EMEA','jo@example.com',100),(2,'A','APAC','kim@example.com',200),(3,'A','EMEA','jo@example.com',300),(4,'A','AMER','kim@example.com',400),(5,'B','EMEA','kim@example.com',900)", "id region owner_email amount"},
			agentFixture{"salaries", head + "amount INTEGER", "(1,'A',5000),(2,'B',6000)", "id amount"},
			agentFixture{"accounts", head + "plan VARCHAR(16)", "(1,'A','enterprise'),(2,'A','starter'),(3,'B','enterprise')", "id plan"},
			agentFixture{"invoices", head + "amount INTEGER," + link, "(1,'A',100,1),(2,'A',300,2),(3,'A',300,1),(4,'B',900,1)", "id account_id amount"},
			agentFixture{"subscriptions", head + link, "(1,'A',1),(2,'A',2),(3,'A',3)", "id account_id"})
		for i := range cfg.Resources {
			r := &cfg.Resources[i]
			if r.Table == "scope_invoices" || r.Table == "scope_subscriptions" {
				r.Relations = map[string]string{"account": "account_id"}
			}
			if r.Table == "scope_invoices" || r.Table == "scope_deals" {
				r.Sums = []string{"amount"}
			}
		}
		cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			role, _ := ctx.Value(roleKey{}).(string)
			g := engine.Grant{Tenant: "A"}
			switch a.PublicName {
			case "accounts":
				g.Match = row{"plan": "enterprise"}
			case "subscriptions", "invoices":
				g.Inherit = role != "every"
			case "deals":
				switch role {
				case "emea":
					g.Match = row{"region": "EMEA"}
				case "rep":
					g.Match = row{"owner_email": "kim@example.com"}
				}
			case "users":
				if role == "" {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				if role != "admin" {
					g.Match = row{"account_id": "acct_1"}
				}
				switch role {
				case "member":
					g.Match["id"] = engine.IDSet{1}
				case "union":
					g.Match["id"] = engine.IDSet{1, 2, 3}
				}
			}
			return g, nil
		}
		sqlRows := compilerRows(t, db)
		rows := func(fields, table, condition string, n int) []row {
			return exampleRows(t, db, fields, "scope_"+table+" r WHERE tenant='A' "+condition+" ORDER BY id", n)
		}
		for _, restricted := range []bool{false, true} {
			view := cfg
			if restricted {
				view.Resources = slices.DeleteFunc(slices.Clone(cfg.Resources), func(r engine.Resource) bool {
					return slices.Contains([]string{"scope_orders", "scope_salaries", "scope_subscriptions"}, r.Table)
				})
				for i, r := range view.Resources {
					if r.Table == "scope_users" {
						view.Resources[i].Fields = []string{"id", "name"}
					}
				}
			}
			api := exampleEngine(t, db, d, view)
			defer api.Retire()
			schema, err := discover(t.Context(), api)
			if err != nil {
				t.Fatal(err)
			}
			read := func(role, doc, root string, want []row) {
				t.Helper()
				q, err := schema.explicit(doc, nil)
				if err != nil {
					t.Fatal(doc, err)
				}
				checkOperationAs(t, context.WithValue(t.Context(), roleKey{}, role), db, api, doc, q, "", nil, row{root: want})
			}
			read("member", access[84], "customers", rows("id name", "customers", "", 1))
			users, ok := findField(schema["Query"].Fields, "users")
			if !ok {
				t.Fatal("missing users")
			}
			if _, visible := findField(schema[users.Type.base()].Fields, "accountId"); visible == restricted {
				t.Fatal("accountId visibility", visible)
			}
			if restricted {
				for root, doc := range map[string]string{"orders": strings.Replace(access[83], "order_by", "orderBy", 1), "salaries": roles[157], "subscriptions": strings.Replace(roles[426], "count_id", "countId", 1), "nosuch": access[231]} {
					if _, visible := findField(schema["Query"].Fields, root); visible {
						t.Fatal(root)
					}
					if msg := rejectDocument(t, db, api, doc); !strings.Contains(msg, root) {
						t.Fatal(root, msg)
					}
				}
				if msg := rejectDocument(t, db, api, strings.Replace(source[300], "account_id", "accountId", 1)); !strings.Contains(msg, "accountId") {
					t.Fatal(msg)
				}
				for _, role := range []string{"member", "union", "member"} {
					cond, n := "AND account_id='acct_1' AND id=1", 1
					if role == "union" {
						cond, n = "AND account_id='acct_1' AND id IN (1,2,3)", 2
					}
					read(role, source[274], "users", rows("id name", "users", cond, n))
				}
				read("emea", roles[139], "deals", rows("id", "deals", "AND region='EMEA'", 2))
				read("emea", roles[179], "deals", sqlRows("SELECT COUNT(id),SUM(amount) FROM scope_deals WHERE tenant='A' AND region='EMEA'", 1, "count_id", "sum_amount"))
				read("every", roles[425], "invoices", sqlRows("SELECT COUNT(id),SUM(amount) FROM scope_invoices WHERE tenant='A'", 1, "count_id", "sum_amount"))
				continue
			}
			read("admin", access[83], "orders", rows("id total", "orders", "", 1))
			read("rep", roles[157], "salaries", rows("id amount", "salaries", "", 1))
			read("rep", roles[139], "deals", rows("id", "deals", "AND owner_email='kim@example.com'", 2))
			read("rep", roles[182], "deals", rows("id", "deals", "AND owner_email='kim@example.com' AND region='EMEA'", 0))
			read("admin", roles[139], "deals", rows("id", "deals", "", 4))
			const scoped = "scope_invoices r JOIN scope_accounts account ON account.id=r.account_id AND account.tenant=r.tenant WHERE r.tenant='A' AND account.plan='enterprise'"
			read("team", roles[423], "invoices", exampleRows(t, db, "id account.plan", scoped+" ORDER BY r.id", 2))
			read("team", roles[425], "invoices", sqlRows("SELECT COUNT(r.id),SUM(r.amount) FROM "+scoped, 1, "count_id", "sum_amount"))
			read("team", roles[426], "subscriptions", sqlRows("SELECT COUNT(*) FROM scope_subscriptions WHERE tenant='A' AND account_id IN (SELECT id FROM scope_accounts WHERE tenant='A' AND plan='enterprise')", 1, "count_id"))
			read("first", source[41], "users", rows("id name account_id", "users", "AND account_id='acct_1'", 2))
			for _, role := range []string{"first", "admin", "first"} {
				cond, n := "AND account_id='acct_1'", 2
				if role == "admin" {
					cond, n = "", 3
				}
				read(role, source[211], "users", rows("id", "users", cond, n))
			}
			q, err := schema.explicit(source[135], nil)
			if err != nil {
				t.Fatal(err)
			}
			checkDenied(t, api, t.Context(), db, q, row{"account_id": "acct_1"}, 0)
		}
	})
}

func TestServiceFirstBoot(t *testing.T) {
	cases := checkedInventory(t)
	accounts := compilerDocuments(t, cases, "cmd/agentic_accounts_test.go", 5)
	store := compilerDocuments(t, cases, "serv/auth_store_test.go", 1)
	compilerDatabases(t, cases, "cmd/agentic_first_boot_test.go", 5, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		type actor struct{}
		cfg := exampleConfig("boot_")
		addAgentTables(t, db, &cfg,
			agentFixture{"orders", "id INTEGER PRIMARY KEY,tenant VARCHAR(2),customer_id INTEGER,total INTEGER", "(1,'A',1,100),(2,'B',2,400),(3,'A',2,300)", "id customer_id total"})
		cfg.Resources[0].Writable = []string{"customer_id", "total"}
		cfg.ReadOnly = true
		cfg.Policy = func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
			if ctx.Value(actor{}) == nil {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: "A"}, nil
		}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		ctx := context.WithValue(t.Context(), actor{}, "member")
		schema, err := discover(ctx, api)
		if err != nil {
			t.Fatal(err)
		}
		checkDenied(t, api, t.Context(), db, docs[67], nil, 0)
		want := row{"orders": exampleRows(t, db, "id total", "boot_orders r WHERE tenant='A' ORDER BY id", 2)}
		for _, tc := range []struct{ role, doc string }{{"member", docs[87]}, {"admin", accounts[90]}, {"member", accounts[271]}} {
			q, err := schema.explicit(tc.doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkOperationAs(t, context.WithValue(t.Context(), actor{}, tc.role), db, api, tc.doc, q, "", nil, want)
			checkDenied(t, api, t.Context(), db, q, nil, 0)
		}
		for root, docs := range map[string][]string{"_graphjin_auth_sessions": {accounts[162], store[530]}, "gj_catalog": {docs[63]}, "gj_config": {docs[94], accounts[62], accounts[281]}} {
			if _, visible := findField(schema["Query"].Fields, root); visible {
				t.Fatal(root)
			}
			for _, doc := range docs {
				if msg := rejectDocument(t, db, api, doc); !strings.Contains(msg, root) {
					t.Fatal(root, msg)
				}
			}
		}
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(ctx, counter, strings.Replace(docs[110], "customer_id", "customerId", 1), "", nil)
		if len(r.Errors) != 1 || r.Errors[0].Message != "mutation blocked on read-only data source" || r.Data != nil || counter.statements != 0 {
			t.Fatal(r.Errors, r.Data, counter.statements)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM boot_orders").Scan(&n); err != nil || n != 3 {
			t.Fatal(n, err)
		}
	})
}
