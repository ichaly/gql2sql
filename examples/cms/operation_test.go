package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
)

func TestOperationModule(t *testing.T) {
	var module operationModule
	_, err := module.invoke(t.Context(), `let calls=0; export default {id:"calc",async handler(options){if(!options.n)throw Error("reject");return {calls:++calls,n:options.n*2}}}`, "", nil)
	if err != nil || module.id != "calc" {
		t.Fatal(err)
	}
	for range 2 {
		raw, err := module.invoke(t.Context(), "", `{"n":4}`, nil)
		if err != nil || raw != `{"calls":1,"n":8}` {
			t.Fatal(raw, err)
		}
	}
	if _, err := module.invoke(t.Context(), "", "{}", nil); !errors.Is(err, rejectedOperation) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := module.invoke(ctx, "", "{}", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, code := range []string{`export default {}`, `export default {id:"x !",handler(){}}`, `export default {id:Promise.resolve("x"),handler(){}}`, `import 'other';export default {id:"x",handler(){}}`} {
		if _, err := new(operationModule).invoke(t.Context(), code, "", nil); err == nil {
			t.Fatal("accepted", code)
		}
	}
}

func TestOperationModuleOptions(t *testing.T) {
	var m operationModule
	if _, err := m.invoke(t.Context(), `export default {id:"inspect",handler(o){return o}}`, "", nil); err != nil {
		t.Fatal(err)
	}
	values := map[string]string{"$last": `{"v":[2,null],"flag":false}`, "10": `{"title":"示例"}`}
	raw, err := m.invoke(t.Context(), "", `{"nested":["{{ $last.v[0] }}","{{$last.v.1}}","{{10}}","{{ $last.flag }}"],"text":"{{10.title}} = {{$last.v}}","missing":"{{99.x}}"}`, values)
	if err != nil || raw != `{"nested":[2,null,{"title":"示例"},false],"text":"示例 = [2,null]","missing":"undefined"}` {
		t.Fatal(raw, err)
	}
}

func TestRegistryOperation(t *testing.T) {
	db, d := storageDB(t)
	const ext = "521a8301-2ddb-47aa-b0d6-8f192ac5b478"
	const version = "0096de7b-803a-48cf-8b4f-1748cbe04a21"
	packet := testArchive(t, [2]string{"package.json", `{"name":"double-demo","version":"1.0.0","directus:extension":{"type":"operation","sandbox":{"enabled":true,"requestedScopes":{}},"path":{"api":"dist/api.js","app":"dist/app.js"}}}`}, [2]string{"dist/api.js", `export default {id:"doubleDemo",async handler(o){if(o.selection)return [o.selection.collection,o.selection.keys,o.actor,o.selection.reason,o.selection.count,o.selection.flag,o.selection.at];if(!o.value)throw Error();return {total:o.value*2}}}`})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			fmt.Fprint(w, `{"version":"2024-01-29"}`)
		case "/extensions/" + ext:
			fmt.Fprintf(w, `{"data":{"id":%q,"type":"operation","name":"double-demo","verified":false,"total_downloads":4,"versions":[{"id":%q,"version":"1.0.0","type":"operation","verified":false,"host_version":"^11","publish_date":"2026-01-01","unpacked_size":300,"file_count":2,"publisher":{"username":"team","verified":true},"bundled":[]}]}}`, ext, version)
		case "/download/" + version:
			w.Header().Set("Content-Type", "application/gzip")
			w.Write(packet)
		default:
			t.Error(r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := config(db, d, security{}, nil)
	registry(srv.URL, srv.Client().Transport, false).installActions(&cfg, d)
	api, err := engine.New(t.Context(), db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	run := func(actor, op string, fail bool) string {
		t.Helper()
		ctx := context.WithValue(t.Context(), identity{}, session{id: actor, tenant: "A"})
		res := api.Execute(ctx, "mutation{item:"+op+"}", "", nil)
		data, _ := json.Marshal(res.Data)
		if fail {
			if len(res.Errors) != 1 || res.Data != nil {
				t.Fatal(op, res.Errors, string(data))
			}
			return res.Errors[0].Message
		}
		if len(res.Errors) > 0 {
			t.Fatal(op, res.Errors)
		}
		if string(data) == `{"item":true}` {
			return ""
		}
		var records struct{ Item []struct{ ID string } }
		if json.Unmarshal(data, &records) != nil || len(records.Item) != 1 || records.Item[0].ID == "" {
			t.Fatal(op, string(data))
		}
		return records.Item[0].ID
	}
	run("admin", `installRegistryExtension(extension:"`+ext+`",version:"`+version+`")`, false)
	var key string
	if err := db.QueryRow("SELECT id FROM app_extensions WHERE tenant_id='A' AND operation_key='doubleDemo' AND enabled=1").Scan(&key); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_extensions WHERE tenant_id='A' AND id="+d.Bind(1), key)
	flow := run("admin", `flows(insert:{name:"Double Test",entryStep:1,event:"submitReview",state:"active"}){id}`, false)
	defer db.Exec("DELETE FROM app_flows WHERE id="+d.Bind(1), flow)
	add := `operations(insert:{flow:{connect:` + flow + `},step:1,kind:`
	if msg := run("admin", add+`"notRegistered"}){id}`, true); msg != "unknown operation" {
		t.Fatal(msg)
	}
	for _, key := range []string{"$last", "$trigger", "$accountability", "__proto__", "1", "bad.name", "", strings.Repeat("k", 65)} {
		if msg := run("admin", add+`"doubleDemo",outputKey:"`+key+`"}){id}`, true); msg != "invalid output key" {
			t.Fatal(key, msg)
		}
	}
	run("admin", add+`"doubleDemo",options:{value:7}}){id}`, false)
	operationModules.Purge()
	counter := &queryCounter{Runner: db, match: []string{""}}
	for range 3 {
		module, err := loadOperation(t.Context(), counter, d, "A", digest(packet))
		if err != nil || module == nil || module.id != "doubleDemo" || counter.queries != 1 || counter.writes != 0 {
			t.Fatal(err, counter.queries, counter.writes)
		}
	}
	operationModules.Purge()
	submit := func(fail bool) {
		t.Helper()
		id := run("editor", `articles(insert:{title:"Test module"}){id}`, false)
		msg := run("editor", "submitReview(id:"+id+")", fail)
		if fail {
			var n int
			if err := db.QueryRow("SELECT count(*) FROM app_articles WHERE id="+d.Bind(1)+" AND status='draft' AND NOT EXISTS(SELECT 1 FROM app_runs WHERE item_id="+d.Bind(2)+") AND NOT EXISTS(SELECT 1 FROM app_notifications WHERE article_id="+d.Bind(3)+")", id, id, id).Scan(&n); err != nil || n != 1 {
				t.Fatal(err, n, msg)
			}
			return
		}
		var trace []byte
		var records []flowTrace
		if err := db.QueryRow("SELECT trace FROM app_runs WHERE flow_name='Double Test' AND item_id="+d.Bind(1), id).Scan(&trace); err != nil || json.Unmarshal(trace, &records) != nil || len(records) != 1 || records[0] != (flowTrace{Position: 1, Step: 1, Kind: "doubleDemo", Status: "resolve", Result: `{"total":14}`}) {
			t.Fatal(err, string(trace))
		}
	}
	submit(false)
	manual := run("admin", `flows(insert:{name:"Manual selection",confirmation:{fields:[{field:"reason",type:"string",required:true},{field:"count",type:"integer",required:true},{field:"flag",type:"boolean",required:true},{field:"at",type:"dateTime",required:true}]},event:"manual",state:"active"}){id}`, false)
	defer db.Exec("DELETE FROM app_flows WHERE id="+d.Bind(1), manual)
	run("admin", `operations(insert:{flow:{connect:`+manual+`},step:1,kind:"doubleDemo",options:{selection:"{{ $trigger.body }}",actor:"{{ $accountability.user }}"}}){id}`, false)
	ctx := context.WithValue(t.Context(), identity{}, session{id: "editor", tenant: "A"})
	res := api.Execute(ctx, `mutation{triggerFlowOnArticles(id:`+manual+`,keys:[2,1],values:{reason:"ok",count:0,flag:false,at:"2028-02-29T00:00"})}`, "", nil)
	raw, err := json.Marshal(res.Data)
	if err != nil || len(res.Errors) > 0 || string(raw) != `{"triggerFlowOnArticles":"[\"articles\",[\"2\",\"1\"],\"editor\",\"ok\",0,false,\"2028-02-29T00:00\"]"}` {
		t.Fatal(string(raw), err, res.Errors)
	}
	run("admin", `flows(id:`+manual+`,update:{selectionMode:"OPTIONAL"}){id}`, true)
	for _, invalid := range []string{`[]`, `["products","products"]`, `["accounts"]`} {
		run("admin", `flows(id:`+manual+`,update:{targets:`+invalid+`}){id}`, true)
	}
	run("admin", `flows(id:`+manual+`,update:{targets:["products","tags"],selectionMode:"optional"}){id}`, false)
	// Browser tests can delete the original products before this suite runs.
	if _, err := db.Exec("INSERT INTO app_products(id,tenant_id,name,price) VALUES(73001,'A','first',1),(73002,'A','second',2),(73003,'B','other',3)"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_products WHERE id IN (73001,73002,73003)")
	for _, tc := range []struct{ target, keys, want string }{
		{"Articles", "[2,1]", ""}, {"Products", "[73001,73003]", ""}, {"Products", "[73002,73001]", `["products",["73002","73001"],"editor","ok",0,false,"2028-02-29T00:00"]`}, {"Tags", "[]", `["tags",[],"editor","ok",0,false,"2028-02-29T00:00"]`},
	} {
		response := api.Execute(ctx, `mutation{result:triggerFlowOn`+tc.target+`(id:`+manual+`,keys:`+tc.keys+`,values:{reason:"ok",count:0,flag:false,at:"2028-02-29T00:00"})}`, "", nil)
		if tc.want == "" {
			if len(response.Errors) != 1 || response.Data != nil {
				t.Fatal(tc, response)
			}
			continue
		}
		if len(response.Errors) != 0 || response.Data.(map[string]any)["result"] != tc.want {
			t.Fatal(tc, response)
		}
	}
	var executions int
	if err := db.QueryRow("SELECT count(*) FROM app_runs WHERE flow_name='Manual selection' AND tenant_id='A'").Scan(&executions); err != nil || executions != 3 {
		t.Fatal(err, executions)
	}
	run("admin", `updateExtension(id:"`+key+`",enabled:false)`, false)
	submit(true)
	run("admin", `updateExtension(id:"`+key+`",enabled:true)`, false)
	submit(false)
	run("admin", `uninstallRegistryExtension(id:"`+key+`")`, false)
	submit(true)
}

func TestOperationModuleLimits(t *testing.T) {
	ctx := t.Context()
	var m operationModule
	if _, err := m.invoke(ctx, `export default {
 id:"limits", handler({mode}) {
   if (mode==="pending") return new Promise(()=>{})
   if (mode==="large") return "x".repeat(65535)
   if (mode==="cycle") { const a={}; a.self=a; return a }
   return null
 }
 }`, "", nil); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"pending", "large", "cycle"} {
		if result, err := m.invoke(ctx, "", `{"mode":"`+mode+`"}`, nil); !errors.Is(err, unavailable) || result != "" {
			t.Fatal(mode, err, len(result))
		}
	}
	if result, err := m.invoke(ctx, "", "{}", nil); err != nil || result != "null" {
		t.Fatal(result, err)
	}
	manifest := new(packageManifest)
	manifest.Extension.Type = "operation"
	manifest.Extension.Path = json.RawMessage(`{"api":"api.js"}`)
	raw := testArchive(t, [2]string{"api.js", `export default {id:"local",handler(){return true}}`})
	if op, err := operationFromPackage(ctx, manifest, raw, digest(raw)); op != nil || err != nil {
		t.Fatal("non-sandboxed module registered", err)
	}
	manifest.Extension.Sandbox.Enabled = true
	manifest.Extension.Sandbox.RequestedScopes = map[string]json.RawMessage{"log": json.RawMessage("true")}
	if op, err := operationFromPackage(ctx, manifest, raw, digest(raw)); op != nil || !errors.Is(err, unavailable) {
		t.Fatal("unsupported scope accepted", err)
	}
}

func TestOperationRuntime(t *testing.T) {
	var m operationModule
	_, err := m.invoke(t.Context(), `let calls=0;export default {id:"runtime",async handler(mode){
  if(mode==="wait") return Atomics.wait(new Int32Array(new SharedArrayBuffer(4)),0,0,1)
  if(mode==="cancel") {while(true){}}
  if(mode==="budget") return new ArrayBuffer(48*1024*1024).byteLength
  return {calls:++calls,value:await Promise.resolve(mode)}
 }}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{`"wait"`, `"budget"`} {
		if out, err := m.invoke(t.Context(), "", mode, nil); err == nil || out != "" {
			t.Fatal(mode, err, out)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if out, err := m.invoke(ctx, "", `"cancel"`, nil); !errors.Is(err, context.DeadlineExceeded) || out != "" {
		t.Fatal(err, out)
	}
	for range 4 {
		t.Run("isolated", func(t *testing.T) {
			t.Parallel()
			if out, err := m.invoke(t.Context(), "", `42`, nil); err != nil || out != `{"calls":1,"value":42}` {
				t.Fatal(err, out)
			}
		})
	}
}

func BenchmarkOperationModule(b *testing.B) {
	const source = `let calls=0; export default {id:"calc",async handler(options){return {calls:++calls,n:await Promise.resolve(options.n*2)}}}`
	var m operationModule
	if _, err := m.invoke(b.Context(), source, "", nil); err != nil {
		b.Fatal(err)
	}
	for _, tc := range []struct{ kind, raw string }{{"Simple", `{"n":4}`}, {"Template", `{"n":"{{ $last.value }}"}`}} {
		b.Run(tc.kind, func(b *testing.B) {
			data := map[string]string{"$last": `{"value":4}`}
			for b.Loop() {
				if out, err := m.invoke(b.Context(), "", tc.raw, data); err != nil || out != `{"calls":1,"n":8}` {
					b.Fatal(err, out)
				}
			}
		})
	}
}
