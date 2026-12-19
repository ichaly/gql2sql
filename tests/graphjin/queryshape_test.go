package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// GraphJin inspects the text to infer aggregate use. Verify the actual
// measures passed to the policy, with the same business result and scope.
func TestAggregateSelections(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/queryshape/aggregate_test.go", 10, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		type deny struct{}
		var access []engine.Access
		cfg := engine.Config{NumericScalars: true, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			access = append(access, a)
			if ctx.Value(deny{}) != nil && len(a.Measures) > 0 {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		for _, tc := range []struct{ table, root, col string }{{"gj_accounts", "accounts", "mrr_cents"}, {"gj_usage", "usageEvents", "quantity"}, {"gj_values", "values", "sum_price"}} {
			if _, err := db.Exec("CREATE TABLE " + tc.table + "(id INTEGER PRIMARY KEY,tenant_id VARCHAR(5),name VARCHAR(24)," + tc.col + " INTEGER)"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + tc.table)
			if _, err := db.Exec("INSERT INTO " + tc.table + " VALUES(1,'A','sum_mrr_cents',13),(2,'B','sum_mrr_cents',91),(3,'A','other',7)"); err != nil {
				t.Fatal(err)
			}
			cfg.Resources = append(cfg.Resources, engine.Resource{Table: tc.table, PublicName: tc.root, Tenant: "tenant_id", Fields: []string{"id", "name", tc.col}, Sums: []string{tc.col}})
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		for _, tc := range []struct {
			line                    int
			doc, root, measure, sql string
			keys                    []string
			count                   int
		}{
			{13, `{accounts{total:sumMrrCents}}`, "accounts", "mrr_cents", "SELECT SUM(mrr_cents) FROM gj_accounts", []string{"total"}, 1},
			{14, `{stats:accounts{total:sumMrrCents count:countRows}}`, "stats", "mrr_cents", "SELECT SUM(mrr_cents),COUNT(*) FROM gj_accounts", []string{"total", "count"}, 1},
			{15, `{usageEvents{sumQuantity}}`, "usageEvents", "quantity", "SELECT SUM(quantity) FROM gj_usage", []string{"sumQuantity"}, 1},
			{16, `{accounts{sumMrrCents}}`, "accounts", "mrr_cents", "SELECT SUM(mrr_cents) FROM gj_accounts", []string{"sumMrrCents"}, 1},
			{17, `{accounts{sum:aggregate(expr:{sum:{mul:[{column:mrrCents},{value:2}]}})}}`, "accounts", "mrr_cents", "SELECT SUM(mrr_cents*2) FROM gj_accounts", []string{"sum"}, 1},
			{18, `query { accounts { ...Totals } } fragment Totals on Accounts { sumMrrCents }`, "accounts", "mrr_cents", "SELECT SUM(mrr_cents) FROM gj_accounts", []string{"sumMrrCents"}, 1},
			{19, `{values{sumSumPrice}}`, "values", "sum_price", "SELECT SUM(sum_price) FROM gj_values", []string{"sumSumPrice"}, 1},
			{20, strings.Replace(docs[20], ": mrr_cents", ": mrrCents", 1), "accounts", "", "SELECT mrr_cents FROM gj_accounts WHERE name='sum_mrr_cents' AND", []string{"sum_mrr_cents"}, 1},
			{22, `{accounts{mrrCents}}`, "accounts", "", "SELECT mrr_cents FROM gj_accounts", []string{"mrrCents"}, 2},
		} {
			if docs[tc.line] == "" {
				t.Fatal(tc.line)
			}
			sql := tc.sql + " WHERE tenant_id='A'"
			if tc.line == 20 {
				sql = tc.sql + " tenant_id='A'"
			}
			if tc.count > 1 {
				sql += " ORDER BY id"
			}
			want := control(sql, tc.count, tc.keys...)
			access = nil
			checkListResult(t, db, api, docs[tc.line], tc.doc, nil, row{tc.root: want})
			if len(access) != 1 {
				t.Fatal(tc.line, access)
			}
			a := access[0]
			if tc.measure == "" {
				if a.Action != "list" || len(a.Measures) != 0 || !slices.Equal(a.Reads, []string{"mrr_cents"}) {
					t.Fatal(tc.line, a)
				}
			} else {
				if a.Action != "stats" || !slices.Equal(a.Measures, []string{tc.measure}) {
					t.Fatal(tc.line, a)
				}
				checkDenied(t, api, context.WithValue(t.Context(), deny{}, true), db, tc.doc, nil, 0)
			}
		}
		access = nil
		for _, doc := range []string{docs[21], `{ accounts { sum_mrr_cents`} {
			rejectDocument(t, db, api, doc)
		}
		if len(access) != 0 {
			t.Fatal(access)
		}
	})
}

// Exercise the actual projections and mutations represented by the root inspector.
func TestCompilerRootSelections(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/queryshape/root_test.go", 3, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"shape_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{Exclude: exclude}
		for _, table := range []compositeTable{
			{"shape_owners", "id INTEGER PRIMARY KEY,name VARCHAR(24)", "(1,'Amy'),(2,'Bob')"},
			{"shape_accounts", "id INTEGER PRIMARY KEY,name VARCHAR(24),plan VARCHAR(20),status VARCHAR(20),owner_id INTEGER,FOREIGN KEY(owner_id) REFERENCES shape_owners(id)", "(1,'one','plus','active',1),(2,'two','plus','churn_risk',1),(3,'three','basic','active',2),(4,'four','basic','closed',2)"},
			{"shape_invoices", "id INTEGER PRIMARY KEY", "(1),(2),(3)"},
			{"shape_support_tickets", "id INTEGER PRIMARY KEY,status VARCHAR(20)", "(2,'open'),(3,'open')"},
		} {
			if _, err := db.Exec("CREATE TABLE " + table.table + "(" + table.columns + ")"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE " + table.table); err != nil {
					t.Error(err)
				}
			})
			if _, err := db.Exec("INSERT INTO " + table.table + " VALUES" + table.values); err != nil {
				t.Fatal(err)
			}
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		names := strings.NewReplacer("order_by", "orderBy", "count_id", "countId", "support_tickets", "supportTickets")
		check := func(doc string, vars, want row, paths ...string) {
			t.Helper()
			q := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), q, names.Replace(doc), "", vars)
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(want)
			if len(r.Errors) > 0 || q.statements != 1 || result(got, err, expected).status != "matched" {
				t.Fatal(doc, string(got), r.Errors, string(expected), q.statements)
			}
			var columns []string
			for _, col := range r.Extensions["columns"].([]engine.ResultColumn) {
				columns = append(columns, col.Path)
			}
			if !slices.Equal(columns, paths) {
				t.Fatal(columns, paths)
			}
		}
		var plan, owner string
		var n int
		if err := db.QueryRow("SELECT a.plan,COUNT(a.id),o.name FROM shape_accounts a JOIN shape_owners o ON o.id=a.owner_id WHERE a.status IN ('active','churn_risk') GROUP BY a.plan,o.id,o.name ORDER BY COUNT(a.id) DESC,a.plan LIMIT 1").Scan(&plan, &n, &owner); err != nil || n != 2 {
			t.Fatal(err, n)
		}
		check("query @columns "+docs[9], nil, row{"top": []row{{"plan": plan, "n": n, "owner": row{"name": owner}}}}, "top.n", "top.owner.name", "top.plan")
		control := compilerRows(t, db)
		vars := row{"id": 2}
		counter := &queryCounter{Runner: db}
		invalid := api.ExecuteOn(t.Context(), counter, names.Replace(docs[23]), "", vars)
		if len(invalid.Errors) != 1 || invalid.Errors[0].Message != `Variable "$id" of type "Int!" used in position expecting type "ID".` || invalid.Data != nil || counter.statements != 0 {
			t.Fatal(invalid.Errors, invalid.Data, counter.statements)
		}
		check(strings.Replace(docs[23], "Int!)", "ID!) @columns", 1), vars, row{"accounts": control("SELECT name FROM shape_accounts WHERE id=2", 1, "name"), "invoices": control("SELECT COUNT(id) FROM shape_invoices", 1, "countId")}, "accounts.name", "invoices.countId")
		r := api.Execute(t.Context(), names.Replace(docs[27]), "", nil)
		raw, err := json.Marshal(r.Data)
		if err != nil || len(r.Errors) != 0 || string(raw) != `{"supportTickets":[{"id":3}]}` || len(r.Extensions) != 0 {
			t.Fatal(r.Errors, string(raw), r.Extensions)
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM shape_support_tickets WHERE (id=3 AND status='closed') OR (id=2 AND status='open')").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
		rejectDocument(t, db, api, "query { accounts {")
	})
}

// Verify database evidence only. Deciding whether the evidence answers a
// natural-language question belongs to the calling agent.
func TestAgentMeasures(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/grounding_test.go", 50, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		var grants []engine.Access
		deny := ""
		cfg := engine.Config{NumericScalars: true, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			grants = append(grants, a)
			if deny == a.Action {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		for _, r := range []engine.Resource{
			{Table: "ev_accounts", PublicName: "accounts", Fields: []string{"id", "status", "renewal_date"}, Groups: []string{"renewal_date"}},
			{Table: "ev_audit", PublicName: "auditAggregate", Fields: []string{"id"}},
			{Table: "ev_plans", PublicName: "plans", Fields: []string{"name", "revenue"}, Groups: []string{"name"}, Sums: []string{"revenue"}},
			{Table: "ev_invoices", PublicName: "invoices", Fields: []string{"id", "amount_cents"}, Sums: []string{"amount_cents"}},
			{Table: "ev_tickets", PublicName: "supportTickets", Fields: []string{"id", "status"}},
			{Table: "ev_usage", PublicName: "usageEvents", Fields: []string{"id", "quantity"}, Sums: []string{"quantity"}},
		} {
			if _, err := db.Exec("CREATE TABLE " + r.Table + "(id INTEGER PRIMARY KEY,tenant VARCHAR(4),status INTEGER,renewal_date TIMESTAMP NULL,name VARCHAR(12),revenue INTEGER,amount_cents INTEGER,quantity INTEGER)"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + r.Table)
			if _, err := db.Exec("INSERT INTO " + r.Table + ` VALUES
    (1,'A',0,'2027-01-01 00:00:00','basic',7,20,0),
    (7,'A',1,'2027-02-19 00:00:00','pro',6,9900,5),
    (8,'A',1,'2027-01-30 00:00:00','pro',4,100,3),
    (9,'B',1,'2027-02-22 00:00:00','basic',90,19000,-1)`); err != nil {
				t.Fatal(err)
			}
			r.Tenant = "tenant"
			cfg.Resources = append(cfg.Resources, r)
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		check := func(line int, root, body, action string, want []row) {
			t.Helper()
			if docs[line] == "" {
				t.Fatal(line)
			}
			q := "{" + root + body + "}"
			grants = nil
			checkListResult(t, db, api, docs[line], q, nil, row{root: want})
			if len(grants) != 1 || grants[0].Action != action {
				t.Fatal(line, grants)
			}
			if action != "list" {
				deny = action
				checkDenied(t, api, t.Context(), db, q, nil, 0)
				deny = ""
			}
		}
		for _, line := range []int{437, 814} {
			check(line, "auditAggregate", "{id}", "list", control("SELECT id FROM ev_audit WHERE tenant='A' ORDER BY id", 3, "id"))
		}
		for _, line := range []int{421, 429} {
			check(line, "accounts", "{countId}", "stats", control("SELECT COUNT(id) FROM ev_accounts WHERE tenant='A'", 1, "countId"))
		}
		check(415, "accounts", "{id status}", "list", control("SELECT id,status FROM ev_accounts WHERE tenant='A' ORDER BY id", 3, "id", "status"))
		const plans = "SELECT name,SUM(revenue) FROM ev_plans WHERE tenant='A' GROUP BY name ORDER BY "
		check(445, "plans", "(orderBy:{name:asc}){name sumRevenue}", "stats", control(plans+"name", 2, "name", "sumRevenue"))
		check(451, "plans", "(orderBy:{sumRevenue:desc},limit:1){name sumRevenue}", "stats", control(plans+"SUM(revenue) DESC LIMIT 1", 1, "name", "sumRevenue"))
		for line, field := range map[int]string{461: "amountCents", 474: "id"} {
			col := "amount_cents"
			if field == "id" {
				col = "id"
			}
			check(line, "invoices", "(orderBy:{"+field+":desc},limit:1){id amountCents}", "list", control("SELECT id,amount_cents FROM ev_invoices WHERE tenant='A' ORDER BY "+col+" DESC LIMIT 1", 1, "id", "amountCents"))
		}
		check(805, "supportTickets", "{countRows}", "count", control("SELECT COUNT(*) FROM ev_tickets WHERE tenant='A'", 1, "countRows"))
		check(806, "usageEvents", "{minQuantity}", "stats", control("SELECT MIN(quantity) FROM ev_usage WHERE tenant='A'", 1, "minQuantity"))
		check(807, "usageEvents", "(where:{quantity:{gt:0}}){countRows}", "count", control("SELECT COUNT(*) FROM ev_usage WHERE tenant='A' AND quantity>0", 1, "countRows"))
		var latest string
		if err := db.QueryRow("SELECT MAX(renewal_date) FROM ev_accounts WHERE tenant='A'").Scan(&latest); err != nil {
			t.Fatal(err)
		}
		check(948, "accounts", "{maxRenewalDate}", "stats", []row{{"maxRenewalDate": latest[:10] + "T00:00:00Z"}})
		check(949, "accounts", `(where:{renewalDate:{gte:"2027-01-30"}}){countId}`, "stats", control("SELECT COUNT(id) FROM ev_accounts WHERE tenant='A' AND renewal_date>='2027-01-30'", 1, "countId"))
		check(950, "invoices", "{total:sumAmountCents}", "stats", control("SELECT SUM(amount_cents) FROM ev_invoices WHERE tenant='A'", 1, "total"))
		grants = nil
		rejectDocument(t, db, api, docs[956])
		if len(grants) != 0 {
			t.Fatal(grants)
		}
	})
}

// A stored count is a normal column. Its alias must not affect which
// physical field the host authorizes, including on a nullable relationship.
func TestAgentStoredCount(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/grounding_test.go", 50, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		for _, tc := range []struct{ table, cols, values string }{
			{"proof_accounts", "name VARCHAR(30),health_id INTEGER,invoice_count INTEGER", "(1,'A','Meridian Robotics',5,23),(2,'A','Hidden',6,9),(3,'B','Other',6,80)"},
			{"proof_health", "health INTEGER,executive_owner INTEGER,open_risk_count INTEGER", "(5,'A',85,7,3),(6,'B',50,4,11)"},
			{"proof_tickets", "status INTEGER", "(1,'A',1),(2,'A',0),(3,'B',1)"},
			{"proof_payments", "occurred_at INTEGER", "(1,'A',10),(2,'A',15),(3,'B',20)"},
		} {
			if _, err := db.Exec("CREATE TABLE " + tc.table + "(id INTEGER PRIMARY KEY,tenant VARCHAR(4)," + tc.cols + ")"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + tc.table)
			if _, err := db.Exec("INSERT INTO " + tc.table + " VALUES" + tc.values); err != nil {
				t.Fatal(err)
			}
		}
		type row = map[string]any
		deny, read, stats := false, false, false
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"proof_"}, Resources: []engine.Resource{
			{Table: "proof_accounts", Tenant: "tenant", Fields: []string{"id", "name", "invoice_count", "health_id"}, Joins: map[string]engine.Join{"accountHealth": {Table: "proof_health", Column: "health_id"}}},
			{Table: "proof_health", Tenant: "tenant", Fields: []string{"id", "health", "executive_owner", "open_risk_count"}},
			{Table: "proof_tickets", Tenant: "tenant", PublicName: "supportTickets", Fields: []string{"id", "status"}},
			{Table: "proof_payments", Tenant: "tenant", Fields: []string{"id", "occurred_at"}},
		}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			stats = stats || a.Action == "stats"
			if a.PublicName == "health" && slices.Contains(a.Reads, "open_risk_count") {
				read = true
				if deny {
					return engine.Grant{}, engine.ErrFieldDenied
				}
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		names := strings.NewReplacer("account_health", "accountHealth", "executive_owner", "executiveOwner", "open_risk_count", "openRiskCount", "invoice_count", "invoiceCount", "support_tickets", "supportTickets", "occurred_at", "occurredAt", "order_by", "orderBy", "count_id", "countId", `\"`, `"`)
		for _, tc := range []struct {
			line, n int
			root, q string
			fields  []string
		}{
			{898, 2, "supportTickets", "SELECT id,status FROM proof_tickets WHERE tenant='A' ORDER BY id", []string{"id", "status"}},
			{906, 1, "payments", "SELECT occurred_at FROM proof_payments WHERE tenant='A' ORDER BY occurred_at DESC LIMIT 1", []string{"occurredAt"}},
			{922, 2, "accounts", "SELECT invoice_count FROM proof_accounts WHERE tenant='A' ORDER BY id", []string{"invoiceCount"}},
			{938, 1, "supportTickets", "SELECT COUNT(id) FROM proof_tickets WHERE tenant='A'", []string{"countId"}},
		} {
			stats = false
			checkListResult(t, db, api, docs[tc.line], names.Replace(docs[tc.line]), nil, row{tc.root: control(tc.q, tc.n, tc.fields...)})
			if stats != (tc.line == 938) || read {
				t.Fatal(tc.line, stats, read)
			}
		}
		const join = " FROM proof_accounts a LEFT JOIN proof_health h ON a.health_id=h.id AND a.tenant=h.tenant WHERE a.tenant='A'"
		var name string
		var id, health, owner, risks int
		if err := db.QueryRow("SELECT a.name,h.id,h.health,h.executive_owner,h.open_risk_count"+join+" AND a.id=1").Scan(&name, &id, &health, &owner, &risks); err != nil {
			t.Fatal(err)
		}
		var hidden sql.NullInt64
		if err := db.QueryRow("SELECT h.id" + join + " AND a.id=2").Scan(&hidden); err != nil || hidden.Valid {
			t.Fatal(err, hidden)
		}
		for _, tc := range []struct {
			line   int
			detail row
		}{
			{881, row{"health": health, "executiveOwner": owner, "openRiskCount": risks}},
			{888, row{"health": health, "openRiskCount": risks}},
			{893, row{"openRiskCount": risks}},
			{926, row{"openRiskCount": id}},
			{929, row{"risks": risks}},
		} {
			line := tc.line
			q := names.Replace(docs[line])
			risk := line != 926
			want := []row{{"accountHealth": tc.detail}}
			if line == 881 || line == 888 {
				want[0]["name"] = name
			}
			if line >= 926 {
				want = append(want, row{"accountHealth": nil})
			}
			read, stats, deny = false, false, !risk
			checkListResult(t, db, api, docs[line], q, nil, row{"accounts": want})
			if read != risk || stats {
				t.Fatal(line, read, stats)
			}
			if risk {
				deny = true
				checkDenied(t, api, t.Context(), db, q, nil, 0)
			}
		}
	})
}
