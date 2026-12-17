package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
)

// Owner-scoped journals exercise ordinary resources. The host supplies keys,
// defaults and ownership. No task or conversation types are built into the engine.
func TestServiceJournal(t *testing.T) {
	cases := checkedInventory(t)
	threads := compilerDocuments(t, cases, "serv/threads_graphql_test.go", 5)
	notices := compilerDocuments(t, cases, "serv/tasks_notices_test.go", 3)
	closeTask := cases.documentAt(t, "serv/annotations_test.go", 410, 16)
	store := compilerDocuments(t, cases, "cmd/postgres_store_test.go", 10)
	compilerDatabases(t, cases, "serv/tasks_flow_test.go", 4, func(t *testing.T, db *sql.DB, d database, tasks map[int]string) {
		type row = map[string]any
		type owner struct{}
		cfg := exampleConfig("journal_")
		cfg.Policy = func(ctx context.Context, _ engine.Access) (engine.Grant, error) {
			id, _ := ctx.Value(owner{}).(string)
			if id == "admin" {
				id = "A"
			}
			if id == "" {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return engine.Grant{Tenant: id}, nil
		}
		const head = "id VARCHAR(16) PRIMARY KEY,tenant VARCHAR(4) NOT NULL,"
		addAgentTables(t, db, &cfg,
			agentFixture{"tasks", head + "goal VARCHAR(80),status VARCHAR(12) DEFAULT 'open',outcome VARCHAR(16)", "('seed','C','other','open',NULL)", "id goal status outcome"},
			agentFixture{"entries", head + "task_id VARCHAR(16),body VARCHAR(64),origin VARCHAR(12) DEFAULT 'user',FOREIGN KEY(task_id) REFERENCES journal_tasks(id)", "('seed','C','seed','hidden','user')", "id task_id body origin"},
			agentFixture{"threads", head + "title VARCHAR(64),unread BOOLEAN DEFAULT FALSE", "('seed','C','other',FALSE)", "id title unread"},
			agentFixture{"messages", head + "thread_id VARCHAR(16),seq INTEGER,role VARCHAR(16),content VARCHAR(64),FOREIGN KEY(thread_id) REFERENCES journal_threads(id)", "('seed','C','seed',1,'user','hidden')", "id thread_id seq role content"})
		for i := range cfg.Resources {
			r := &cfg.Resources[i]
			switch r.Table {
			case "journal_tasks":
				r.Writable = []string{"goal", "status", "outcome"}
			case "journal_entries":
				r.Writable = []string{"task_id", "body"}
				r.Relations = map[string]string{"task": "task_id"}
			case "journal_threads":
				r.Writable = []string{"title", "unread"}
			case "journal_messages":
				r.Writable = r.Fields[1:]
				r.Relations = map[string]string{"thread": "thread_id"}
			}
		}
		api := exampleEngine(t, db, d, cfg)
		defer api.Retire()
		alice := context.WithValue(t.Context(), owner{}, "A")
		bob := context.WithValue(t.Context(), owner{}, "B")
		names := strings.NewReplacer("gj_task_entry", "entries", "gj_thread_message", "messages", "gj_thread", "threads", "gj_task", "tasks", "task_id", "taskId")
		write := func(q string, vars, want row) {
			t.Helper()
			resultData := api.Execute(alice, q, "", vars)
			raw, err := json.Marshal(resultData.Data)
			expected, _ := json.Marshal(want)
			if v := result(raw, err, expected); len(resultData.Errors) != 0 || v.status != "matched" {
				t.Fatal(q, resultData.Errors, v, string(raw))
			}
		}
		insert := func(doc, id string) string {
			return strings.Replace(names.Replace(doc), "insert: {", `insert: {id:"`+id+`",`, 1)
		}
		const goal = "Trace the roast backlog"
		write(insert(tasks[23], "task:1"), nil, row{"tasks": []row{{"id": "task:1", "goal": goal, "status": "open"}}})
		vars := row{"taskId": "task:1"}
		entry := strings.NewReplacer("$taskId: String!", "$taskId: ID!", "taskId: $taskId", "task:{connect:$taskId}").Replace(insert(tasks[38], "entry:1"))
		for _, id := range []string{"seed", "missing"} {
			r := api.Execute(alice, entry, "", row{"taskId": id})
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "relation target unavailable" {
				t.Fatal(id, r.Data, r.Errors)
			}
		}
		write(entry, vars, row{"entries": []row{{"id": "entry:1", "taskId": "task:1", "origin": "user"}}})
		read := strings.NewReplacer("tasks { id goal }", "task { id goal }", "$taskId: String!", "$taskId: ID!").Replace(names.Replace(tasks[44]))
		want := exampleRows(t, db, "id origin task.id task.goal", "journal_entries r JOIN journal_tasks task ON task.id=r.task_id AND task.tenant=r.tenant WHERE r.tenant='A' AND r.body='Check the current queue.'", 1)
		checkOperationAs(t, alice, db, api, tasks[44], read, "", vars, row{"entries": want})
		checkOperationAs(t, bob, db, api, tasks[44], read, "", vars, row{"entries": []row{}})
		checkOperationAs(t, bob, db, api, tasks[57], names.Replace(tasks[57]), "", nil, row{"tasks": []row{}})
		write(insert(notices[127], "task:2"), nil, row{"tasks": []row{{"id": "task:2", "goal": "Keep insert: text in the declared goal", "status": "open"}}})
		for _, line := range []int{147, 152} {
			checkOperationAs(t, engine.WithWritesHeld(alice), db, api, notices[line], names.Replace(notices[line]), "", nil, row{"tasks": []row{}})
		}
		write(names.Replace(closeTask), nil, row{"tasks": []row{{"id": "task:1", "status": "closed"}}})
		exampleRows(t, db, "id", "journal_tasks r WHERE tenant='A' AND id='task:1' AND status='closed' AND outcome='done'", 1)
		write(insert(store[183], "task:3"), nil, row{"tasks": []row{{"id": "task:3", "status": "open"}}})
		write(insert(threads[44], "topic"), nil, row{"threads": []row{{"id": "topic", "title": "Churn review", "unread": false}}})
		write(`mutation{messages(insert:[{id:"m1",thread:{connect:"topic"},seq:1,role:"user",content:"how many accounts churned?"},{id:"m2",thread:{connect:"topic"},seq:2,role:"assistant",content:"3 accounts churned."}]){id} threads(id:"topic",update:{unread:true}){id}}`, nil, row{"messages": []row{{"id": "m1"}, {"id": "m2"}}, "threads": []row{{"id": "topic"}}})
		write(`mutation{threads(id:"topic",update:{title:"Churn, Q3"}){id title unread}}`, nil, row{"threads": []row{{"id": "topic", "title": "Churn, Q3", "unread": true}}})
		write(`mutation{threads(id:"topic",update:{unread:false}){id unread}}`, nil, row{"threads": []row{{"id": "topic", "unread": false}}})
		checkOperationAs(t, alice, db, api, threads[80], names.Replace(threads[80]), "", nil, row{"threads": []row{{"id": "topic", "unread": false}}})
		checkOperationAs(t, bob, db, api, threads[92], names.Replace(threads[92]), "", nil, row{"threads": []row{}, "messages": []row{}})
		messages := exampleRows(t, db, "seq role content", "journal_messages r WHERE tenant='A' AND thread_id='topic' ORDER BY seq", 2)
		checkOperationAs(t, alice, db, api, "messages", `{messages(where:{threadId:{eq:"topic"}},orderBy:{seq:asc}){seq role content}}`, "", nil, row{"messages": messages})
		// Reconstruct a reader on the same persisted data. No session tables or
		// physical schema selectors are published by either generation.
		next := exampleEngine(t, db, d, cfg)
		defer next.Retire()
		checkOperationAs(t, context.WithValue(t.Context(), owner{}, "admin"), db, next, threads[97], names.Replace(threads[97]), "", nil, row{"threads": exampleRows(t, db, "id", "journal_threads r WHERE tenant='A' AND title='Churn, Q3' AND unread=FALSE", 1)})
		for i, line := range []int{195, 411} {
			if line == 411 {
				write(insert(store[405], "task:4"), nil, row{"tasks": []row{{"id": "task:4"}}})
			}
			persisted := exampleRows(t, db, "goal", "journal_tasks r WHERE tenant='A' ORDER BY id LIMIT 5", 3+i)
			checkOperationAs(t, alice, db, next, store[line], names.Replace(store[line]), "", nil, row{"tasks": persisted})
		}
		exampleRows(t, db, "id", "journal_tasks r WHERE tenant='A' AND ((id='task:3' AND goal='check the store') OR (id='task:4' AND goal='seen by both'))", 2)
		for _, line := range []int{226, 227, 228, 229} {
			if msg := rejectDocument(t, db, next, store[line]); !strings.Contains(msg, map[int]string{226: "auth_sessions", 227: "auth_sessions", 228: "artifacts", 229: "schema"}[line]) {
				t.Fatal(line, msg)
			}
		}
	})
}
