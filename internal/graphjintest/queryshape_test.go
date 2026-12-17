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
