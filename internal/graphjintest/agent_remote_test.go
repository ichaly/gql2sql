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
