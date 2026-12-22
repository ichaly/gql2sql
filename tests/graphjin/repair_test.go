package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

func TestAgentRepair(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/mutation_column_repair_test.go", 11, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		for table, cols := range map[string]string{
			"repair_payments":        "reference VARCHAR(40),invoice_id INTEGER,amount_cents INTEGER,recorded_at VARCHAR(32),private_note VARCHAR(16)",
			"repair_support_tickets": "status VARCHAR(16),resolution_note VARCHAR(64),resolved_at VARCHAR(32)",
		} {
			if _, err := db.Exec("CREATE TABLE " + table + "(id INTEGER PRIMARY KEY," + cols + ")"); err != nil {
				t.Fatal(err)
			}
			defer db.Exec("DROP TABLE " + table)
		}
		if _, err := db.Exec("INSERT INTO repair_support_tickets(id,status) VALUES(1,'open'),(2,'pending')"); err != nil {
			t.Fatal(err)
		}
		states := gql.NewEnum(gql.EnumConfig{Name: "TicketState", Values: gql.EnumValueConfigMap{"open": {Value: "open"}, "pending": {Value: "pending"}, "resolved": {Value: "resolved"}}})
		calls := 0
		payments := []string{"reference", "invoice_id", "amount_cents", "recorded_at"}
		tickets := []string{"status", "resolution_note", "resolved_at"}
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{
			NumericScalars: true, StripTablePrefixes: []string{"repair_"},
			Resources: []engine.Resource{
				{Table: "repair_payments", Fields: append([]string{"id"}, payments...), Writable: payments},
				{Table: "repair_support_tickets", Fields: append([]string{"id"}, tickets...), Writable: tickets, TextInputs: map[string]engine.TextInput{"status": {Type: states, Description: "工单状态"}}},
			},
			Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
			Extensions: []engine.Extension{func(s *engine.Schema) error {
				if err := s.OnWrite("repair_payments", "只接受已登记的付款编号", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
					if ref, _ := in.Value("reference"); ref != "DEEPORG-PAY-001" {
						return errors.New("unknown payment reference")
					}
					return nil
				}}); err != nil {
					return err
				}
				return s.OnWrite("repair_payments", "登记新增付款", engine.WriteHooks{AfterInsert: func(context.Context, engine.Runner, []any) error { calls++; return nil }})
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		names := strings.NewReplacer("support_tickets", "supportTickets", "payment_reference", "paymentReference", "invoice_id", "invoiceId", "amount_cents", "amountCents", "recorded_at", "recordedAt", "paid_at", "paidAt", `status: "closed"`, "status: closed", `status: "resolved"`, "status: resolved")
		choices := func(doc string, count int, field string, fields ...string) {
			t.Helper()
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(t.Context(), counter, doc, "", nil)
			if r.Data != nil || len(r.Errors) != count || counter.statements != 0 {
				t.Fatal(doc, r.Errors, r.Data, counter.statements)
			}
			issue := r.Errors[0]
			if !strings.Contains(issue.Message, `In field "`+field+`": Unknown field.`) || !reflect.DeepEqual(issue.Extensions, row{"availableFields": fields, "remaining": 0}) {
				t.Fatal(issue.Message, issue.Extensions)
			}
		}
		run := func(doc string, want row) {
			t.Helper()
			r := api.Execute(t.Context(), doc, "", nil)
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(want)
			if len(r.Errors) != 0 || result(got, err, expected).status != "matched" {
				t.Fatal(doc, r.Errors, string(got), string(expected))
			}
		}
		choices(names.Replace(docs[165]), 2, "paymentReference", "amountCents", "id", "invoiceId", "recordedAt", "reference")
		checkListResult(t, db, api, "297", docs[297], nil, row{"payments": []row{}})
		const ref = "DEEPORG-PAY-001"
		for _, line := range []int{312, 403} {
			doc := strings.Replace(names.Replace(docs[line]), "payments(", "payments(onConflict:get,", 1)
			run(doc, row{"payments": []row{{"id": 900001}}})
			if calls != 1 {
				t.Fatal(calls)
			}
			if line == 312 {
				r := api.Execute(t.Context(), names.Replace(docs[416]), "", nil)
				if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "unknown payment reference" {
					t.Fatal(r.Errors, r.Data)
				}
			}
		}
		checkListResult(t, db, api, "297", docs[297], nil, row{"payments": []row{{"id": 900001, "reference": ref}}})
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM repair_payments WHERE id=900001 AND reference='DEEPORG-PAY-001' AND amount_cents=480000 AND invoice_id=1 AND recorded_at='2027-01-15T12:00:00Z' AND private_note IS NULL").Scan(&n); err != nil || n != 1 {
			t.Fatal(err, n)
		}
		for _, line := range []int{360, 452, 491} {
			if msg := rejectDocument(t, db, api, names.Replace(docs[line])); !strings.Contains(msg, `In field "status": Expected type "TicketState", found closed.`) {
				t.Fatal(line, msg)
			}
		}
		for _, line := range []int{522, 541} {
			if msg := rejectDocument(t, db, api, docs[line]); !strings.Contains(msg, `on type "Mutation"`) {
				t.Fatal(line, msg)
			}
		}
		fixed := strings.Replace(names.Replace(docs[360]), "status: closed", "status: resolved", 1)
		choices(fixed, 1, "notes", "resolutionNote", "resolvedAt", "status")
		if err := db.QueryRow("SELECT COUNT(*) FROM repair_support_tickets WHERE ((id=1 AND status='open') OR (id=2 AND status='pending')) AND resolution_note IS NULL AND resolved_at IS NULL").Scan(&n); err != nil || n != 2 {
			t.Fatal(err, n)
		}
		for i, doc := range []string{strings.Replace(fixed, "notes:", `resolvedAt:"2027-01-15T12:00:00Z",resolutionNote:`, 1), names.Replace(docs[495])} {
			run(doc, row{"supportTickets": []row{{"id": i + 1, "status": "resolved"}}})
		}
		if err := db.QueryRow("SELECT COUNT(*) FROM repair_support_tickets WHERE status='resolved' AND ((id=1 AND resolution_note='Sorted.' AND resolved_at='2027-01-15T12:00:00Z') OR (id=2 AND resolution_note IS NULL AND resolved_at IS NULL))").Scan(&n); err != nil || n != 2 {
			t.Fatal(err, n)
		}
	})
}
