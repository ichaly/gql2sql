package graphjintest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	js "github.com/buke/quickjs-go"
	gql "github.com/gql-go/graphql"
)

// Replay the pinned JavaScript in a bare test VM. The only bridge maps its
// one known document to a named operation on the public GraphQL transport.
func TestWorkflowVariables(t *testing.T) {
	cases := checkedInventory(t)
	const path = "tests/workflows_test.go"
	for _, verb := range []string{"Post", "Get"} {
		if !slices.Contains(cases.functions, path+"#TestWorkflowRESTExecuteGraphQLWith"+verb+"Variables") {
			t.Fatal(verb)
		}
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), path))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(raw), "const productByIDWorkflow = `")
	script, _, end := strings.Cut(body, "`")
	const doc = "query($id: Int!) { products(id: $id) { id name } }"
	if !ok || !end || !strings.Contains(script, doc) {
		t.Fatal("workflow source changed")
	}
	for _, d := range replayDatabases {
		t.Run(d.name, func(t *testing.T) {
			dsn := os.Getenv("GRAPHJIN_TEST_" + strings.ToUpper(d.name))
			if dsn == "" {
				t.Skip("requires upstream products")
			}
			fixture := openFixture(t, d, dsn)
			type restricted struct{}
			api, err := engine.New(t.Context(), fixture.db, d.dialect, engine.Config{
				NumericScalars: true, ReadOnly: true, Resources: []engine.Resource{{Table: "products", Fields: []string{"id", "name"}}},
				Documents: []string{strings.Replace(doc, "query($id: Int!)", "query ProductById($id: ID!)", 1)},
				Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
					if ctx.Value(restricted{}) != nil {
						return engine.Grant{Match: map[string]any{"id": 2}}, nil
					}
					return engine.Grant{}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			w := httptest.NewRecorder()
			api.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/graphql?operationName=ProductById&variables=%7B%22id%22%3A3%7D", nil))
			if w.Code != 405 || w.Header().Get("Allow") != "POST" {
				t.Fatal(w.Code, w.Header())
			}

			// QuickJS computes its native stack limit relative to the owner thread.
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			rt := workflowRuntime()
			if rt == nil {
				t.Fatal("runtime unavailable")
			}
			defer rt.Close()
			vm := rt.NewBareContext()
			if vm == nil {
				t.Fatal("context unavailable")
			}
			defer vm.Close()
			ctx := t.Context()
			calls := 0
			vm.Globals().Set("executeGraphql", vm.NewFunction(func(vm *js.Context, _ *js.Value, args []*js.Value) *js.Value {
				calls++
				var op struct {
					Query     string
					Variables map[string]any
				}
				if len(args) != 1 || json.Unmarshal([]byte(args[0].JSONStringify()), &op) != nil || op.Query != doc {
					return vm.ThrowInternalError("unexpected operation")
				}
				payload, _ := json.Marshal(map[string]any{"operationName": "ProductById", "variables": op.Variables})
				r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/graphql", bytes.NewReader(payload))
				r.Header.Set("Content-Type", "application/json")
				w := httptest.NewRecorder()
				api.ServeHTTP(w, r)
				if w.Code != 200 {
					return vm.ThrowInternalError("status %d", w.Code)
				}
				return vm.ParseJSON(w.Body.String())
			}))
			init := vm.Eval("const gj={tools:{executeGraphql}};" + script)
			defer init.Free()
			if init.IsException() {
				t.Fatal(vm.Exception())
			}
			for _, tc := range []struct {
				id      int
				limited bool
			}{{2, false}, {3, false}, {999, false}, {3, true}, {2, true}} {
				ctx = t.Context()
				sql := fmt.Sprintf("SELECT id,name FROM products WHERE id=%d", tc.id)
				if tc.limited {
					ctx = context.WithValue(ctx, restricted{}, true)
					sql += " AND id=2"
				}
				count := 1
				if tc.id == 999 || (tc.limited && tc.id != 2) {
					count = 0
				}
				rows := compilerRows(t, fixture.db)(sql, count, "id", "name")
				if rows == nil {
					rows = []map[string]any{}
				}
				want, _ := json.Marshal(map[string]any{"data": map[string]any{"products": rows}})
				calls = 0
				out := vm.Eval(fmt.Sprintf("main({id:%d})", tc.id))
				if out.IsException() {
					out.Free()
					t.Fatal(vm.Exception())
				}
				got := out.JSONStringify()
				out.Free()
				if v := result([]byte(got), nil, want); calls != 1 || v.status != "matched" {
					t.Fatal(tc, calls, v, got, string(want))
				}
			}
		})
	}
}

func workflowRuntime() *js.Runtime {
	return js.NewRuntime(js.WithStrictOSThread(true), js.WithMemoryLimit(8<<20), js.WithMaxStackSize(512<<10), js.WithCanBlock(false), js.WithModuleImport(false), js.WithExecuteTimeout(2))
}

// Pin the upstream workflow body, not a replacement JS function that can
// accidentally pass by deriving the identity from the event payload.
func TestWatchWorkflow(t *testing.T) {
	inv := checkedInventory(t)
	const source = "serv/watches_test.go"
	raw, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), source))
	if err != nil {
		t.Fatal(err)
	}
	_, body, ok := strings.Cut(string(raw), "func TestWatchDeliveryWorkflowRunsUnderOwnerContext(")
	_, body, start := strings.Cut(body, "/workflows/notify.js\", []byte(\x60")
	script, _, end := strings.Cut(body, "\x60")
	if !ok || !start || !end || !strings.Contains(script, "ctx.user_role") {
		t.Fatal("missing pinned watch workflow")
	}
	compilerDatabases(t, inv, source, 20, func(t *testing.T, db *sql.DB, d database, _ map[int]string) {
		ctx := t.Context()
		exec := func(q string) {
			t.Helper()
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		def := watch.Definition{Document: "subscription { orders { id } }"}
		settings := map[string]any{"workflow": "notify"}
		digest, err := def.ActionHash(script, settings)
		if err != nil {
			t.Fatal(err)
		}
		exec(`CREATE TABLE delivery_rules(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40),state VARCHAR(12) NOT NULL DEFAULT 'active',fence VARCHAR(40) NOT NULL DEFAULT 'v1',action_hash VARCHAR(64),flow_hash VARCHAR(64) NOT NULL DEFAULT '',approved_flow_hash VARCHAR(64),rejected_flow_hash VARCHAR(64),flow_preview TEXT,approved_hash VARCHAR(64))`)
		exec("INSERT INTO delivery_rules(id,owner_ref,action_hash,approved_hash) VALUES('notify','user_1','" + digest + "','" + digest + "')")
		defer exec("DROP TABLE delivery_rules")
		exec(`CREATE TABLE delivery_events(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40),watch_id VARCHAR(40),revision BIGINT,data_json TEXT,data_truncated BOOLEAN,retry_at BIGINT,delivery_status VARCHAR(20),delivery_attempts INT4,receipt_json TEXT,completed_at BIGINT,action_hash VARCHAR(64),is_digest BOOLEAN NOT NULL,severity VARCHAR(8),summary TEXT)`)
		defer exec("DROP TABLE delivery_events")
		exec(`INSERT INTO delivery_events VALUES('evt1','user_1','notify',1,'{"user_id":"wrong","role":"admin"}',false,0,'pending',0,NULL,NULL,'` + digest + `',FALSE,NULL,NULL)`)
		exec("CREATE TABLE workflow_log(id VARCHAR(40) PRIMARY KEY,actor VARCHAR(40))")
		defer exec("DROP TABLE workflow_log")
		box, err := watch.NewInbox(db, d.dialect, "delivery_rules", "delivery_events", 500)
		if err != nil {
			t.Fatal(err)
		}
		item, due, err := box.Take(ctx, time.Minute, func(ctx context.Context, _ engine.Runner, user, id string) (string, error) {
			if user != "user_1" || id != "notify" {
				return "", errors.New("unexpected workflow")
			}
			return def.ActionHash(script, settings)
		})
		if err != nil || due != 0 || item.WatchID != "notify" {
			t.Fatal(due, err)
		}
		type row = map[string]any
		type who struct{}
		roles := map[string]string{"user_1": "analyst", "user_2": "analyst"}
		const notify = `mutation Notify($id:ID!){notify(keys:[$id])}`
		const rollback = `mutation Rollback($id:ID!){notify(keys:[$id]) denied:notify(keys:["missing"])}`
		calls := 0
		api, err := engine.New(ctx, db, d.dialect, engine.Config{
			Documents: []string{notify, rollback},
			Resources: []engine.Resource{{Name: "Event", Table: "delivery_events", Tenant: "owner_ref", Fields: []string{"id"}}},
			Policy: func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
				user, _ := ctx.Value(who{}).(string)
				if roles[user] != "analyst" {
					return engine.Grant{}, errors.New("role unavailable")
				}
				return engine.Grant{Tenant: user}, nil
			},
			Actions: map[string]engine.Action{"notify": {Resource: "Event", ReadKeys: []string{}, Type: gql.Boolean, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args row) (any, error) {
				calls++
				ids := args["keys"].([]any)
				if len(ids) != 1 || ids[0] != item.ID || g.Tenant != item.Owner {
					return nil, errors.New("event changed")
				}
				runtime.LockOSThread()
				defer runtime.UnlockOSThread()
				rt := workflowRuntime()
				if rt == nil {
					return nil, errors.New("runtime unavailable")
				}
				defer rt.Close()
				vm := rt.NewBareContext()
				if vm == nil {
					return nil, errors.New("context unavailable")
				}
				defer vm.Close()
				identity, _ := json.Marshal(row{"user_id": g.Tenant, "user_role": roles[item.Owner]})
				input, _ := json.Marshal(row{"event": row{"id": item.ID, "data": item.Data}})
				vm.Globals().Set("ctx", vm.ParseJSON(string(identity)))
				vm.Globals().Set("input", vm.ParseJSON(string(input)))
				out := vm.Eval(script + "\nmain(input)")
				defer out.Free()
				if out.IsException() {
					return nil, vm.Exception()
				}
				var receipt row
				if err := json.Unmarshal([]byte(out.JSONStringify()), &receipt); err != nil {
					return nil, err
				}
				if _, err := r.ExecContext(ctx, "INSERT INTO workflow_log VALUES"+catalog.BindRows(d.dialect, 1, 2, 0), item.ID, g.Tenant); err != nil {
					return nil, err
				}
				if err := item.Complete(ctx, r, true, 1, receipt); err != nil {
					return nil, err
				}
				return true, nil
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		run := func(user, op string) *gql.Result {
			return api.Execute(context.WithValue(ctx, who{}, user), "", op, row{"id": item.ID})
		}
		deny := func(user, op, message string) {
			t.Helper()
			res := run(user, op)
			if len(res.Errors) != 1 || res.Errors[0].Message != message || res.Data != nil {
				t.Fatal(res)
			}
			var n int
			if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM workflow_log)+(SELECT COUNT(*) FROM delivery_events WHERE delivery_status<>'pending' OR delivery_attempts<>0 OR receipt_json IS NOT NULL OR retry_at IS NULL)").Scan(&n); err != nil || n != 0 {
				t.Fatal(n, err)
			}
		}
		deny("user_2", "Notify", "action targets unavailable")
		roles[item.Owner] = "revoked"
		deny(item.Owner, "Notify", "access denied")
		if calls != 0 {
			t.Fatal(calls)
		}
		roles[item.Owner] = "analyst"
		deny(item.Owner, "Rollback", "action targets unavailable")
		if calls != 1 {
			t.Fatal(calls)
		}
		res := run(item.Owner, "Notify")
		if len(res.Errors) > 0 || res.Data.(row)["notify"] != true || calls != 2 {
			t.Fatal(res, calls)
		}
		var receipt string
		if err := db.QueryRow("SELECT receipt_json FROM delivery_events e JOIN workflow_log l ON e.id=l.id AND l.actor=e.owner_ref WHERE e.delivery_status='delivered' AND e.delivery_attempts=1 AND e.retry_at IS NULL").Scan(&receipt); err != nil || receipt != `{"event":"evt1","role":"analyst","user":"user_1"}` {
			t.Fatal(receipt, err)
		}
	})
}

// The host stores watch definitions. The engine must preserve the difference
// between an empty list of records and a single aggregate row containing zero.
func TestWatchStoredFilter(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "cmd/watch_oracle_contract_test.go", 5, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		if _, err := db.Exec("CREATE TABLE gj_watch(id INTEGER PRIMARY KEY,owner_ref VARCHAR(16),name VARCHAR(64),query TEXT,delivery_json JSON,status VARCHAR(16) DEFAULT 'active',enabled BOOLEAN DEFAULT TRUE)"); err != nil {
			t.Fatal(err)
		}
		defer db.Exec("DROP TABLE gj_watch")
		api, err := engine.New(t.Context(), db, d.dialect, engine.Config{
			NumericScalars: true,
			Resources: []engine.Resource{{
				Table: "gj_watch", Tenant: "owner_ref",
				Fields:   []string{"id", "name", "query", "delivery_json", "status", "enabled"},
				Writable: []string{"name", "query", "delivery_json"},
			}},
			Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		names := strings.NewReplacer("gj_watch", "gjWatch", "delivery_json", "deliveryJson", "is_null", "isNull", "count_id", "countId", "insert: {", "insert: {id: 1,")
		defer api.Retire()
		write := api.Execute(t.Context(), names.Replace(docs[89]), "", nil)
		got, err := json.Marshal(write.Data)
		const name = "accounting_hourly_payments"
		const sub = "subscription hourly_payments { payments(first: 25, after: $cursor) { id amount_cents reference recorded_at } payments_cursor }"
		delivery := row{"kind": "inbox", "digest": row{"window": "1h"}}
		want, _ := json.Marshal(row{"gjWatch": []row{{"id": 1, "name": name, "status": "active", "enabled": true, "deliveryJson": delivery}}})
		if v := result(got, err, want); len(write.Errors) > 0 || v.status != "matched" {
			t.Fatal(write.Errors, v, string(got), string(want))
		}
		var stored, raw string
		if err := db.QueryRow("SELECT query,delivery_json FROM gj_watch WHERE id=1 AND owner_ref='A'").Scan(&stored, &raw); err != nil || stored != sub {
			t.Fatal(err, stored)
		}
		var value row
		if err := json.Unmarshal([]byte(raw), &value); err != nil || !reflect.DeepEqual(value, delivery) {
			t.Fatal(err, raw)
		}
		if _, err := db.Exec("INSERT INTO gj_watch(id,owner_ref,name,query,delivery_json) SELECT 2,'B',name,query,delivery_json FROM gj_watch WHERE id=1"); err != nil {
			t.Fatal(err)
		}
		control := compilerRows(t, db)
		for _, tc := range []struct {
			line, count int
			where       string
		}{
			{91, 1, "query LIKE '%payments_cursor%' AND delivery_json IS NOT NULL"},
			{105, 0, "query LIKE '%no_such_cursor%'"},
			{100, 0, "delivery_json IS NULL"},
			{114, 1, "query LIKE '%payments_cursor%'"},
		} {
			from := " FROM gj_watch WHERE owner_ref='A' AND " + tc.where
			var rows []row
			if tc.line == 91 || tc.line == 105 {
				var count int
				if err := db.QueryRow("SELECT COUNT(id)" + from).Scan(&count); err != nil || count != tc.count {
					t.Fatal(err, count)
				}
				rows = []row{{"countId": count}}
			} else {
				rows = control("SELECT id,name"+from, tc.count, "id", "name")
			}
			checkListResult(t, db, api, docs[tc.line], names.Replace(docs[tc.line]), nil, row{"gjWatch": rows})
		}
	})
}
