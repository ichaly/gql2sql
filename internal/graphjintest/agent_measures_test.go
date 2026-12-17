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

// Compare the operation reported to the client and the actual columns
// authorized by the engine. Neither an alias nor a comment proves a sum.
func TestMethodEvidence(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/internal/methodevidence/query_test.go", 16, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		var access []engine.Access
		deny := false
		cfg := engine.Config{NumericScalars: true, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			access = append(access, a)
			if deny {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: "A"}, nil
		}}
		for _, tc := range []struct {
			root   string
			cols   []string
			values string
		}{
			{"accounts", []string{"mrr_cents"}, "(1,'A',7),(2,'B',50),(3,'A',12)"},
			{"usageEvents", []string{"quantity"}, "(1,'A',2),(2,'B',5),(3,'A',4)"},
			{"products", []string{"price", "quantity", "price_other"}, "(1,'A',7,2,11,'sum_price'),(2,'B',50,5,22,'sum_price'),(3,'A',12,4,23,'other')"},
			{"invoices", []string{"amount_cents"}, "(1,'A',17),(2,'B',52),(3,'A',9)"},
		} {
			table := "proof_" + strings.ToLower(tc.root)
			fields := append([]string{"id"}, tc.cols...)
			columns := strings.Join(tc.cols, " INTEGER,") + " INTEGER"
			if tc.root == "products" {
				columns += ",name VARCHAR(24)"
				fields = append(fields, "name")
			}
			if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8)," + columns + ")"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + table)
			if _, err := db.Exec("INSERT INTO " + table + " VALUES" + tc.values); err != nil {
				t.Fatal(err)
			}
			cfg.Resources = append(cfg.Resources, engine.Resource{Table: table, PublicName: tc.root, Tenant: "tenant_id", Fields: fields, Sums: tc.cols})
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer api.Retire()

		check := func(lines []int, root, field, fn, expr string, measures ...string) {
			t.Helper()
			doc := "query @columns {" + root + "{" + field + "}}"
			name, _, _ := strings.Cut(field, ":")
			q := "SELECT " + expr + " FROM proof_" + strings.ToLower(root) + " WHERE tenant_id='A'"

			action := "stats"
			switch fn {
			case "count":
				action = "count"
			case "":
				action = "list"
				if name == "count_id" {
					doc = "query @columns " + docs[35]
					q += " ORDER BY id"
				} else {
					doc = strings.Replace(docs[26], "query sum_price", "query sum_price @columns", 1)
					q += " AND name='sum_price'"
				}
			}
			for _, line := range lines {
				if docs[line] == "" {
					t.Fatal(line)
				}
			}
			n := 1
			if name == "count_id" {
				n = 2
			}
			var values any
			if fn == "avg" {
				var mean float64
				if err := db.QueryRow(q).Scan(&mean); err != nil {
					t.Fatal(err)
				}
				values = []map[string]float64{{name: mean}}
			} else {
				values = compilerRows(t, db)(q, n, name)
			}
			want, _ := json.Marshal(map[string]any{root: values})
			access = nil
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), c, doc, "", nil)
			got, err := json.Marshal(r.Data)
			if c.statements != 1 || len(r.Errors) != 0 || result(got, err, want).status != "matched" {
				t.Fatal(lines, doc, r.Errors, string(got), string(want), c.statements)
			}
			columns := r.Extensions["columns"].([]engine.ResultColumn)
			if len(columns) != 1 || columns[0].Path != root+"."+name || columns[0].Aggregate != fn || len(access) != 1 || access[0].Action != action || !slices.Equal(access[0].Measures, measures) {
				t.Fatal(lines, columns, access)
			}
			deny = true
			checkDenied(t, api, t.Context(), db, doc, nil, 0)
			deny = false
		}
		check([]int{16, 17}, "accounts", "sumMrrCents", "sum", "SUM(mrr_cents)", "mrr_cents")
		check([]int{18, 19}, "usageEvents", "sumQuantity", "sum", "SUM(quantity)", "quantity")
		check([]int{20}, "usageEvents", "countRows", "count", "COUNT(*)")
		check([]int{21}, "products", "avgPrice", "avg", "AVG(price)", "price")
		check([]int{22}, "products", "sumPriceOther", "sum", "SUM(price_other)", "price_other")
		check([]int{23}, "products", "sumQuantity", "sum", "SUM(quantity)", "quantity")
		check([]int{25}, "products", "total:aggregate(expr:{sum:{mul:[{column:price},{column:quantity}]}})", "expression", "SUM(price*quantity)", "price", "quantity")
		check([]int{26}, "products", "sum_price", "", "price")
		check([]int{28}, "products", "countRows", "count", "COUNT(*)")
		check([]int{35}, "products", "count_id", "", "id")
		names := strings.NewReplacer("sum_amount_cents", "sumAmountCents", "sum_id", "sumId")
		cfg.Documents = []string{names.Replace(docs[52]), names.Replace(docs[76])}
		saved, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer saved.Retire()
		want := map[string]any{"invoices": compilerRows(t, db)("SELECT SUM(amount_cents) FROM proof_invoices WHERE tenant_id='A'", 1, "sumAmountCents")}
		checkOperationResult(t, db, saved, docs[52], "", "totals", nil, want)
		checkListResult(t, db, saved, docs[76], names.Replace(docs[76]), nil, want)
		for _, doc := range []string{names.Replace(docs[54]), names.Replace(docs[103]) + "\n", names.Replace(docs[103]) + "\r\n"} {
			if msg := rejectDocument(t, db, saved, doc); msg != "unregistered document" {
				t.Fatal(msg)
			}
		}
	})
}
