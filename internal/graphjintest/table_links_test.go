package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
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
