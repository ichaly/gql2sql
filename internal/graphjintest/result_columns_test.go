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

func TestCompilerResultColumns(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/result_columns_test.go", 3, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"rc_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
		exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Discovery = &engine.Discovery{Exclude: exclude}
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		exec("CREATE TABLE rc_plans(id INTEGER PRIMARY KEY,name VARCHAR(40))")
		defer exec("DROP TABLE rc_plans")
		exec("CREATE TABLE rc_accounts(id INTEGER PRIMARY KEY,name VARCHAR(40),plan_id INTEGER,mrr_cents INTEGER,renews_at TIMESTAMP,FOREIGN KEY(plan_id) REFERENCES rc_plans(id))")
		defer exec("DROP TABLE rc_accounts")
		exec("INSERT INTO rc_plans VALUES(1,'growth')")
		exec("INSERT INTO rc_accounts VALUES(1,'Meridian',1,480000,'2026-12-01 00:00:00')")
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		names := strings.NewReplacer("plan_id", "planId", "mrr_cents", "mrrCents", "renews_at", "renewsAt", "count_id", "countId", "sum_mrr_cents", "sumMrrCents")
		check := func(line int, want string, columns ...string) {
			t.Helper()
			doc := names.Replace(docs[line])
			if line != 59 {
				doc = "query @columns " + doc
			}
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), c, doc, "", nil)
			data, err := json.Marshal(r.Data)
			if len(r.Errors) > 0 || result(data, err, []byte(want)).status != "matched" {
				t.Fatal(line, r.Errors, string(data))
			}
			if line == 59 {
				if len(r.Extensions) != 0 {
					t.Fatal(r.Extensions)
				}
				return
			}
			got := []string{}
			for _, col := range r.Extensions["columns"].([]engine.ResultColumn) {
				if col.Root != "accounts" || !strings.HasSuffix(col.Path, "."+col.Name) || col.Type == "" {
					t.Fatal(col)
				}
				got = append(got, col.Path+"/"+col.Role+"/"+col.Aggregate)
			}
			if !slices.Equal(got, columns) || c.statements != 1 {
				t.Fatal(line, got, c.statements)
			}
		}
		check(31, `{"accounts":[{"id":1,"name":"Meridian","planId":1,"mrrCents":480000,"renewsAt":"2026-12-01T00:00:00Z","plan":{"name":"growth"}}]}`, "accounts.id/key/", "accounts.mrrCents/measure/", "accounts.name/text/", "accounts.plan.name/text/", "accounts.planId/reference/", "accounts.renewsAt/time/")
		check(50, `{"accounts":[{"countId":1,"sumMrrCents":480000}]}`, "accounts.countId/measure/count", "accounts.sumMrrCents/measure/sum")
		check(59, `{"plans":[{"id":2}]}`)
		var n, sum, created int
		err = db.QueryRow("SELECT COUNT(a.id), SUM(a.mrr_cents), (SELECT COUNT(*) FROM rc_plans WHERE id=2 AND name='pro') FROM rc_accounts a JOIN rc_plans p ON p.id=a.plan_id WHERE a.id=1 AND a.name='Meridian' AND p.id=1 AND p.name='growth' AND a.renews_at='2026-12-01 00:00:00'").Scan(&n, &sum, &created)
		if err != nil || n != 1 || sum != 480000 || created != 1 {
			t.Fatal(n, sum, created, err)
		}
	})
}
