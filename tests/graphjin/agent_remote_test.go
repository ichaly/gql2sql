package graphjintest

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// A loader is reachable only from its parent. A standalone resource requires
// its own schema registration and policy, independent of any previous query.
func TestAgentRemotePath(t *testing.T) {
	cases := checkedInventory(t)
	demo := compilerDocuments(t, cases, "cmd/demo_catalog_evidence_test.go", 4)
	compilerDatabases(t, cases, "agent/remote_join_path_test.go", 10, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		for _, tc := range []compositeTable{
			{"path_accounts", "name VARCHAR(30),plan VARCHAR(10),status VARCHAR(10)", "(1,'A','Meridian Robotics','pro','active'),(2,'B','Meridian Robotics','pro','active'),(3,'A','a: b','basic','active')"},
			{"path_health", "health INTEGER", "(1,'A',82),(2,'B',50)"},
		} {
			if _, err := db.Exec("CREATE TABLE " + tc.table + "(id INTEGER PRIMARY KEY,tenant VARCHAR(4)," + tc.columns + ")"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + tc.table)
			if _, err := db.Exec("INSERT INTO " + tc.table + " VALUES" + tc.values); err != nil {
				t.Fatal(err)
			}
		}
		loads := 0
		loader := engine.Loader{Key: "id", Type: gql.NewObject(gql.ObjectConfig{Name: "HealthReport", Fields: gql.Fields{"health": {Type: gql.Int}, "openRiskCount": {Type: gql.Int}}}), Load: func(_ context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
			loads++
			if !slices.Equal(keys, []string{"1"}) {
				t.Errorf("keys %v", keys)
			}
			return row{"1": row{"health": 82, "openRiskCount": 3}}, nil
		}}
		deny := false
		cfg := engine.Config{NumericScalars: true, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			if deny && slices.Contains(a.Reads, "accountHealth") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: "A"}, nil
		}, Resources: []engine.Resource{{Table: "path_accounts", PublicName: "accounts", Tenant: "tenant", Fields: []string{"id", "name", "plan", "status"}, Loaders: map[string]engine.Loader{"accountHealth": loader}}}}
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer api.Retire()
		names := strings.NewReplacer("account_health", "accountHealth", "account_id", "accountId", "open_risk_count", "openRiskCount", "open_risks", "openRisks", "health_color", "healthColor")
		for _, line := range []int{103, 140, 241} {
			msg := rejectDocument(t, db, api, names.Replace(docs[line]))
			if line == 103 && !strings.Contains(msg, "Syntax Error") || line != 103 && !strings.Contains(msg, `Cannot query field "accountHealth"`) {
				t.Fatal(line, msg)
			}
		}
		check := func(line int, rows ...row) {
			t.Helper()
			checkListResult(t, db, api, docs[line], names.Replace(docs[line]), nil, row{"accounts": rows})
		}
		control := compilerRows(t, db)
		check(109, control("SELECT id FROM path_accounts WHERE tenant='A' AND plan='pro' AND status='active'", 1, "id")...)
		check(110, row{"id": 1, "alias": "Meridian Robotics", "other": "pro"}, row{"id": 3, "alias": "a: b", "other": "basic"})
		check(111, control("SELECT id FROM path_accounts WHERE tenant='A' AND name='a: b'", 1, "id")...)
		check(186, control("SELECT name FROM path_accounts WHERE tenant='A' AND id=1", 1, "name")...)
		deny = true
		checkDenied(t, api, t.Context(), db, names.Replace(docs[169]), nil, 0)
		deny = false
		if loads != 0 {
			t.Fatal(loads)
		}
		check(108, row{"id": 1, "name": "Meridian Robotics", "accountHealth": row{"health": 82}})
		check(169, row{"name": "Meridian Robotics", "accountHealth": row{"health": 82, "openRiskCount": 3}})
		if loads != 2 {
			t.Fatal(loads)
		}
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(t.Context(), counter, names.Replace(demo[345]), "", nil)
		if len(r.Errors) != 2 || r.Data != nil || counter.statements != 0 || loads != 2 {
			t.Fatal(r.Errors, r.Data, counter.statements, loads)
		}
		if r.Errors[0].Message != `Cannot query field "openRisks" on type "HealthReport". Did you mean "openRiskCount"?` || r.Errors[0].Extensions != nil ||
			r.Errors[1].Message != `Cannot query field "healthColor" on type "HealthReport". Did you mean "health"?` || r.Errors[1].Extensions != nil {
			t.Fatalf("%+v %v SQL=%d loads=%d", r.Errors, r.Errors[0].Extensions, counter.statements, loads)
		}
		checkListResult(t, db, api, demo[336], names.Replace(demo[336]), nil, row{"accounts": []row{{"id": 1, "name": "Meridian Robotics", "accountHealth": row{"health": 82, "openRiskCount": 3}}}})
		if loads != 3 {
			t.Fatal(loads)
		}
		cfg.Resources = []engine.Resource{{Table: "path_health", PublicName: "accountHealth", Tenant: "tenant", Fields: []string{"id", "health"}}}
		standalone, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer standalone.Retire()
		checkListResult(t, db, standalone, docs[200], names.Replace(docs[200]), nil, row{"accountHealth": control("SELECT health FROM path_health WHERE tenant='A'", 1, "health")})
	})
}

// The operator supplies the health source. Each request should load exactly
// the visible account keys in one batch, even after the source changes.
func TestDemoEvidence(t *testing.T) {
	cases := checkedInventory(t)
	store := compilerDocuments(t, cases, "cmd/postgres_store_test.go", 10)
	sample := compilerDocuments(t, cases, "cmd/sample_data_test.go", 1)
	start := compilerDocuments(t, cases, "cmd/start_config_test.go", 2)
	verify := compilerDocuments(t, cases, "serv/tasks_verify_test.go", 4)
	customers := compilerDocuments(t, cases, "cmd/cmd_demo_test.go", 1)
	compilerDatabases(t, cases, "cmd/demo_account_health_test.go", 3, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("evidence_")
		const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
		addAgentTables(t, db, &cfg,
			agentFixture{"accounts", head + "name VARCHAR(32)", "(1,'A','Meridian Robotics'),(2,'A','Ash'),(3,'A','Elm'),(4,'A','Fir'),(5,'B','Other')", "id name"},
			agentFixture{"customers", head + "name VARCHAR(16)", "(1,'A','Ada'),(2,'A','Bo'),(3,'B','Other')", "id name"},
			agentFixture{"orders", head + "customer_id INTEGER,total INTEGER,status VARCHAR(8),FOREIGN KEY(customer_id) REFERENCES evidence_customers(id)", "(1,'A',1,10,'late'),(2,'A',1,25,'paid'),(3,'A',2,7,'late'),(4,'B',3,90,'late')", "id customer_id total status"})
		cfg.Resources[2].Relations = map[string]string{"customer": "customer_id"}
		cfg.Resources[2].Operations = []string{"get", "list", "count", "stats", "create", "update", "delete"}
		reports := row{"1": row{"health": "red", "executiveOwner": "Avery Chen", "openRiskCount": 4}, "2": row{"health": "green", "openRiskCount": 0}, "3": row{"health": "yellow", "openRiskCount": 1}, "4": row{"health": "red", "openRiskCount": 3}}
		var batches [][]string
		cfg.Resources[0].Loaders = map[string]engine.Loader{"accountHealth": {Key: "id", Type: gql.NewObject(gql.ObjectConfig{Name: "AccountHealth", Fields: gql.Fields{"health": {Type: gql.String}, "executiveOwner": {Type: gql.String}, "openRiskCount": {Type: gql.Int}}}), Load: func(_ context.Context, _ engine.Runner, keys []string) (row, error) {
			batches = append(batches, slices.Clone(keys))
			out := row{}
			for _, key := range keys {
				out[key] = reports[key]
			}
			return out, nil
		}}}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		explicit := func(doc string) string {
			t.Helper()
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(doc, err)
			}
			return q
		}
		read := func(doc, root string, want []row) {
			t.Helper()
			q := explicit(doc)
			checkListResult(t, db, api, doc, q, nil, row{root: want})
			checkDenied(t, api, context.WithValue(t.Context(), exampleDenied{}, root), db, q, nil, 0)
		}
		for _, tc := range []struct {
			line int
			want []row
			keys []string
		}{
			{135, []row{{"name": "Meridian Robotics", "account_health": row{"health": "red", "executive_owner": "Avery Chen", "open_risk_count": 4}}}, []string{"1"}},
			{147, []row{{"id": 1, "account_health": row{"health": "red", "open_risk_count": 4}}, {"id": 2, "account_health": row{"health": "green", "open_risk_count": 0}}, {"id": 3, "account_health": row{"health": "yellow", "open_risk_count": 1}}, {"id": 4, "account_health": row{"health": "red", "open_risk_count": 3}}}, []string{"1", "2", "3", "4"}},
			{199, []row{{"name": "Meridian Robotics", "account_health": row{"health": "blue", "executive_owner": "Operator Own", "open_risk_count": 9}}}, []string{"1"}},
		} {
			if tc.line == 199 {
				reports["1"] = row{"health": "blue", "executiveOwner": "Operator Own", "openRiskCount": 9}
			}
			batches = nil
			read(docs[tc.line], "accounts", tc.want)
			if len(batches) != 1 {
				t.Fatal(tc.line, batches)
			}
			slices.Sort(batches[0])
			if !slices.Equal(batches[0], tc.keys) {
				t.Fatal(tc.line, batches)
			}
		}
		read(customers[386], "customers", exampleRows(t, db, "id name", "evidence_customers r WHERE tenant='A' ORDER BY id", 2))
		read(store[153], "orders", exampleRows(t, db, "id total customer.name", "evidence_orders r JOIN evidence_customers customer ON r.customer_id=customer.id AND r.tenant=customer.tenant WHERE r.tenant='A' ORDER BY r.id", 3))
		for _, doc := range []string{store[357], sample[174], start[446], start[590]} {
			read(doc, "orders", exampleRows(t, db, "id total", "evidence_orders r WHERE tenant='A' ORDER BY id", 3))
		}
		late := explicit(strings.Replace(verify[18], "%s", "Late", 1))
		locked, err := api.WithDocuments([]string{late})
		if err != nil {
			t.Fatal(err)
		}
		checkOperationResult(t, db, locked, "saved", "", "Late", nil, row{"orders": exampleRows(t, db, "id status", "evidence_orders r WHERE tenant='A' AND status='late' ORDER BY id", 2)})
		for _, line := range []int{356, 365} {
			if msg := rejectDocument(t, db, locked, verify[line]); msg != "unregistered document" {
				t.Fatal(line, msg)
			}
		}
	})
}
