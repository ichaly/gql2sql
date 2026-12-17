package graphjintest

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/change"
	gql "github.com/gql-go/graphql"
)

// Exercise the two pinned scripts through a test-only host. The engine owns
// the resource, authorized action, derived fields and transaction boundaries.
func TestWorkflowCatalog(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "tests/catalog_control_plane_test.go", 15, checkWorkflowCatalog)
}

func checkWorkflowCatalog(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	type row = map[string]any
	type reader struct{}
	const name = "catalog_integration_workflow"
	const item = "workflow:" + name
	const target = `where:{name:{eq:"catalog_integration_workflow"}}`
	const variable = `variables: [{ name: "customer_id", type: "number", required: true }]`
	for line, part := range map[int]string{125: `search: "catalog integration workflow"`, 168: "customer_id: 42", 225: "delete: true"} {
		if !strings.Contains(docs[line], part) {
			t.Fatal(line, docs[line])
		}
	}
	scripts := map[int]string{}
	for _, line := range []int{91, 195} {
		_, body, ok := strings.Cut(docs[line], `code: "`)
		code, _, end := strings.Cut(body, `"`)
		if !ok || !end || !strings.Contains(docs[line], variable) {
			t.Fatal(docs[line])
		}
		scripts[line] = code
	}
	cfg := exampleConfig("flow_")
	tagType, tagSQL := "TEXT", "tags"
	if d.name == "postgres" {
		tagType, tagSQL = "TEXT[]", "array_to_json(tags)"
	}
	addAgentTables(t, db, &cfg, agentFixture{
		"workflows",
		"id VARCHAR(80) PRIMARY KEY,name VARCHAR(80) UNIQUE,tenant VARCHAR(8) NOT NULL,description TEXT,title TEXT,catalog_item_id VARCHAR(128),tags " + tagType + ",code TEXT,source_hash VARCHAR(64)",
		"('private','private','B','hidden','catalog integration workflow','workflow:private',NULL,'hidden','hidden')",
		"id name description title catalog_item_id tags code source_hash",
	})
	r := &cfg.Resources[0]
	r.Name, r.Tenant, r.Delete = "Workflow", "tenant", true
	r.Writable = []string{"name", "description", "tags", "code"}
	r.Search = engine.Search{CrossField: true, Columns: []string{"title"}}
	r.Arrays = map[string]engine.Array{"tags": {Type: gql.String}}
	r.Derived = map[string]engine.Derived{
		"name": {Columns: []string{"title", "catalog_item_id"}, Compute: func(v any) (row, error) {
			return row{"title": strings.ReplaceAll(v.(string), "_", " "), "catalog_item_id": "workflow:" + v.(string)}, nil
		}},
		"code": {Columns: []string{"source_hash"}, Compute: func(v any) (row, error) {
			return row{"source_hash": fmt.Sprintf("%x", sha256.Sum256([]byte(v.(string))))}, nil
		}},
	}
	cfg.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		if ctx.Value(reader{}) != nil && (a.Custom || a.Action != "list" && a.Action != "get" || slices.Contains(a.Fields, "code")) {
			return engine.Grant{}, engine.ErrFieldDenied
		}
		return engine.Grant{Tenant: "A"}, nil
	}
	clock, err := change.New(d.dialect.(change.Source), *r)
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := clock.Migration(r.Name)
	if err != nil {
		t.Fatal(err)
	}
	for i, q := range ddl {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
		if i == 0 || strings.HasPrefix(q, "CREATE FUNCTION ") {
			drop := "DROP TABLE " + strings.Fields(q)[2]
			if i != 0 {
				drop = "DROP FUNCTION " + strings.Fields(q)[2] + " CASCADE"
			}
			t.Cleanup(func() {
				if _, err := db.Exec(drop); err != nil {
					t.Error(err)
				}
			})
		}
	}
	cfg.Revision = clock.Revision
	calls := 0
	cfg.Actions = map[string]engine.Action{"runWorkflow": {
		Resource: r.Name, ReadKeys: []string{"code"}, Type: gql.NewNonNull(gql.String),
		Args: gql.FieldConfigArgument{"customerId": {Type: gql.NewNonNull(gql.Int)}},
		Run: func(ctx context.Context, runner engine.Runner, g engine.Grant, args row) (any, error) {
			calls++
			keys := args["keys"].([]any)
			if len(keys) != 1 {
				return nil, errors.New("one workflow required")
			}
			rows, err := runner.QueryContext(ctx, "SELECT code FROM flow_workflows WHERE id="+d.dialect.Bind(1)+" AND tenant="+d.dialect.Bind(2), keys[0], g.Tenant)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			var code string
			if !rows.Next() || rows.Scan(&code) != nil || code != scripts[91] && code != scripts[195] {
				return nil, errors.New("unexpected source")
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
			out := vm.Eval(fmt.Sprintf("%s\nmain({customer_id:%d})", code, args["customerId"]))
			defer out.Free()
			if out.IsException() {
				return nil, vm.Exception()
			}
			return out.JSONStringify(), nil
		},
	}}
	api := exampleEngine(t, db, d, cfg)
	defer api.Retire()
	ctx := t.Context()
	guest := context.WithValue(ctx, reader{}, true)
	revision := func() string {
		v, err := clock.Revision(ctx, db, r.Name, "A")
		if err != nil || v == "" {
			t.Fatal(v, err)
		}
		return v
	}
	before := revision()
	execute := func(line int, q string, want row) {
		t.Helper()
		res := api.Execute(ctx, q, "", nil)
		raw, err := json.Marshal(res.Data)
		expected, _ := json.Marshal(want)
		if v := result(raw, err, expected); len(res.Errors) != 0 || v.status != "matched" {
			t.Fatal(line, q, res.Errors, string(raw), v)
		}
	}
	const search = `{workflows(search:"catalog integration workflow",orderBy:{name:asc},limit:5){catalogItemId title description}}`
	const source = `{workflows(` + target + `,limit:1){name code sourceHash}}`
	const run = `mutation{runWorkflow(keys:["catalog_integration_workflow"],customerId:42)}`
	for _, tc := range []struct {
		line                    int
		desc, tag, output, hash string
	}{
		{91, "Integration workflow for catalog discovery", "catalog", `{"customer_id":42,"ok":true}`, "787fee3a837373bf911c6913e21684c4363022f615d4ba47f4569cf52369362e"},
		{195, "Updated integration workflow", "updated", `{"customer_id":42,"updated":true}`, "8122e565921413e1c7b8c688d4bcc5435f93c2948d340426ef16851fc1d826e2"},
	} {
		code := scripts[tc.line]
		hash := tc.hash
		tags := []string{"integration", tc.tag}
		q := strings.NewReplacer("insert: {", `insert: {id:"catalog_integration_workflow",`, "gj_workflow", "workflows", variable, "", "source_hash", "sourceHash", "catalog_item_id", "catalogItemId", "catalog_revision", "tags").Replace(docs[tc.line])
		want := row{"name": name, "description": tc.desc, "tags": tags, "sourceHash": hash}
		if tc.line == 91 {
			want["catalogItemId"] = item
		}
		checkDenied(t, api, guest, db, q, nil, 0)
		execute(tc.line, q, row{"workflows": []row{want}})
		now := revision()
		if now == before {
			t.Fatal("unchanged revision")
		}
		before = now
		var stored, digest, labels string
		if err := db.QueryRow("SELECT code,source_hash,"+tagSQL+" FROM flow_workflows WHERE tenant='A' AND name='catalog_integration_workflow'").Scan(&stored, &digest, &labels); err != nil || stored != code || digest != hash || labels != `["integration","`+tc.tag+`"]` {
			t.Fatal(err, stored, digest, labels)
		}
		checkOperationAs(t, guest, db, api, docs[125], search, "", nil, row{"workflows": []row{{"catalogItemId": item, "title": "catalog integration workflow", "description": tc.desc}}})
		checkDenied(t, api, guest, db, source, nil, 0)
		checkDenied(t, api, guest, db, run, nil, 0)
		checkOperationResult(t, db, api, docs[125], source, "", nil, row{"workflows": []row{{"name": name, "code": code, "sourceHash": hash}}})
		execute(168, run, row{"runWorkflow": tc.output})
	}
	const remove = `mutation{workflows(` + target + `,delete:true){name}}`
	checkDenied(t, api, guest, db, remove, nil, 0)
	execute(225, remove, row{"workflows": []row{{"name": name}}})
	checkOperationAs(t, guest, db, api, docs[125], search, "", nil, row{"workflows": []row{}})
	exampleRows(t, db, "name", "flow_workflows r WHERE tenant='A'", 0)
	if res := api.Execute(ctx, run, "", nil); len(res.Errors) != 1 || res.Errors[0].Message != "action targets unavailable" || res.Data != nil || calls != 2 || revision() == before {
		t.Fatal(res.Errors, res.Data, calls)
	}
}
