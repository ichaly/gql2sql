package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Use the selected operation, including fragments and comments, to enforce
// approval. A word appearing in a string, field or operation name is inert.
func TestServiceOperations(t *testing.T) {
	cases := checkedInventory(t)
	store := compilerDocuments(t, cases, "serv/internal_store_graphql_test.go", 10)
	experience := compilerDocuments(t, cases, "serv/experience_test.go", 3)
	recorder := compilerDocuments(t, cases, "serv/mcp_recorder_test.go", 3)
	filter := compilerDocuments(t, cases, "serv/mcp_contract_test.go", 1)
	saved := compilerDocuments(t, cases, "serv/managed_artifacts_test.go", 1)
	compilerDatabases(t, cases, "serv/mcp_test.go", 25, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		type row = map[string]any
		cfg := exampleConfig("tool_")
		const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
		addAgentTables(t, db, &cfg,
			agentFixture{"users", head + "name VARCHAR(8)", "(1,'A','Ada'),(2,'B','Ada')", "id name"},
			agentFixture{"logs", head + "message VARCHAR(32)", "(1,'A','mutation { unsafe }'),(2,'A','other')", "id message"},
			agentFixture{"orders", head + "status VARCHAR(8)", "(1,'A','open'),(2,'B','open')", "id status"},
			agentFixture{"accounts", "id INTEGER PRIMARY KEY,tenant VARCHAR(2)", "(1,'A'),(2,'B')", "id"},
			agentFixture{"artifacts", "id VARCHAR(32) PRIMARY KEY,tenant VARCHAR(2),name VARCHAR(16),content VARCHAR(16),owner_id VARCHAR(12)", "('base','B','private','hidden','user_2')", "id name content owner_id"})
		cfg.Resources[0].Writable = []string{"name"}
		cfg.Resources[0].Operations = []string{"get", "list", "count", "stats", "create", "update", "delete"}
		artifacts := &cfg.Resources[len(cfg.Resources)-1]
		artifacts.Writable = []string{"name", "content"}
		artifacts.Operations = []string{"get", "list", "count", "stats", "create", "update", "delete"}
		artifacts.Presets = []string{"owner_id"}
		cfg.Policy = func(_ context.Context, a engine.Access) (engine.Grant, error) {
			g := engine.Grant{Tenant: "A"}
			if a.PublicName == "artifacts" {
				g.Match = row{"owner_id": "user_1"}
			}
			return g, nil
		}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		schema, err := discover(t.Context(), api)
		if err != nil {
			t.Fatal(err)
		}
		held := engine.WithWritesHeld(t.Context())
		read := func(doc, root string, want []row) {
			t.Helper()
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			checkOperationAs(t, held, db, api, doc, q, "", nil, row{root: want})
		}
		rows := func(fields, from string) []row { return exampleRows(t, db, fields, "tool_"+from, 1) }
		ids := rows("id", "users r WHERE tenant='A'")
		for _, line := range []int{190, 482, 531, 538, 539, 540, 542} {
			read(docs[line], "users", ids)
		}
		for _, line := range []int{543, 544} {
			read(docs[line], "logs", rows("id", "logs r WHERE tenant='A' AND message='mutation { unsafe }'"))
		}
		read("{users(where:"+filter[124]+"){id}}", "users", rows("id", "users r WHERE tenant='A' AND name='Ada'"))
		read(experience[66], "orders", rows("id status", "orders r WHERE tenant='A' AND status='open'"))
		read(saved[157], "orders", rows("id status", "orders r WHERE tenant='A'"))
		for _, tc := range []struct{ root, doc string }{{"orders", experience[65]}, {"accounts", recorder[61]}, {"accounts", recorder[95]}} {
			read(tc.doc, tc.root, compilerRows(t, db)("SELECT COUNT(id) FROM tool_"+tc.root+" WHERE tenant='A'", 1, "count_id"))
		}
		for _, tc := range []struct{ doc, reason string }{{recorder[87], "nope"}, {docs[541], "MutationInput"}, {docs[545], "Mutation"}, {docs[546], "mutation_field"}, {docs[636], "invalid"}} {
			if msg := rejectDocument(t, db, api, tc.doc); !strings.Contains(msg, tc.reason) {
				t.Fatal(tc.doc, msg)
			}
		}
		registered, err := api.WithDocuments([]string{"query Listed{users{id}}"})
		if err != nil {
			t.Fatal(err)
		}
		if msg := rejectDocument(t, db, registered, docs[114]); msg != "unregistered document" {
			t.Fatal(msg)
		}
		replace := strings.NewReplacer(`createUser(input: {name: "test"})`, `users(insert:{id:4,name:"test"})`, "createUser { id }", "users(insert:{id:4}) { id }", "deleteUser(id: 1)", "users(id:1,delete:true)", "on users", "on Users", "{ id: 1 }) { id }", "{ id: 4 }) { ...userBits }")
		for _, line := range []int{171, 488, 518, 521, 522, 523, 524, 527, 528, 529, 530} {
			q := replace.Replace(docs[line])
			c := &queryCounter{Runner: db}
			r := api.ExecuteOn(held, c, q, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "mutation requires approval" || r.Data != nil || c.statements != 0 {
				t.Fatal(line, q, r.Errors, c.statements)
			}
		}
		for _, line := range []int{17, 28, 40, 132, 133, 144} {
			if msg := rejectDocument(t, db, api, store[line]); !strings.Contains(msg, "_graphjin_") {
				t.Fatal(line, msg)
			}
		}
		const id = "artifact:text-key"
		for _, tc := range []struct {
			line  int
			want  row
			state string
		}{
			{78, row{"id": id, "name": "text_key", "ownerId": "user_1"}, "hello"},
			{85, row{"id": id, "content": "updated"}, "updated"},
			{88, row{"id": id}, ""},
		} {
			q := strings.NewReplacer("_graphjin_artifacts", "artifacts", "owner_id", "ownerId").Replace(store[tc.line])
			var vars row
			if tc.line == 78 {
				q = strings.Replace(q, "mutation {", "mutation($input:[ArtifactsInsertRow!]!) {", 1)
				vars = row{"input": []any{row{"id": id, "name": "text_key", "content": "hello"}}}
			}
			r := api.Execute(t.Context(), q, "", vars)
			got, err := json.Marshal(r.Data)
			want, _ := json.Marshal(row{"artifacts": []row{tc.want}})
			if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" {
				t.Fatal(q, r.Errors, v, string(got))
			}
			var content string
			var total int
			expected := 2
			if tc.line == 88 {
				expected = 1
			}
			if err := db.QueryRow("SELECT COALESCE(MAX(CASE WHEN id='artifact:text-key' AND owner_id='user_1' AND tenant='A' THEN content END),''),COUNT(*) FROM tool_artifacts").Scan(&content, &total); err != nil || content != tc.state || total != expected {
				t.Fatal(tc.line, content, total, err)
			}
		}
	})
}

// An absent event and another owner's event must fail identically when
// marking one record. The API never grants ordinary notification inserts.
func TestServiceEventRead(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "serv/notifications_test.go", 4, func(t *testing.T, db *sql.DB, d database, docs map[int]string) {
		cfg := exampleConfig("notice_")
		addAgentTables(t, db, &cfg, agentFixture{"events", "id VARCHAR(12) PRIMARY KEY,tenant VARCHAR(2),kind VARCHAR(20),title VARCHAR(16),seen BOOLEAN", "('event-1','A','routine_answer','A watch fired',FALSE),('event-2','B','other','other',FALSE)", "id kind title seen"})
		r := &cfg.Resources[0]
		r.Operations = []string{"list", "get", "update"}
		r.Writable = []string{"seen"}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		q := strings.Replace(docs[69], "gj_notification", "events", 1)
		checkListResult(t, db, api, docs[69], q, nil, map[string]any{"events": []any{map[string]any{"id": "event-1", "kind": "routine_answer", "title": "A watch fired", "seen": false}}})
		for _, tc := range []struct{ q, reason string }{{strings.Replace(docs[83], "gj_notification", "events", 1), "insert"}, {`mutation{events(id:"event-1",update:{title:"other"}){id}}`, "title"}} {
			if msg := rejectDocument(t, db, api, tc.q); !strings.Contains(msg, tc.reason) {
				t.Fatal(tc.q, msg)
			}
		}
		for _, id := range []string{"event-x", "event-2", "event-1"} {
			result := api.Execute(t.Context(), `mutation Mark($id:ID!){events(where:{id:{eq:$id}},expectedCount:1,update:{seen:true}){id seen}}`, "", map[string]any{"id": id})
			raw, err := json.Marshal(result.Data)
			if id == "event-1" {
				if err != nil || len(result.Errors) != 0 || string(raw) != `{"events":[{"id":"event-1","seen":true}]}` {
					t.Fatal(result.Errors, string(raw), err)
				}
			} else if result.Data != nil || len(result.Errors) != 1 || result.Errors[0].Message != "change target unavailable" {
				t.Fatal(id, string(raw), result.Errors)
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM notice_events WHERE (id='event-1' AND title='A watch fired' AND seen="+d.dialect.Bind(1)+") OR (id='event-2' AND seen=FALSE)", id == "event-1").Scan(&n); err != nil || n != 2 {
				t.Fatal(id, n, err)
			}
		}
	})
}
