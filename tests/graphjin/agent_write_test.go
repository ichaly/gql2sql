package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/examples/outbox"
	gql "github.com/gql-go/graphql"
)

// The caller owns confirmation and retry identity. Never infer either from
// GraphQL text or replay a past response under a different read policy.
func TestAgentWrites(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/agent_test.go", 43, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		t.Run("roots", func(t *testing.T) { checkWriteRoots(t, db, d, docs) })
		t.Run("annotation", func(t *testing.T) { checkAnnotation(t, db, d, docs) })
		t.Run("invoice", func(t *testing.T) { checkInvoice(t, db, d, docs) })
	})
}

func checkAnnotation(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	type row = map[string]any
	for line, part := range map[int]string{790: "Use the net amount.", 793: `tier: "approved"`, 828: `content: "Use the net amount.", tier: "approved"`, 860: "approved_ref", 892: "update: $input", 916: "id content tier", 927: "id target_ref content tier"} {
		if !strings.Contains(docs[line], part) {
			t.Fatal(line, docs[line])
		}
	}
	if _, err := db.Exec("CREATE TABLE annotations(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(8),content VARCHAR(64),tier VARCHAR(16) DEFAULT 'draft',target_ref VARCHAR(64),approved_ref VARCHAR(8))"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE annotations")
	type actor struct{}
	ctx := context.WithValue(t.Context(), actor{}, "A")
	calls := 0
	b := d.dialect.Bind
	approve := engine.Action{Resource: "Annotations", Exclusive: true, ReadKeys: []string{"content"}, Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args row) ([]any, error) {
		calls++
		keys := args["keys"].([]any)
		if len(keys) != 1 {
			return nil, errors.New("one annotation required")
		}
		_, err := r.ExecContext(ctx, "UPDATE annotations SET tier='approved',approved_ref="+b(1)+" WHERE owner_ref="+b(2)+" AND id="+b(3), g.Tenant, g.Tenant, keys[0])
		return keys, err
	}}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{Resources: []engine.Resource{{Table: "annotations", Tenant: "owner_ref", Fields: []string{"id", "content", "tier", "target_ref", "approved_ref"}, Writable: []string{"content", "target_ref"}}}, Actions: map[string]engine.Action{"approveAnnotation": approve}, Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
		return engine.Grant{Tenant: ctx.Value(actor{}).(string)}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	const id = "annotation:1"
	const confirm = `mutation($id:ID!){approveAnnotation(keys:[$id]){id targetRef content tier approvedRef}}`
	const edit = `mutation($input:AnnotationsPatch!){annotations(id:"annotation:1",update:$input){id content tier}}`
	vars := row{"id": id}
	check := func(content, tier string, ref any, n int) {
		t.Helper()
		var text, state string
		var by any
		if err := db.QueryRow("SELECT content,tier,approved_ref FROM annotations WHERE id='annotation:1' AND owner_ref='A'").Scan(&text, &state, &by); err != nil || text != content || state != tier || calls != n {
			t.Fatal(err, text, state, calls)
		}
		if raw, ok := by.([]byte); ok {
			by = string(raw)
		}
		if by != ref {
			t.Fatal(by)
		}
	}
	const initial = "Use the net amount."
	r := api.Execute(ctx, `mutation{annotations(insert:{id:"annotation:1",content:"Use the net amount.",targetRef:"table:db:public.products"}){id tier}}`, "", nil)
	if len(r.Errors) != 0 || !reflect.DeepEqual(r.Data, row{"annotations": []any{row{"id": id, "tier": "draft"}}}) {
		t.Fatal(r.Errors, r.Data)
	}
	for _, tc := range []struct {
		ctx    context.Context
		doc    string
		args   row
		reason string
	}{
		{engine.WithWritesHeld(ctx), confirm, vars, "mutation requires approval"},
		{ctx, `mutation{annotations(id:"annotation:1",update:{content:"changed",tier:"approved"}){id}}`, nil, `In field "tier": Unknown field.`},
		{ctx, edit, row{"input": row{"content": "changed", "tier": "approved"}}, `In field "tier": Unknown field.`},
		{ctx, `mutation{annotations(id:"annotation:1",update:{content:"changed"}){id} approveAnnotation(keys:["annotation:1"]){id}}`, nil, "exclusive action cannot be combined with other mutations"},
	} {
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(tc.ctx, counter, tc.doc, "", tc.args)
		if len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, tc.reason) || r.Data != nil || counter.statements != 0 {
			t.Fatal(tc.doc, r.Errors, r.Data, counter.statements)
		}
		check(initial, "draft", nil, 0)
	}
	r = api.Execute(ctx, edit, "", row{"input": row{"content": "changed"}})
	if len(r.Errors) != 0 || !reflect.DeepEqual(r.Data, row{"annotations": []any{row{"id": id, "content": "changed", "tier": "draft"}}}) {
		t.Fatal(r.Errors, r.Data)
	}
	check("changed", "draft", nil, 0)
	r = api.Execute(context.WithValue(ctx, actor{}, "B"), confirm, "", vars)
	if len(r.Errors) != 1 || r.Errors[0].Message != "action targets unavailable" || r.Data != nil {
		t.Fatal(r.Errors, r.Data)
	}
	check("changed", "draft", nil, 0)
	r = api.Execute(ctx, confirm, "", vars)
	if len(r.Errors) != 0 || !reflect.DeepEqual(r.Data, row{"approveAnnotation": []any{row{"id": id, "targetRef": "table:db:public.products", "content": "changed", "tier": "approved", "approvedRef": "A"}}}) {
		t.Fatal(r.Errors, r.Data)
	}
	check("changed", "approved", "A", 1)
}

func checkInvoice(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	if docs[1188] != "mutation($id: String!) { invoices(where: { id: { eq: $id } }, update: { status: paid }) { id status } }" {
		t.Fatal(docs[1188])
	}
	if d.name != "sqlite" {
		db.SetMaxOpenConns(4)
	}
	for table, cols := range map[string]string{
		"invoices": "id VARCHAR(20) PRIMARY KEY,owner_ref VARCHAR(8),status VARCHAR(20),payments INTEGER",
		"receipts": "event_id VARCHAR(40),target_id VARCHAR(20),payload_hash VARCHAR(64) NOT NULL,batch_id VARCHAR(40) NOT NULL,PRIMARY KEY(event_id,target_id)",
	} {
		if _, err := db.Exec("CREATE TABLE " + table + "(" + cols + ")"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE " + table)
	}
	if _, err := db.Exec("INSERT INTO invoices VALUES('INV-1','A','open',0),('INV-2','A','open',0)"); err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	type actor struct{}
	ctx := context.WithValue(t.Context(), actor{}, "A")
	b := d.dialect.Bind
	pay := engine.Action{Resource: "Invoices", ReadKeys: []string{"status"}, Rows: func(ctx context.Context, r engine.Runner, g engine.Grant, args row) ([]any, error) {
		keys := args["keys"].([]any)
		if len(keys) != 1 {
			return nil, errors.New("one invoice required")
		}
		id := keys[0].(string)
		// Scope the same request to its authenticated principal and immutable intent.
		fresh, err := outbox.Claim(ctx, r.(*sql.Tx), d.dialect, "receipts", "payment:1", id, []string{g.Tenant})
		if err == nil && len(fresh) != 0 {
			_, err = r.ExecContext(ctx, "UPDATE invoices SET status='paid',payments=payments+1 WHERE id="+b(1)+" AND owner_ref="+b(2), id, g.Tenant)
		}
		return keys, err
	}}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{Resources: []engine.Resource{{Table: "invoices", Tenant: "owner_ref", Fields: []string{"id", "status"}}}, Actions: map[string]engine.Action{"pay": pay}, Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
		return engine.Grant{Tenant: ctx.Value(actor{}).(string)}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	const doc = `mutation($id:ID!){pay(keys:[$id]){id status}}`
	check := func(status string, n int) {
		t.Helper()
		var state string
		var payments, receipts, other int
		if err := db.QueryRow("SELECT status,payments,(SELECT COUNT(*) FROM receipts),(SELECT COUNT(*) FROM invoices WHERE id='INV-2' AND status='open' AND payments=0) FROM invoices WHERE id='INV-1'").Scan(&state, &payments, &receipts, &other); err != nil || state != status || payments != n || receipts != n || other != 1 {
			t.Fatal(err, state, payments, receipts, other)
		}
	}
	const conflict = `mutation{a:pay(keys:["INV-1"]){id} b:pay(keys:["INV-2"]){id}}`
	if r := api.Execute(ctx, conflict, "", nil); len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || r.Data != nil {
		t.Fatal(r.Errors, r.Data)
	}
	check("open", 0)
	run := func(t *testing.T, status string) {
		r := api.Execute(ctx, doc, "", row{"id": "INV-1"})
		if len(r.Errors) != 0 || !reflect.DeepEqual(r.Data, row{"pay": []any{row{"id": "INV-1", "status": status}}}) {
			t.Fatal(r.Errors, r.Data)
		}
	}
	t.Run("concurrent", func(t *testing.T) {
		for range 4 {
			t.Run("pay", func(t *testing.T) { t.Parallel(); run(t, "paid") })
		}
	})
	run(t, "paid")
	check("paid", 1)
	if r := api.Execute(ctx, doc, "", row{"id": "INV-2"}); len(r.Errors) != 1 || r.Errors[0].Message != "operation failed" || r.Data != nil {
		t.Fatal(r.Errors, r.Data)
	}
	if r := api.Execute(context.WithValue(ctx, actor{}, "B"), doc, "", row{"id": "INV-1"}); len(r.Errors) != 1 || r.Errors[0].Message != "action targets unavailable" || r.Data != nil {
		t.Fatal(r.Errors, r.Data)
	}
	check("paid", 1)
	if _, err := db.Exec("UPDATE invoices SET status='refunded' WHERE id='INV-1'"); err != nil {
		t.Fatal(err)
	}
	run(t, "refunded")
	check("refunded", 1)
}

// Assert the roots actually authorized, not a second syntax-only parser.
func checkWriteRoots(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	type row = map[string]any
	var writes []string
	deny := true
	cfg := engine.Config{NumericScalars: true, StripTablePrefixes: []string{"awrite_"}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		switch a.Action {
		case "create", "update", "delete":
			writes = append(writes, a.Action+"."+a.PublicName)
			if deny && a.Action != "update" {
				return engine.Grant{}, engine.ErrFieldDenied
			}
		}
		return engine.Grant{}, nil
	}}
	key := map[string]string{"postgres": "SERIAL PRIMARY KEY", "mysql": "INTEGER PRIMARY KEY AUTO_INCREMENT", "sqlite": "INTEGER PRIMARY KEY"}[d.name]
	for _, name := range []string{"products", "orders", "items", "gj_workflow_execution"} {
		table := "awrite_" + name
		if _, err := db.Exec("CREATE TABLE " + table + "(id " + key + ",name VARCHAR(30),workflow VARCHAR(30))"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE " + table)
		cfg.Resources = append(cfg.Resources, engine.Resource{Table: table, Fields: []string{"id", "name", "workflow"}, Writable: []string{"name", "workflow"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}})
	}
	api, err := engine.New(t.Context(), db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	check := func(table string, n int) {
		t.Helper()
		var got int
		if err := db.QueryRow("SELECT COUNT(*) FROM awrite_" + table).Scan(&got); err != nil || got != n {
			t.Fatal(table, err, got, n)
		}
	}
	for range 2 {
		checkDenied(t, api, t.Context(), db, docs[944], nil, 0)
	}
	if !slices.Equal(writes, []string{"create.products", "create.products"}) {
		t.Fatal(writes)
	}
	check("products", 0)
	deny = false
	run := func(line int, doc, op string, vars row, want string, access ...string) {
		t.Helper()
		writes = nil
		r := api.Execute(t.Context(), doc, op, vars)
		got, err := json.Marshal(r.Data)
		if len(r.Errors) != 0 || result(got, err, []byte(want)).status != "matched" || !slices.Equal(writes, access) {
			t.Fatal(line, doc, r.Errors, string(got), writes)
		}
	}
	run(714, docs[714], "", nil, `{"products":[{"id":1}]}`, "create.products")
	check("products WHERE id=1 AND name='x'", 1)
	run(1256, docs[1256], "", nil, `{"products":[{"id":1}]}`, "update.products")
	check("products WHERE id=1 AND name='y'", 1)
	run(1277, docs[1277], "", nil, `{"products":[{"id":2}]}`, "create.products")
	doc := strings.Replace(docs[1278], "AddStuff", "AddStuff($p:[ProductsInsertRow!]!,$o:[OrdersInsertRow!]!)", 1)
	run(1278, doc, "AddStuff", row{"p": []any{row{"name": "z"}}, "o": []any{row{"name": "o"}}}, `{"products":[{"id":3}],"orders":[{"id":1}]}`, "create.products", "create.orders")
	check("orders WHERE id=1 AND name='o'", 1)
	if _, err := db.Exec("UPDATE awrite_products SET name='old' WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	run(1279, docs[1279], "", nil, `{"p":[{"id":1}]}`, "update.products")
	check("products WHERE (id=1 AND name='y') OR (id=2 AND name='x') OR (id=3 AND name='z')", 3)
	const products = `{"products":[{"id":1},{"id":2},{"id":3}]}`
	for _, line := range []int{1280, 1283} {
		run(line, strings.Replace(docs[line], "products {", "products(orderBy:{id:asc}) {", 1), "", nil, products)
	}
	doc = strings.NewReplacer("query {", "query Read {", "mutation {", "mutation Remove {", "products {", "products(orderBy:{id:asc}) {").Replace(docs[1281])
	run(1281, doc, "Read", nil, products)
	check("orders", 1)
	run(1281, doc, "Remove", nil, `{"orders":[{"id":1}]}`, "delete.orders")
	check("orders", 0)
	run(1282, strings.Replace(docs[1282], "$x: json", "$x:[ItemsInsertRow!]!", 1), "M", row{"x": []any{row{"name": "i"}}}, `{"items":[{"id":1}]}`, "create.items")
	check("items WHERE id=1 AND name='i'", 1)
	run(1285, strings.Replace(docs[1285], "gj_workflow_execution", "gjWorkflowExecution", 1), "", nil, `{"gjWorkflowExecution":[{"id":1}]}`, "create.gjWorkflowExecution")
	check("gj_workflow_execution WHERE id=1 AND workflow='w'", 1)
}

// Only the declared input enum determines validity. An observed sample is
// neither a grant to write another value nor a reason to rewrite user input.
func TestAgentValues(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "agent/mutation_value_check_test.go", 16, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		if _, err := db.Exec("CREATE TABLE check_support_tickets(id INTEGER PRIMARY KEY,status VARCHAR(16),notes VARCHAR(64),resolution_note VARCHAR(64),resolution_notes VARCHAR(64))"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE check_support_tickets")
		if _, err := db.Exec("INSERT INTO check_support_tickets(id,status) VALUES(1,'open'),(2,'pending')"); err != nil {
			t.Fatal(err)
		}
		state := gql.NewEnum(gql.EnumConfig{Name: "TicketState", Values: gql.EnumValueConfigMap{"open": {Value: "open"}, "pending": {Value: "pending"}, "resolved": {Value: "resolved"}}})
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, StripTablePrefixes: []string{"check_"}, Resources: []engine.Resource{{
			Table: "check_support_tickets", Fields: []string{"id", "status", "notes", "resolution_note", "resolution_notes"}, Writable: []string{"status", "notes", "resolution_note", "resolution_notes"},
			TextInputs: map[string]engine.TextInput{"status": {Type: state, Description: "工单状态"}},
		}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		public := strings.NewReplacer("support_tickets", "supportTickets", "resolution_notes", "resolutionNotes", "resolution_note", "resolutionNote", "gj_watch", "gjWatch", `status: "closed"`, "status: closed", `status: "resolved"`, "status: resolved", `status: "Resolved"`, "status: Resolved", `status: "xx"`, "status: xx")
		check := func(status, note, resolution string) {
			t.Helper()
			var state string
			var notes, detail sql.NullString
			const control = `SELECT status,notes,resolution_note FROM check_support_tickets
 WHERE id=2 AND resolution_notes IS NULL AND EXISTS (
 SELECT 1 FROM check_support_tickets WHERE id=1 AND status='open'
 AND notes IS NULL AND resolution_note IS NULL AND resolution_notes IS NULL)`
			if err := db.QueryRow(control).Scan(&state, &notes, &detail); err != nil || state != status ||
				notes != (sql.NullString{String: note, Valid: note != ""}) || detail != (sql.NullString{String: resolution, Valid: resolution != ""}) {
				t.Fatal(err, state, notes, detail)
			}
		}
		for _, line := range []int{15, 109, 134, 159, 159, 195, 225, 225, 225, 331} {
			want := "closed"
			if line == 134 {
				want = "Resolved"
			} else if line == 225 {
				want = "xx"
			}
			msg := rejectDocument(t, db, api, public.Replace(docs[line]))
			if !strings.Contains(msg, `In field "status": Expected type "TicketState", found `+want+".") {
				t.Fatal(line, msg)
			}
			check("pending", "", "")
		}
		if msg := rejectDocument(t, db, api, public.Replace(docs[43])); !strings.Contains(msg, `Cannot query field "gjWatch"`) {
			t.Fatal(msg)
		}
		if msg := rejectDocument(t, db, api, public.Replace(docs[47])); msg != "update and delete require a selector, insert and upsert forbid one" {
			t.Fatal(msg)
		}
		run := func(doc, want string) {
			t.Helper()
			r := api.Execute(t.Context(), doc, "", nil)
			got, err := json.Marshal(r.Data)
			if len(r.Errors) != 0 || result(got, err, []byte(`{"supportTickets":`+want+"}")).status != "matched" {
				t.Fatal(doc, r.Errors, string(got))
			}
		}
		run(public.Replace(docs[39]), `[{"id":1}]`)
		run(public.Replace(docs[34]), "[]")
		check("pending", "", "")
		run(strings.Replace(public.Replace(docs[47]), "update:", "id:2,update:", 1), `[{"id":2}]`)
		check("pending", `he said "done"`, "")
		run(public.Replace(docs[135]), `[{"id":2}]`)
		check("pending", "anything at all", "")
		for _, line := range []int{133, 274} {
			run(public.Replace(docs[line]), `[{"id":2}]`)
			check("resolved", "anything at all", "")
		}
		run(public.Replace(docs[207]), `[{"id":2,"status":"resolved"}]`)
		check("resolved", "anything at all", "the customer insists on closed")
		run(public.Replace(docs[136]), `[{"id":1,"status":"open"},{"id":2,"status":"resolved"}]`)
	})
}

// The host decides which work to delegate. Once held, all selected mutations
// must stop before SQL, including writes to a host-defined watch table.
func TestAgentApproval(t *testing.T) {
	cases := checkedInventory(t)
	const autonomy = "agent/autonomy_test.go"
	compilerDatabases(t, cases, "agent/approval_test.go", 22, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("hold_")
		addAgentTables(t, db, &cfg,
			agentFixture{"support_tickets", "id INTEGER PRIMARY KEY,tenant VARCHAR(4),status VARCHAR(16)", "(7,'A','open'),(8,'B','open')", "id status"},
			agentFixture{"orders", "id INTEGER PRIMARY KEY,tenant VARCHAR(4),status VARCHAR(16)", "(1,'A','open'),(2,'B','open')", "id status"},
			agentFixture{"gj_watch", "id VARCHAR(16) PRIMARY KEY, tenant VARCHAR(4),name VARCHAR(16),status VARCHAR(16),enabled BOOLEAN," + d.dialect.Quote("query") + " TEXT", "('watch_1','A','stock','active',true,NULL),('watch_2','B','other','active',true,NULL)", "id name status enabled query"},
		)
		for i := range cfg.Resources {
			r := &cfg.Resources[i]
			r.Operations = []string{"get", "list", "count", "stats", "create", "update", "delete"}
			r.Writable = r.Fields[1:]
		}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		held := engine.WithWritesHeld(t.Context())
		names := strings.NewReplacer("flow_review_json", "flowReviewJson", "action_review_json", "actionReviewJson", "support_tickets", "supportTickets", "gj_watch", "gjWatch", "GjWatchInput", "GjWatchPatch", "insert: {", "insert: {id:\"new\",", "upsert: {", "upsert: {id:\"new\",")
		for _, line := range []int{208, 374} {
			if docs[line] != docs[54] {
				t.Fatal(line)
			}
		}
		check := func(doc string, vars row, want row, state string) {
			t.Helper()
			counter := &queryCounter{Runner: db}
			r := api.ExecuteOn(held, counter, doc, "", vars)
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "mutation requires approval" || counter.statements != 0 {
				t.Fatal(doc, r.Data, r.Errors, counter.statements)
			}
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			r = api.ExecuteOn(t.Context(), tx, doc, "", vars)
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(want)
			if v := result(got, err, expected); len(r.Errors) != 0 || v.status != "matched" {
				t.Fatal(doc, r.Errors, v, string(got))
			}
			var n, other int
			if err := tx.QueryRow(`SELECT (`+state+`),(SELECT COUNT(*) FROM hold_orders WHERE id=2 AND status='open')+
(SELECT COUNT(*) FROM hold_support_tickets WHERE id=8 AND status='open')+
(SELECT COUNT(*) FROM hold_gj_watch WHERE id='watch_2' AND status='active' AND enabled)`).Scan(&n, &other); err != nil || n != 1 || other != 3 {
				t.Fatal(doc, err, n, other)
			}
		}
		check(names.Replace(docs[34]), nil, row{"supportTickets": []row{{"id": 7}}}, "SELECT COUNT(*) FROM hold_support_tickets WHERE id=7 AND status='closed'")
		check(cases.documentAt(t, autonomy, 110, 3), nil, row{"a": []row{{"id": 1}}, "b": []row{}}, "SELECT COUNT(*) FROM hold_orders")
		check(strings.Replace(cases.documentAt(t, autonomy, 108, 3), "insert: {", "insert: {id:3,", 1), nil, row{"orders": []row{{"id": 3}}}, "SELECT COUNT(*) FROM hold_orders WHERE id=3 AND status='open' AND tenant='A'")
		if msg := rejectDocument(t, db, api, cases.documentAt(t, autonomy, 109, 3)); msg != "update and delete require a selector, insert and upsert forbid one" {
			t.Fatal(msg)
		}
		for line, field := range map[int]string{373: "flowReviewJson", 375: "flowReviewJson", 376: "actionReviewJson"} {
			if msg := rejectDocument(t, db, api, names.Replace(docs[line])); !strings.Contains(msg, `In field "`+field+`": Unknown field.`) {
				t.Fatal(line, msg)
			}
		}
		for _, line := range []int{54, 362, 369, 370, 371, 372, 388, 412} {
			state := "SELECT COUNT(*) FROM hold_gj_watch WHERE id='watch_1' AND NOT enabled"
			var vars row
			item := row{"id": "watch_1"}
			switch line {
			case 54, 372, 388, 412:
				item["id"] = "new"
				state = "SELECT COUNT(*) FROM hold_gj_watch WHERE id='new' AND tenant='A'"
			case 369:
				state = "SELECT COUNT(*) FROM hold_gj_watch"
			case 370:
				state = "SELECT COUNT(*) FROM hold_gj_watch WHERE id='watch_1' AND status='paused'"
			case 362:
				item["enabled"] = false
			case 371:
				vars = row{"input": row{"enabled": false}}
			}
			check(names.Replace(docs[line]), vars, row{"gjWatch": []row{item}}, state)
		}
		for _, tc := range []struct {
			doc, root string
			item      row
		}{
			{docs[55], "supportTickets", row{"id": 7}},
			{cases.documentAt(t, autonomy, 111, 3), "orders", row{"id": 1}},
			{docs[378], "gjWatch", row{"id": "watch_1", "enabled": true}},
			{docs[385], "gjWatch", row{"id": "watch_1", "name": "stock", "status": "active", "enabled": true}},
		} {
			checkOperationAs(t, held, db, api, tc.doc, names.Replace(tc.doc), "", nil, row{tc.root: []row{tc.item}})
		}
	})
}
