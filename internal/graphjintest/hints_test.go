package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

func TestCompilerFieldHints(t *testing.T) {
	cases := checkedInventory(t)
	repair := compilerDocuments(t, cases, "core/error_repair_test.go", 7)
	cols := compilerDocuments(t, cases, "core/internal/qcode/selected_column_hint_test.go", 3)
	compilerDatabases(t, cases, "core/internal/qcode/table_suggestion_test.go", 7, func(t *testing.T, db *sql.DB, d database, roots map[int]string) {
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		create := func(name, fields string) {
			exec("CREATE TABLE " + name + "(id INTEGER PRIMARY KEY" + fields + ")")
			t.Cleanup(func() { exec("DROP TABLE " + name) })
		}
		create("hint_tickets", ",status VARCHAR(20),severity VARCHAR(20),resolution_note VARCHAR(40),private_note VARCHAR(40),created_at INTEGER")
		create("hint_policies", "")
		exec("INSERT INTO hint_tickets(id,resolution_note) VALUES(7,'done')")
		build := func(resources []engine.Resource) *engine.Engine {
			api, err := engine.New(t.Context(), db, d.dialect, engine.Config{Resources: resources, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
			if err != nil {
				t.Fatal(err)
			}
			return api
		}
		api := build([]engine.Resource{
			{Table: "hint_tickets", PublicName: "supportTickets", Fields: []string{"id", "status", "severity", "resolution_note"}},
			{Table: "hint_policies", PublicName: "slaPolicies", Fields: []string{"id"}},
		})
		list := func(names ...string) map[string]any { return map[string]any{"availableFields": names, "remaining": 0} }
		checkFieldHint(t, db, api, repair[10], "orders_aggregate", "Query", "", list("slaPolicies", "supportTickets"))
		checkFieldHint(t, db, api, repair[55], "policies", "Query", "slaPolicies", nil)
		checkFieldHint(t, db, api, repair[68], "warehouses", "Query", "", list("slaPolicies", "supportTickets"))
		create("hint_events", "")
		multi := build([]engine.Resource{
			{Table: "hint_tickets", PublicName: "supportTickets", Fields: []string{"id"}},
			{Table: "hint_events", PublicName: "ticketEvents", Fields: []string{"id"}},
		})
		checkFieldHint(t, db, multi, repair[81], "ticket", "Query", "ticketEvents", list("supportTickets", "ticketEvents"))
		accounts := build([]engine.Resource{{Table: "hint_tickets", PublicName: "accounts", Fields: []string{"id"}}})
		if msg := rejectDocument(t, db, accounts, repair[39]); !strings.Contains(msg, "Syntax Error") {
			t.Fatal(msg)
		}
		const sqlID = "SELECT id,resolution_note FROM hint_tickets"
		var id, note string
		if err := db.QueryRow(sqlID).Scan(&id, &note); err != nil {
			t.Fatal(err)
		}
		rows := []map[string]string{{"id": id}}
		checkListResult(t, db, accounts, sqlID, repair[44], nil, map[string]any{"accounts": rows})
		users := build([]engine.Resource{{Table: "hint_tickets", PublicName: "users", Fields: []string{"id", "created_at"}}})
		checkListResult(t, db, users, sqlID, repair[29], nil, map[string]any{"users": rows})
		// Upstream passes a synthetic error separately. Supply its actual invalid predicate.
		c := &queryCounter{Runner: db}
		r := users.ExecuteOn(t.Context(), c, strings.Replace(repair[29], "users", "users(where:{createdAt:{gte:{max:createdAt}}})", 1), "", nil)
		if len(r.Errors) != 1 || r.Data != nil || c.statements != 0 || !reflect.DeepEqual(r.Errors[0].Extensions, map[string]any{"hint": "Query max of createdAt first, then pass the returned scalar to gte."}) {
			t.Fatal(r.Errors, r.Data, c.statements)
		}
		for _, line := range []int{43, 103} {
			checkFieldHint(t, db, api, roots[line], "policies", "Query", "slaPolicies", nil)
		}
		checkFieldHint(t, db, api, roots[60], "ticket", "Query", "supportTickets", nil)
		for line, name := range map[int]string{71: "warehouses", 89: "companies", 153: "users_aggregate"} {
			checkFieldHint(t, db, api, roots[line], name, "Query", "", list("slaPolicies", "supportTickets"))
		}
		public := strings.NewReplacer("support_tickets", "supportTickets", "resolution_note", "resolutionNote", "warehouse_zone", "warehouseZone")
		checkFieldHint(t, db, api, public.Replace(cols[35]), "resolution", "SupportTickets", "resolutionNote", nil)
		checkFieldHint(t, db, api, public.Replace(cols[62]), "warehouseZone", "SupportTickets", "", list("countId", "countResolutionNote", "countRows", "countSeverity", "countStatus", "cursor", "id", "resolutionNote", "severity", "status"))
		counter := &queryCounter{Runner: db}
		r = api.ExecuteOn(t.Context(), counter, public.Replace(cols[80]), "", nil)
		got, err := json.Marshal(r.Data)
		if len(r.Errors) > 0 || counter.statements != 1 || result(got, err, fmt.Appendf(nil, `{"supportTickets":[{"id":%q,"resolutionNote":%q}]}`, id, note)).status != "matched" {
			t.Fatal(r.Errors, string(got), counter.statements)
		}
		resources := make([]engine.Resource, 40)
		names := make([]string, 24)
		for i := range resources {
			table := fmt.Sprintf("hint_%02d", i)
			create(table, "")
			resources[i] = engine.Resource{Table: table, PublicName: fmt.Sprintf("table%02d", i), Fields: []string{"id"}}
			if i < len(names) {
				names[i] = resources[i].PublicName
			}
		}
		checkFieldHint(t, db, build(resources), roots[130], "warehouses", "Query", "", map[string]any{"availableFields": names, "remaining": 16})
	})
}

func checkFieldHint(t *testing.T, db *sql.DB, api *engine.Engine, doc, field, typ, hint string, want map[string]any) {
	t.Helper()
	c := &queryCounter{Runner: db}
	r := api.ExecuteOn(t.Context(), c, doc, "", nil)
	if len(r.Errors) != 1 || r.Data != nil || c.statements != 0 {
		t.Fatal(doc, r.Errors, r.Data, c.statements)
	}
	issue := r.Errors[0]
	message := fmt.Sprintf(`Cannot query field %q on type %q.`, field, typ)
	if hint != "" {
		message += fmt.Sprintf(" Did you mean %q?", hint)
	}
	if issue.Message != message || len(issue.Locations) != 1 || !reflect.DeepEqual(issue.Extensions, want) {
		t.Errorf("%s: %s %#v", doc, issue.Message, issue.Extensions)
	}
}
