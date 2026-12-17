package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync/atomic"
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

type agentFixture struct{ table, columns, values, fields string }

func addAgentTables(t *testing.T, db *sql.DB, cfg *engine.Config, tables ...agentFixture) {
	t.Helper()
	for _, tc := range tables {
		table := cfg.StripTablePrefixes[0] + tc.table
		if _, err := db.Exec("CREATE TABLE " + table + "(" + tc.columns + ")"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := db.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		})
		if _, err := db.Exec("INSERT INTO " + table + " VALUES" + tc.values); err != nil {
			t.Fatal(err)
		}
		cfg.Resources = append(cfg.Resources, engine.Resource{Table: table, Fields: strings.Fields(tc.fields)})
	}
}

// Agent sessions can use an explicitly published schema. Failed documents
// do not authorize reads, fetch a catalog, or execute an inferred repair.
func TestAgentRecovery(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/grounding_test.go", 50, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		calls := 0
		deny := false
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"repair_"}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
			calls++
			if deny {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{}, nil
		}}
		addAgentTables(t, db, &cfg,
			agentFixture{"green_lots", "id INTEGER PRIMARY KEY,remaining_kg INTEGER,private_note VARCHAR(8)", "(7,132,'x')", "id remaining_kg"},
			agentFixture{"accounts", "id INTEGER PRIMARY KEY,last_active_at TIMESTAMP NULL", "(1,'2026-05-12 00:00:00'),(2,'2026-05-13 00:00:00')", "id last_active_at"},
			agentFixture{"account_health", "id INTEGER PRIMARY KEY,name VARCHAR(30)", "(1,'Meridian Robotics')", "id name"},
			agentFixture{"watch_events", "id INTEGER PRIMARY KEY,watch_id INTEGER,seen BOOLEAN", "(1,5,true),(2,6,false)", "id watch_id seen"},
		)
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		public := strings.NewReplacer(
			"green_lots", "greenLots", "remaining_kg", "remainingKg", "watch_events_unseen", "watchEventsUnseen",
			"gj_watch_event", "watchEvents", "watch_id", "watchId", "display_label", "displayLabel", "wrong_count", "wrongCount",
			"count_id", "countId", "max_id", "maxId", "account_health", "accountHealth", "open_risks", "openRisks",
			"health_color", "healthColor", "mystery_root", "mysteryRoot", "last_active_at", "lastActiveAt", "order_by", "orderBy",
		)
		list := func(names ...string) row { return row{"availableFields": names, "remaining": 0} }
		roots := list("accountHealth", "accounts", "greenLots", "watchEvents")
		lots := list("countId", "countRemainingKg", "countRows", "cursor", "id", "remainingKg")
		accounts := list("countId", "countLastActiveAt", "countRows", "cursor", "id", "lastActiveAt")
		for _, tc := range []struct {
			lines            []int
			field, typ, hint string
			want             row
		}{
			{[]int{64, 140, 240, 665}, "available", "GreenLots", "", lots},
			{[]int{87}, "alsoBad", "GreenLots", "", lots},
			{[]int{276}, "watchEventsUnseen", "Query", "watchEvents", nil},
			{[]int{328}, "watchlists", "Query", "watchEvents", nil},
			{[]int{351}, "displayLabel", "Accounts", "", accounts},
			{[]int{374}, "wrongCount", "Accounts", "", accounts},
			{[]int{404}, "maxId", "Accounts", "", accounts},
			{[]int{855}, "mysteryRoot", "Query", "", roots},
		} {
			for _, line := range tc.lines {
				for range 2 {
					checkFieldHint(t, db, api, public.Replace(docs[line]), tc.field, tc.typ, tc.hint, tc.want)
				}
			}
		}
		for range 2 {
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), counter, public.Replace(docs[829]), "", nil)
			if len(r.Errors) != 2 || r.Data != nil || counter.statements != 0 || r.Errors[0].Message != `Cannot query field "openRisks" on type "AccountHealth".` ||
				!reflect.DeepEqual(r.Errors[0].Extensions, list("countId", "countName", "countRows", "cursor", "id", "name")) ||
				r.Errors[1].Message != `Cannot query field "healthColor" on type "AccountHealth".` || r.Errors[1].Extensions != nil || calls != 0 {
				t.Fatal(r.Errors, calls, counter.statements)
			}
		}
		control := compilerRows(t, db)
		for _, line := range []int{212, 648} {
			q := public.Replace(docs[line])
			checkListResult(t, db, api, docs[line], q, nil, row{"greenLots": control("SELECT remaining_kg FROM repair_green_lots", 1, "remainingKg")})
			deny = true
			checkDenied(t, api, t.Context(), db, q, nil, 0)
			deny = false
		}
		var id, watch int
		var seen bool
		if err := db.QueryRow("SELECT id,watch_id,seen FROM repair_watch_events WHERE seen=false ORDER BY id LIMIT 1").Scan(&id, &watch, &seen); err != nil {
			t.Fatal(err)
		}
		checkListResult(t, db, api, docs[311], public.Replace(docs[311]), nil, row{"watchEvents": []row{{"id": id, "watchId": watch, "seen": seen}}})
		var latest string
		if err := db.QueryRow("SELECT MAX(last_active_at) FROM repair_accounts").Scan(&latest); err != nil {
			t.Fatal(err)
		}
		checkListResult(t, db, api, docs[542], public.Replace(docs[542]), nil, row{"maxAnchor": []row{{"lastActiveAt": latest[:10] + "T00:00:00Z"}}})
		for line, where := range map[int]string{389: "", 562: " WHERE last_active_at>='2026-05-13'"} {
			checkListResult(t, db, api, docs[line], public.Replace(docs[line]), nil, row{"accounts": control("SELECT COUNT(id) FROM repair_accounts"+where, 1, "countId")})
		}
		// A newly published schema may make exactly the same source valid.
		addAgentTables(t, db, &cfg, agentFixture{"roast_batches", "id INTEGER PRIMARY KEY", "(9)", "id"})
		next, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		q := strings.Replace(docs[183], "roast_batches", "roastBatches", 1)
		checkFieldHint(t, db, api, q, "roastBatches", "Query", "", roots)
		checkListResult(t, db, next, docs[183], q, nil, row{"roastBatches": control("SELECT id FROM repair_roast_batches", 1, "id")})
	})
}

func TestAgentDocuments(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/grounding_test.go", 50, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		deny := false
		cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"evidence_"},
			Policy: func(context.Context, engine.Access) (engine.Grant, error) {
				if deny {
					return engine.Grant{}, engine.ErrFieldDenied
				}
				return engine.Grant{}, nil
			}, Revision: func(context.Context, engine.Runner, string, string) (string, error) { return "1", nil }}
		addAgentTables(t, db, &cfg,
			agentFixture{"production_orders", "id INTEGER PRIMARY KEY,status VARCHAR(10),quantity_bags INTEGER,requested_ship_date VARCHAR(10)", "(1,'queued',240,'2026-07-28'),(2,'done',10,'2026-07-20')", "id status quantity_bags requested_ship_date"},
			agentFixture{"roast_schedule", "id INTEGER PRIMARY KEY,target_output_kg INTEGER", "(5,132)", "id target_output_kg"},
			agentFixture{"invoices", "id VARCHAR(10) PRIMARY KEY,status VARCHAR(8)", "('A','paid'),('B','pending')", "id status"},
		)
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		public := strings.NewReplacer("production_orders", "productionOrders", "roast_schedule", "roastSchedule", "quantity_bags", "quantityBags", "requested_ship_date", "requestedShipDate", "target_output_kg", "targetOutputKg")
		dynamic, saved := public.Replace(docs[108]), public.Replace(docs[681])
		restricted, err := api.WithDocuments([]string{saved})
		if err != nil {
			t.Fatal(err)
		}
		if msg := rejectDocument(t, db, restricted, dynamic); msg != "unregistered document" {
			t.Fatal(msg)
		}
		control := compilerRows(t, db)
		checkListResult(t, db, api, docs[108], dynamic, nil, row{"productionOrders": control("SELECT id FROM evidence_production_orders WHERE status='queued'", 1, "id"), "roastSchedule": control("SELECT id FROM evidence_roast_schedule", 1, "id")})
		items := control("SELECT quantity_bags,requested_ship_date FROM evidence_production_orders ORDER BY id", 2, "quantityBags", "requestedShipDate")
		checkListResult(t, db, restricted, docs[681], saved, nil, row{"productionOrders": items, "roastSchedule": control("SELECT target_output_kg FROM evidence_roast_schedule", 1, "targetOutputKg")})
		var a, b, status string
		if err := db.QueryRow("SELECT a.id,b.id,a.status FROM evidence_invoices a CROSS JOIN evidence_invoices b WHERE a.id='A' AND b.id='B'").Scan(&a, &b, &status); err != nil || a != "A" || b != "B" || status != "paid" {
			t.Fatal(err, a, b, status)
		}
		observed := new(atomic.Bool)
		if d.name == "sqlite" {
			observed = watchReads(t, db)
		}
		for _, tc := range []struct {
			line int
			want []row
			miss bool
		}{
			{593, []row{{"id": a}}, true}, {594, []row{{"id": b}}, true}, {593, []row{{"id": a}}, false},
			{504, []row{{"id": a}, {"id": b}}, true}, {504, []row{{"id": a}, {"id": b}}, false},
			{621, []row{{"id": a, "status": status}}, true},
		} {
			observed.Store(false)
			res := api.Execute(t.Context(), docs[tc.line], "", nil)
			got, err := json.Marshal(res.Data)
			want, _ := json.Marshal(row{"invoices": tc.want})
			if len(res.Errors) != 0 || result(got, err, want).status != "matched" || d.name == "sqlite" && observed.Load() != tc.miss {
				t.Fatal(tc.line, res.Errors, string(got), tc.miss)
			}
		}
		deny = true
		observed.Store(false)
		res := api.Execute(t.Context(), docs[593], "", nil)
		if len(res.Errors) != 1 || res.Errors[0].Message != "access denied" || res.Data != nil || observed.Load() {
			t.Fatal(res.Errors)
		}
	})
}

// Replay the reads behind the agent's completion decisions. Model answers,
// rewrite attempts and exhaustion handling are not database assertions.
func TestAgentEvidence(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/agent_test.go", 43, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		deny := false
		revision := "1"
		cfg := engine.Config{StripTablePrefixes: []string{"proof_"}, Policy: func(context.Context, engine.Access) (engine.Grant, error) {
			if deny {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{}, nil
		}, Revision: func(context.Context, engine.Runner, string, string) (string, error) { return revision, nil }}
		addAgentTables(t, db, &cfg,
			agentFixture{"production_orders", "id INTEGER PRIMARY KEY,product_name VARCHAR(64)", "(1,'Northstar House Blend 340g')", "id product_name"},
			agentFixture{"invoices", "id VARCHAR(10) PRIMARY KEY,status VARCHAR(12)", "('INV-2','open'),('INV-1','paid')", "id status"},
		)
		api, err := engine.New(t.Context(), db, d.dialect, cfg)
		if err != nil {
			t.Fatal(err)
		}
		var name, a, b, paid, open string
		if err := db.QueryRow("SELECT p.product_name,a.id,b.id,a.status,b.status FROM proof_production_orders p CROSS JOIN proof_invoices a CROSS JOIN proof_invoices b WHERE a.id<b.id").Scan(&name, &a, &b, &paid, &open); err != nil || name != "Northstar House Blend 340g" || a != "INV-1" || b != "INV-2" || paid != "paid" || open != "open" {
			t.Fatal(err, name, a, b, paid, open)
		}
		orders := row{"productionOrders": []row{{"productName": name}}}
		invoices := []row{{"id": a, "status": paid}, {"id": b, "status": open}}
		ids := row{"invoices": []row{{"id": a}, {"id": b}}}
		observed := new(atomic.Bool)
		if d.name == "sqlite" {
			observed = watchReads(t, db)
		}
		public := strings.NewReplacer("production_orders", "productionOrders", "product_name", "productName", "invoices(limit:", "invoices(orderBy:{id:asc},limit:", "invoices {", "invoices(orderBy:{id:asc}) {")
		run := func(line int, vars, want row, miss bool) {
			t.Helper()
			doc := public.Replace(docs[line])
			if vars != nil {
				doc = strings.Replace(doc, "query", "query($id:ID!)", 1)
			}
			observed.Store(false)
			r := api.Execute(t.Context(), doc, "", vars)
			if deny {
				if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil || observed.Load() {
					t.Fatal(line, r.Errors, r.Data)
				}
				return
			}
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(want)
			if len(r.Errors) != 0 || result(got, err, expected).status != "matched" || d.name == "sqlite" && observed.Load() != miss {
				t.Fatal(line, doc, r.Errors, string(got), string(expected), observed.Load())
			}
		}
		run(1108, nil, orders, true)
		deny = true
		run(1232, nil, nil, false)
		deny = false
		vars := row{"id": "INV-1"}
		first := row{"invoices": invoices[:1]}
		run(1132, vars, first, true)
		run(1140, vars, first, false)
		run(1140, row{"id": "INV-2"}, row{"invoices": invoices[1:]}, true)
		run(1140, row{"id": "missing"}, row{"invoices": []any{}}, true)
		run(1164, nil, first, true)
		run(1164, nil, first, false)
		run(1171, nil, row{"invoices": invoices}, true)
		run(1205, nil, ids, true)
		for _, line := range []int{1612, 1697, 1724, 1753, 1793, 1853, 1898} {
			if docs[line] != docs[1205] {
				t.Fatal(line, docs[line])
			}
		}
		if _, err := db.Exec("UPDATE proof_invoices SET status='refunded' WHERE id='INV-1'"); err != nil {
			t.Fatal(err)
		}
		revision = "2"
		var current string
		if err := db.QueryRow("SELECT status FROM proof_invoices WHERE id='INV-1'").Scan(&current); err != nil || current != "refunded" {
			t.Fatal(err, current)
		}
		run(1140, vars, row{"invoices": []row{{"id": a, "status": current}}}, true)
		deny = true
		run(1132, vars, nil, false)
	})
}
