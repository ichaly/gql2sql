package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Fixtures use simple, semicolon-separated statements. Exclude existing
// tables and drop only tables created here, in reverse dependency order.
func sourceTables(t *testing.T, db *sql.DB, d database, seed string) engine.Config {
	t.Helper()
	cfg := engine.Config{}
	exclude, err := cfg.CatalogTables(t.Context(), db, d.dialect)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Discovery = &engine.Discovery{Exclude: exclude}
	for stmt := range strings.SplitSeq(seed, ";") {
		stmt = strings.TrimSpace(stmt)
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(stmt, err)
		}
		if strings.HasPrefix(stmt, "CREATE TABLE ") {
			table := strings.Fields(stmt)[2]
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE " + table); err != nil {
					t.Error(err)
				}
			})
		}
	}
	return cfg
}

// The pinned upstream fixture uses SQLite. Keep its original rows and query
// texts, including nullable paths, two parents and parallel foreign keys.
func TestRelatedSourceRules(t *testing.T) {
	inv := checkedInventory(t)
	const source = "core/source_access_related_test.go"
	b, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), source))
	if err != nil {
		t.Fatal(err)
	}
	_, tail, ok := strings.Cut(string(b), "db.Exec(\x60")
	seed, _, end := strings.Cut(tail, "\x60)")
	if !ok || !end {
		t.Fatal("missing relatedRulesDB")
	}
	compilerDatabases(t, inv, source, 28, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		// MySQL ignores inline REFERENCES. Keep the pinned columns and data,
		// expressing each link as a table constraint on that dialect.
		statements := seed
		if d.name == "mysql" {
			fk := regexp.MustCompile(`(\w+) INTEGER REFERENCES`)
			statements = fk.ReplaceAllString(seed, "$1 INTEGER, FOREIGN KEY ($1) REFERENCES")
		}
		checkRelatedRules(t, db, d, sourceTables(t, db, d, statements), docs)
	})
}

func checkRelatedRules(t *testing.T, db *sql.DB, d database, cfg engine.Config, source map[int]string) {
	type row = map[string]any
	type caller struct {
		enterprise, optOut bool
		email, deny        string
	}
	var role caller
	cfg.Policy = func(_ context.Context, a engine.Access) (engine.Grant, error) {
		g := engine.Grant{Inherit: !(role.optOut && a.PublicName == "invoices")}
		switch {
		case a.PublicName == role.deny:
			return engine.Grant{}, engine.ErrFieldDenied
		case a.PublicName == "accounts" && role.enterprise:
			g.Match = row{"plan": "enterprise"}
		case a.PublicName == "people" && role.email != "":
			g.Match = row{"email": role.email}
		}
		return g, nil
	}
	api, err := engine.New(t.Context(), db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), api)
	if err != nil {
		t.Fatal(err)
	}
	docs := map[int]string{}
	for line, query := range source {
		if !strings.HasPrefix(query, "query") {
			continue
		}
		if d.name == "sqlite" {
			query = strings.Replace(query, "gt: 0", `gt: "0"`, 1)
		}
		docs[line], err = schema.explicit(query, nil)
		if err != nil {
			t.Fatal(line, err)
		}
	}
	check := func(line int, want row) {
		t.Helper()
		q := docs[line]
		if q == "" {
			t.Fatal("missing query", line)
		}
		if want == nil {
			checkDenied(t, api, t.Context(), db, q, nil, 0)
			return
		}
		checkListResult(t, db, api, q, q, nil, want)
	}
	ids := func(name string, values ...int) row {
		rows := make([]row, len(values))
		for i, id := range values {
			rows[i] = row{"id": strconv.Itoa(id)}
		}
		return row{name: rows}
	}
	invoices := ids("invoices", 1, 2, 3, 4, 5, 6)
	accounts := ids("accounts", 1, 2, 3)
	subscriptions := ids("subscriptions", 1, 2, 3)
	payments := ids("payments", 1, 2, 3, 4)
	for line, want := range map[int]row{113: accounts, 114: subscriptions, 117: invoices, 119: payments, 121: invoices, 241: invoices} {
		check(line, want)
	}
	role = caller{enterprise: true}
	check(113, ids("accounts", 1, 3))
	check(114, ids("subscriptions", 1, 3))
	check(119, ids("payments", 1, 4))
	check(121, ids("invoices", 1, 3, 4))
	checkInvoices := func() {
		t.Helper()
		const totals = `SELECT count(*),sum(i.amount) FROM invoices i
JOIN accounts a ON a.id=i.account_id JOIN subscriptions s ON s.id=i.subscription_id
JOIN accounts b ON s.account_id=b.id WHERE a.plan='enterprise' AND b.plan='enterprise'`
		var count, amount int
		if err := db.QueryRow(totals).Scan(&count, &amount); err != nil || count != 3 || amount != 800 {
			t.Fatal(count, amount, err)
		}
		check(117, ids("invoices", 1, 3, 4))
		check(132, row{"invoices": []row{{"count_id": strconv.Itoa(count), "sum_amount": strconv.Itoa(amount)}}})
	}
	checkInvoices()
	check(135, row{"subscriptions": []row{{"count_id": "2", "sum_seats": "17"}}})
	check(138, row{"payments": []row{{"sum_amount": "500"}}})
	account := row{"plan": "enterprise"}
	check(142, row{"invoices": []row{{"id": "1", "account": account}, {"id": "3", "account": account}, {"id": "4", "account": account}}})
	check(146, row{"accounts": []row{{"id": "1", "invoices": []row{{"id": "1"}, {"id": "4"}}}, {"id": "3", "invoices": []row{{"id": "3"}}}}})
	role.optOut = true
	check(167, invoices)
	check(170, row{"invoices": []row{{"count_id": "6", "sum_amount": "2100"}}})
	check(173, payments)
	check(177, ids("subscriptions", 1, 3))
	check(182, row{"invoices": []row{{"id": "2", "account": nil}}})
	// A blocked inherited parent denies the whole read under H01.
	role = caller{enterprise: true, deny: "invoices"}
	for _, line := range []int{194, 197, 201} {
		check(line, nil)
	}
	role = caller{deny: "accounts"}
	check(206, nil)
	role = caller{email: "ann@acme.example"}
	check(220, ids("tickets", 1, 2))
	check(223, row{"tickets": []row{{"count_id": "2"}}})
	check(232, accounts)
	// The original invoice pairs agree on the account. Make each path
	// fail independently and verify the unconnected table remains visible.
	if _, err := db.Exec("INSERT INTO invoices VALUES (7,1,2,700),(8,2,1,800)"); err != nil {
		t.Fatal(err)
	}
	role = caller{enterprise: true}
	checkInvoices()
	checkListResult(t, db, api, "unrelated", "{notes{id}}", nil, ids("notes", 1))
	role = caller{}
	check(241, ids("invoices", 1, 2, 3, 4, 5, 6, 7, 8))
	if len(docs) != 23 {
		t.Fatalf("expected 23 query positions, got %d", len(docs))
	}
}

// The host selects the published schema before validation. Excluded tables
// must have the same GraphQL surface as physically absent tables.
func TestHiddenSourceTables(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/source_access_hidden_test.go", 13, checkHiddenTables)
}

func checkHiddenTables(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	type anonymous struct{}
	build := func(cfg engine.Config, prefix string, hidden ...string) *engine.Engine {
		cfg.ReadOnly = true
		cfg.StripTablePrefixes = []string{prefix}
		cfg.Discovery = &engine.Discovery{Exclude: slices.Concat(cfg.Discovery.Exclude, hidden)}
		cfg.Policy = func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
			if ctx.Value(anonymous{}) != nil {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{}, nil
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	bare := build(sourceTables(t, db, d, `CREATE TABLE bare_invoices (id INTEGER PRIMARY KEY, order_id INTEGER, customer_id INTEGER);
INSERT INTO bare_invoices VALUES(1,NULL,NULL)`), "bare_")
	cfg := sourceTables(t, db, d, `CREATE TABLE hidden_orders (id INTEGER PRIMARY KEY);
CREATE TABLE hidden_customers (id INTEGER PRIMARY KEY);
INSERT INTO hidden_customers VALUES(7);
CREATE TABLE _graphjin_messages (id VARCHAR(32) PRIMARY KEY);
CREATE TABLE hidden_invoices (id INTEGER PRIMARY KEY, order_id INTEGER, customer_id INTEGER,
 FOREIGN KEY(order_id) REFERENCES hidden_orders(id), FOREIGN KEY(customer_id) REFERENCES hidden_customers(id));
INSERT INTO hidden_invoices VALUES(1,NULL,NULL)`)
	full := build(cfg, "hidden_", "hidden_orders", "_graphjin_messages", "hidden_customers")
	admin := build(cfg, "hidden_", "hidden_orders", "_graphjin_messages")
	var baseline clientSchema
	for _, api := range []*engine.Engine{full, bare, admin} {
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		if api == full {
			baseline = schema
		} else if api == bare && !reflect.DeepEqual(baseline, schema) {
			t.Fatal("excluded tables changed the introspected schema")
		}
		for _, table := range []string{"orders", "customers", "graphjinMessages"} {
			_, exists := findField(schema["Query"].Fields, table)
			if exists != (table == "customers" && api == admin) {
				t.Fatal(table, exists)
			}
		}
	}
	invalid := func(api *engine.Engine, q string) string {
		t.Helper()
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(t.Context(), counter, q, "", nil)
		if len(r.Errors) != 1 || r.Data != nil || counter.statements != 0 || !strings.Contains(r.Errors[0].Message, "Cannot query field") {
			t.Fatal(q, r.Errors, counter.statements)
		}
		return r.Errors[0].Message
	}
	anon := context.WithValue(t.Context(), anonymous{}, true)
	for line, q := range docs {
		if line == 62 { // graphQLError helper call, not a document.
			continue
		}
		if line == 141 {
			for _, api := range []*engine.Engine{full, bare} {
				checkDenied(t, api, anon, db, q, nil, 0)
				checkListResult(t, db, api, q, q, nil, map[string]any{"invoices": []map[string]string{{"id": "1"}}})
			}
			continue
		}
		got, want := invalid(full, q), invalid(bare, q)
		if got != want {
			t.Fatal(q, got, want)
		}
		if line == 121 && got != `Cannot query field "invoice" on type "Query". Did you mean "invoices"?` {
			t.Fatal(got)
		}
		if _, hint, ok := strings.Cut(got, " Did you mean "); ok {
			for _, hidden := range []string{`"orders"`, `"customers"`, `"graphjinMessages"`} {
				if strings.Contains(hint, hidden) {
					t.Fatal(hint)
				}
			}
		}
		if line == 127 {
			checkDenied(t, admin, anon, db, q, nil, 0)
			checkListResult(t, db, admin, q, q, nil, map[string]any{"customers": []map[string]string{{"id": "7"}}})
		}
	}
}

// The host selects roles. The same compiled engine must re-evaluate tenant,
// visible columns and the region predicate for each caller.
func TestSourceModeGrants(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/source_access_grants_test.go", 12, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		for _, line := range []int{54, 118, 316} {
			if docs[line] != `{ region: { eq: "emea" } }` {
				t.Fatal(line, docs[line])
			}
		}
		if docs[243] != `{ region: { eq: $user_email } }` {
			t.Fatal(docs[243])
		}
		sourceTables(t, db, d, `CREATE TABLE grant_orders (id INTEGER PRIMARY KEY,account_id VARCHAR(20),region VARCHAR(24),amount INTEGER);
INSERT INTO grant_orders VALUES(1,'acct_1','emea',10),(2,'acct_1','apac',20),(3,'acct_2','emea',30),(4,'acct_3','a@example.test',40),(5,'acct_3','b@example.test',50);
CREATE TABLE grant_notes (id INTEGER PRIMARY KEY,body VARCHAR(30));
INSERT INTO grant_notes VALUES(1,'original')`)
		type caller struct {
			account string
			roles   []string
		}
		type subject struct{}
		type email struct{}
		cfg := engine.Config{NumericScalars: true, Resources: []engine.Resource{
			{Table: "grant_orders", PublicName: "orders", Tenant: "account_id", Fields: []string{"id", "region", "amount"}},
			{Table: "grant_notes", PublicName: "notes", Fields: []string{"id", "body"}, Writable: []string{"body"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}},
		}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			who, _ := ctx.Value(subject{}).(caller)
			if a.PublicName == "notes" {
				if who.account == "" || slices.Contains(who.roles, "finance") {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				return engine.Grant{}, nil
			}
			g := engine.Grant{Tenant: who.account}
			if slices.Contains(who.roles, "sales") {
				// Sales adds all regions, so only the common columns are readable.
				if slices.Contains(a.Fields(), "amount") {
					return g, engine.ErrFieldDenied
				}
			} else if slices.Contains(who.roles, "finance") {
				region, _ := ctx.Value(email{}).(string)
				if region == "" {
					region = "emea"
				}
				g.Match = map[string]any{"region": region}
			}
			return g, nil
		}}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		for _, tc := range []struct {
			account     string
			roles       []string
			line, count int
			extra       string
		}{
			{"acct_1", []string{"finance"}, 362, 1, " AND region='emea'"},
			{"acct_1", nil, 362, 2, ""},
			{"acct_1", []string{"sales", "finance"}, 373, 2, ""},
			{"acct_1", []string{"finance", "sales"}, 373, 2, ""},
			{"acct_2", []string{"finance"}, 362, 1, " AND region='emea'"},
		} {
			ctx := context.WithValue(t.Context(), subject{}, caller{tc.account, tc.roles})
			q := strings.Replace(docs[tc.line], "order_by", "orderBy", 1)
			col := "amount"
			if tc.line == 373 {
				col = "region"
			}
			want := control("SELECT id,"+col+" FROM grant_orders WHERE account_id='"+tc.account+"'"+tc.extra+" ORDER BY id", tc.count, "id", col)
			checkOperationAs(t, ctx, db, api, q, q, "", nil, map[string]any{"orders": want})
		}
		for _, roles := range [][]string{{"sales"}, {"sales", "finance"}, {"finance", "sales"}} {
			ctx := context.WithValue(t.Context(), subject{}, caller{"acct_1", roles})
			for _, q := range []string{docs[365], docs[376], `{orders{total:amount}}`, `{orders(where:{amount:{gt:0}}){id}}`, `{orders(orderBy:{amount:desc}){id}}`} {
				checkDenied(t, api, ctx, db, q, nil, 0)
			}
		}
		checkDenied(t, api, t.Context(), db, docs[365], nil, 0)
		t.Run("whole_table", func(t *testing.T) {
			finance := context.WithValue(t.Context(), subject{}, caller{"acct_3", []string{"finance"}})
			finance = context.WithValue(finance, email{}, "a@example.test")
			const read = "{notes{id body}}"
			for _, q := range []string{
				read,
				`mutation{notes(insert:{id:2,body:"new"}){id}}`,
				`mutation{notes(id:1,update:{body:"new"}){id}}`,
				`mutation{notes(upsert:{id:1,body:"new"}){id}}`,
				`mutation{notes(id:1,delete:true){id}}`,
			} {
				checkDenied(t, api, finance, db, q, nil, 0)
			}
			type row = map[string]any
			sales := context.WithValue(t.Context(), subject{}, caller{"acct_3", []string{"sales"}})
			want := control("SELECT id,region,amount FROM grant_orders WHERE account_id='acct_3' AND region='a@example.test'", 1, "id", "region", "amount")
			checkOperationAs(t, finance, db, api, docs[243], "{orders{id region amount}}", "", row{"user_email": "b@example.test"}, row{"orders": want})
			checkOperationAs(t, sales, db, api, "sales", read, "", nil, row{"notes": []row{{"id": 1, "body": "original"}}})
		})
	})
}

// The account column is private. Verify the physical account independently
// even when a caller supplies a different account in the variables object.
func TestCompilerSourceAccounts(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/source_access_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		if docs[54] != "{ account_id: { eq: $account_id } }" || docs[214] != docs[220] {
			t.Fatal(docs)
		}
		type subject struct{}
		type identity struct {
			account string
			admin   bool
		}
		type row = map[string]any
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"src_"}, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			actor, _ := ctx.Value(subject{}).(identity)
			switch a.PublicName {
			case "countries":
				return engine.Grant{}, nil
			case "internalEvents", "invoices":
				return engine.Grant{}, engine.ErrResourceNotFound
			case "auditLogs":
				if !actor.admin {
					return engine.Grant{}, engine.ErrFieldDenied
				}
			}
			return engine.Grant{Tenant: actor.account}, nil
		}}
		for _, table := range []string{"users", "orders", "internal_events", "audit_logs", "countries", "invoices"} {
			r := engine.Resource{Table: "src_" + table, Fields: []string{"id"}, Operations: []string{"list"}}
			columns, values := "", "(1),(2)"
			if table != "countries" && table != "invoices" {
				r.Tenant = "account_id"
				columns = ",account_id VARCHAR(24) NOT NULL"
				values = "(1,'acct_1'),(2,'acct_2')"
			}
			if table == "orders" {
				columns += ",amount INTEGER"
				values = "(1,'acct_1',22),(2,'acct_2',44)"
				r.Fields = append(r.Fields, "amount")
				r.Writable = []string{"amount"}
				r.Operations = append(r.Operations, "create", "update")
			}
			if _, err := db.Exec("CREATE TABLE " + r.Table + "(id INTEGER PRIMARY KEY" + columns + ")"); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := db.Exec("DROP TABLE " + r.Table); err != nil {
					t.Error(err)
				}
			})
			if _, err := db.Exec("INSERT INTO " + r.Table + " VALUES" + values); err != nil {
				t.Fatal(err)
			}
			cfg.Resources = append(cfg.Resources, r)
		}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		actor := context.WithValue(t.Context(), subject{}, identity{"acct_1", false})
		admin := context.WithValue(t.Context(), subject{}, identity{"acct_1", true})
		reject := func(ctx context.Context, doc, msg string) {
			t.Helper()
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(ctx, c, doc, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != msg || r.Data != nil || c.statements != 0 {
				t.Fatal(doc, r.Errors, r.Data, c.statements)
			}
		}
		intro := &queryCounter{Runner: db}
		meta := api.ExecuteOn(actor, intro, "{__schema{mutationType{fields{name args{name}}}}}", "", nil)
		var out struct {
			Schema struct {
				MutationType struct {
					Fields []struct {
						Name string
						Args []struct{ Name string }
					}
				}
			} `json:"__schema"`
		}
		data, err := json.Marshal(meta.Data)
		if err != nil || json.Unmarshal(data, &out) != nil || len(meta.Errors) > 0 || intro.statements != 0 {
			t.Fatal(err, meta.Errors, string(data))
		}
		fields := out.Schema.MutationType.Fields
		if len(fields) != 1 || fields[0].Name != "orders" {
			t.Fatal(fields)
		}
		var ops []string
		for _, arg := range fields[0].Args {
			if slices.Contains([]string{"insert", "update", "delete"}, arg.Name) {
				ops = append(ops, arg.Name)
			}
		}
		slices.Sort(ops)
		if !slices.Equal(ops, []string{"insert", "update"}) {
			t.Fatal(ops)
		}
		reject(actor, strings.Replace(docs[174], "internal_events", "internalEvents", 1), "resource not found")
		reject(actor, "{invoices{id}}", "resource not found")
		checkDenied(t, api, actor, db, "{auditLogs{id}}", nil, 0)
		reject(actor, strings.Replace(docs[214], "account_id", "accountId", 1), `Cannot query field "accountId" on type "Users".`)
		query := strings.Replace(docs[214], " account_id", "", 1)
		checkDenied(t, api, t.Context(), db, query, row{"account_id": "acct_1"}, 0)
		control := compilerRows(t, db)
		checkListResult(t, db, api, "public", "{countries{id}}", nil, row{"countries": control("SELECT id FROM src_countries ORDER BY id", 2, "id")})
		for _, tc := range []struct {
			ctx              context.Context
			doc, root, table string
		}{
			{actor, query, "users", "users"}, {admin, "{auditLogs{id}}", "auditLogs", "audit_logs"}, {actor, "{orders{id}}", "orders", "orders"},
		} {
			want := control("SELECT id FROM src_"+tc.table+" WHERE account_id='acct_1'", 1, "id")
			checkOperationAs(t, tc.ctx, db, api, tc.root, tc.doc, "", row{"account_id": "acct_2"}, row{tc.root: want})
		}
		r := api.Execute(actor, "mutation{orders(insert:{id:3,amount:55}){id amount}}", "", row{"account_id": "acct_2"})
		raw, err := json.Marshal(r.Data)
		if err != nil || len(r.Errors) != 0 || string(raw) != `{"orders":[{"amount":55,"id":3}]}` {
			t.Fatal(r.Errors, string(raw), err)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM src_orders WHERE (id=3 AND account_id='acct_1' AND amount=55) OR (id=2 AND account_id='acct_2' AND amount=44) OR (id=1 AND account_id='acct_1' AND amount=22)").Scan(&n); err != nil || n != 3 {
			t.Fatal(err, n)
		}
	})
}

// API sources use the instance connection and explicit policy. Renaming a
// table must not create an extra route or change the physical row predicate.
func TestAPISourceRules(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "core/api_service_test.go", 1, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		if docs[51] != "{ user_id: { eq: $user_id } }" {
			t.Fatal(docs)
		}
		if _, err := db.Exec("CREATE TABLE api_orders(id INTEGER PRIMARY KEY,user_id INTEGER NOT NULL)"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE api_orders")
		if _, err := db.Exec("INSERT INTO api_orders VALUES (1,1),(2,2),(3,1)"); err != nil {
			t.Fatal(err)
		}
		type row = map[string]any
		var user int
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "api_orders", PublicName: "shopOrders", Fields: []string{"id", "user_id"}}}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if user == 0 || a.PublicName != "shopOrders" {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Match: row{"user_id": user}}, nil
		}})
		if err != nil {
			t.Fatal(err)
		}
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		if fields := schema["Query"].Fields; len(fields) != 1 || fields[0].Name != "shopOrders" {
			t.Fatal("unexpected roots", fields)
		}
		control := compilerRows(t, db)
		const list = "{shopOrders(orderBy:{id:desc}){id userId}}"
		for _, tc := range []struct {
			actor, count int
			id           string
		}{{1, 2, ""}, {2, 1, ""}, {1, 1, "3"}, {2, 0, "3"}, {1, 0, "9"}, {1, 2, ""}} {
			user = tc.actor
			q, where := list, " WHERE user_id="+strconv.Itoa(user)
			if tc.id != "" {
				q = "{shopOrders(id:" + tc.id + "){id userId}}"
				where += " AND id=" + tc.id
			}
			if _, err := schema.explicit(q, nil); err != nil {
				t.Fatal(q, err)
			}
			want := control("SELECT id,user_id FROM api_orders"+where+" ORDER BY id DESC", tc.count, "id", "userId")
			checkListResult(t, db, api, docs[51], q, nil, row{"shopOrders": want})
		}
		user = 0
		checkDenied(t, api, t.Context(), db, list, nil, 0)
	})
}
