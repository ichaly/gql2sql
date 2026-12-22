package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/watch"
)

// GraphJin serv/watches_test.go:343,2713-2731,2784. Read the complete graph
// from the mutation transaction, even when the normal list is paged.
func TestWatchDependencies(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE watch_events(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),watch_id VARCHAR(40),seen BOOLEAN)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_events") })
		exec(t, db, "CREATE TABLE watch_rules(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),source_id VARCHAR(40),state VARCHAR(16))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_rules") })
		exec(t, db, `INSERT INTO watch_rules VALUES(1,'A','outside','on'),(2,'A','w_01','on'),(3,'A','w_02','on'),(4,'A','w_03','on'),(5,'A','w_04','on'),(6,'A','w_05','on'),(7,'A','w_06','on'),(8,'A','w_09','on'),(9,'A','w_08','off'),(10,'B','w_10','on')`)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `subscription Watch($source:String!){result:watchEvents(where:{watchId:{eq:$source}}){id}}`
		var api *engine.Engine
		cfg := engine.Config{Policy: policy, Refresh: 20 * time.Millisecond, DefaultLimit: 2, Extensions: []engine.Extension{func(s *engine.Schema) error {
			return s.OnWrite("watch_rules", "Check event dependencies.", engine.WriteHooks{ValidateRows: func(ctx context.Context, r engine.Runner, _ []any) error {
				rows, err := r.QueryContext(ctx, "SELECT id,source_id FROM watch_rules WHERE tenant_id="+d.Bind(1)+" AND state='on' ORDER BY id", ctx.Value(identity{}))
				if err != nil {
					return err
				}
				defer rows.Close()
				active := map[string]watch.Definition{}
				for rows.Next() {
					var id int
					var source string
					if err := rows.Scan(&id, &source); err != nil {
						return err
					}
					active[fmt.Sprintf("w_%02d", id)] = watch.Definition{Document: doc, Variables: map[string]any{"source": source}}
				}
				if err := rows.Err(); err != nil {
					return err
				}
				_, err = watch.Validate(ctx, api, "watchEvents", "watchId", active)
				return err
			}})
		}}}
		api = setup(t, db, d, &cfg)
		type row = map[string]any
		for _, tt := range []struct{ filter, want string }{
			{`{seen:{eq:false}}`, "event subscription requires a non-empty eq or in filter"},
			{`{watchId:{in:[]}}`, "event subscription requires a non-empty eq or in filter"},
			{`{or:[{watchId:{eq:"b"}},{seen:{eq:false}}]}`, "event source cannot appear inside OR or NOT"},
			{`{and:[{watchId:{eq:"b"}},{not:{watchId:{eq:"a"}}}]}`, "event source cannot appear inside OR or NOT"},
			{`{watchId:{eq:"a"}}`, "event subscription cannot include itself"},
			{`{watchId:{in:["c","b","c"]},or:[{seen:{eq:true}},{seen:{eq:false}}]}`, ""},
		} {
			q := "subscription{watchEvents(where:" + tt.filter + "){id}}"
			graph, err := watch.Validate(ctx, api, "watchEvents", "watchId", map[string]watch.Definition{"a": {Document: q}})
			if tt.want != "" {
				if err == nil || err.Error() != tt.want || graph != nil {
					t.Fatal(tt.filter, graph, err)
				}
			} else if err != nil || !reflect.DeepEqual(graph, map[string][]string{"a": {"b", "c"}}) {
				t.Fatal(tt.filter, graph, err)
			}
		}
		// The complete where object may be supplied through a variable too.
		const bound = `subscription Watch($where:WatchEventsWhere!){alias:watchEvents(where:$where){id}}`
		where := row{"and": []any{row{"watchId": row{"in": []any{"a", "b"}}}}}
		active := map[string]watch.Definition{"new": {Document: bound, Variables: row{"where": where}}}
		graph, err := watch.Validate(ctx, api, "watchEvents", "watchId", active)
		if err != nil || !reflect.DeepEqual(graph, map[string][]string{"new": {"a", "b"}}) {
			t.Fatal(graph, err)
		}
		where["or"] = []any{row{"watchId": row{"eq": "new"}}}
		if graph, err = watch.Validate(ctx, api, "watchEvents", "watchId", active); err == nil || err.Error() != "event source cannot appear inside OR or NOT" || graph != nil {
			t.Fatal(graph, err)
		}
		read := func(id int, want string) {
			t.Helper()
			var src, state string
			if err := db.QueryRow("SELECT source_id,state FROM watch_rules WHERE id="+d.Bind(1), id).Scan(&src, &state); err != nil || src+"/"+state != want {
				t.Fatal(id, src, state, err)
			}
		}
		reject := func(q string) {
			t.Helper()
			res := api.Execute(ctx, q, "", nil)
			if len(res.Errors) != 1 || res.Errors[0].Message != "subscription dependency cycle" || res.Data != nil {
				t.Fatal(res)
			}
		}
		reject(`mutation{a:watchRules(id:1,update:{state:"off"}){id} b:watchRules(id:9,update:{state:"on"}){id}}`)
		read(1, "outside/on")
		read(9, "w_08/off")
		exec(t, db, "UPDATE watch_rules SET state='on' WHERE id=9")
		reject(`mutation{watchRules(id:2,update:{sourceId:"outside"}){id}}`)
		read(2, "w_01/on")
		got := success(t, api.Execute(ctx, `mutation{watchRules(id:9,update:{sourceId:"w_07"}){id sourceId}}`, "", nil))
		if !reflect.DeepEqual(got, row{"watchRules": []any{row{"id": "9", "sourceId": "w_07"}}}) {
			t.Fatal(got)
		}
		read(9, "w_07/on")
		read(10, "w_10/on")
	})
}

type watchVariable int

func (my *watchVariable) MarshalJSON() ([]byte, error) {
	*my++
	if *my != 1 {
		return nil, fmt.Errorf("variable captured more than once")
	}
	return []byte(`"target-a"`), nil
}

// GraphJin serv/watches_test.go:2858-2979. The document name and variables
// stay unchanged while the registered operation starts reading another source.
func TestWatchResume(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE watch_events(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),watch_id VARCHAR(40),seen BOOLEAN)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_events") })
		exec(t, db, "CREATE TABLE watch_rules(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),source_id VARCHAR(40),state VARCHAR(16),last_error VARCHAR(120))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_rules") })
		exec(t, db, `INSERT INTO watch_events VALUES(1,'A','target-a',false),(2,'A','target-b',false),(3,'B','target-a',false)`)
		exec(t, db, `INSERT INTO watch_rules VALUES(1,'A','target-a','active',NULL),(2,'B','target-b','active',NULL)`)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		cfg := engine.Config{Refresh: time.Second, Policy: policy}
		api := setup(t, db, d, &cfg)
		bind := func(doc string) *engine.Engine {
			t.Helper()
			view, err := api.WithDocuments([]string{doc})
			if err != nil {
				t.Fatal(err)
			}
			return view
		}
		current := bind(`subscription Saved($id:String!){watchEvents(where:{watchId:{eq:$id}}){id watchId}}`)
		def := watch.Definition{Operation: "Saved", Variables: map[string]any{"id": "target-a", "ids": []any{"target-b"}}}
		const name = "summary"
		graph, err := watch.Validate(ctx, current, "watchEvents", "watchId", map[string]watch.Definition{name: def})
		if err != nil || !reflect.DeepEqual(graph[name], []string{"target-a"}) {
			t.Fatal(graph, err)
		}
		sub, cancel := context.WithCancel(ctx)
		defer cancel()
		once := def
		var captures watchVariable
		once.Variables = map[string]any{"id": &captures}
		stream, err := once.Resume(sub, current, name, "watchEvents", "watchId", graph[name])
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"watchEvents":[{"id":"1","watchId":"target-a"}]}`)
		cancel()
		frame(t, stream, "")
		if captures != 1 {
			t.Fatal(captures)
		}
		if stream, err := def.Resume(ctx, current, name, "watchEvents", "watchId", nil); err != watch.ErrChanged || stream != nil {
			t.Fatal(err)
		}
		for _, tt := range []struct{ doc, want string }{
			{`subscription Saved($id:String!){watchEvents(where:{or:[{watchId:{eq:$id}},{seen:{eq:false}}]}){id}}`, "event source cannot appear inside OR or NOT"},
			{`subscription Saved($ids:[String!]!){watchEvents(where:{watchId:{in:$ids}}){id}}`, watch.ErrChanged.Error()},
		} {
			exec(t, db, "UPDATE watch_rules SET state='active',last_error=NULL WHERE id=1")
			stream, err := def.Resume(ctx, bind(tt.doc), name, "watchEvents", "watchId", graph[name])
			if stream != nil || err == nil || err.Error() != tt.want {
				t.Fatal(stream, err)
			}
			// The host owns the lifecycle and records the refusal through GraphQL.
			data := success(t, api.Execute(ctx, `mutation Pause($reason:String!){watchRules(id:1,update:{state:"paused",lastError:$reason}){id state lastError}}`, "", map[string]any{"reason": err.Error()}))
			if !reflect.DeepEqual(data["watchRules"], []any{map[string]any{"id": "1", "state": "paused", "lastError": tt.want}}) {
				t.Fatal(data)
			}
			var count int
			if err := db.QueryRow("SELECT count(*) FROM watch_rules WHERE (id=1 AND state='paused' AND last_error="+d.Bind(1)+") OR (id=2 AND state='active' AND last_error IS NULL)", tt.want).Scan(&count); err != nil || count != 2 {
				t.Fatal(count, err)
			}
		}
	})
}

// GraphJin serv/watches_test.go:500,2987. Owner columns are scope inputs
// only. A strict single-target update never discloses another owner's row.
func TestWatchOwner(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		for _, table := range []string{"watch_rules", "watch_events"} {
			exec(t, db, "CREATE TABLE "+table+"(id VARCHAR(30) PRIMARY KEY,owner_ref VARCHAR(20) NOT NULL,owner_role VARCHAR(20),owner_id INTEGER,seen BOOLEAN NOT NULL)")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table) })
			exec(t, db, "INSERT INTO "+table+" VALUES ('event-1','one','analyst',1,false),('event-2','two','analyst',2,false)")
		}
		cfg := engine.Config{Refresh: time.Second, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			owner, _ := ctx.Value(identity{}).(string)
			return engine.Grant{Tenant: owner}, nil
		}}
		for _, table := range []string{"watch_rules", "watch_events"} {
			cfg.Resources = append(cfg.Resources, engine.Resource{Table: table, Tenant: "owner_ref", Fields: []string{"id", "seen"}, Writable: []string{"seen"}, Operations: []string{"list", "get", "update"}})
		}
		api := setup(t, db, d, &cfg)
		owner := context.WithValue(t.Context(), identity{}, "one")
		stranger := context.WithValue(t.Context(), identity{}, "two")
		for _, name := range []string{"watchRules", "watchEvents"} {
			doc := "{" + name + "{id seen}}"
			denied := api.Execute(t.Context(), doc, "", nil)
			if len(denied.Errors) != 1 || denied.Errors[0].Message != "access denied" {
				t.Fatal(denied)
			}
			for _, field := range []string{"ownerRef", "ownerRole", "ownerId"} {
				res := api.Execute(owner, "{"+name+"{"+field+"}}", "", nil)
				if res.Data != nil || len(res.Errors) != 1 {
					t.Fatal(field, res)
				}
			}
			for ctx, id := range map[context.Context]string{owner: "event-1", stranger: "event-2"} {
				got := success(t, api.Execute(ctx, doc, "", nil))
				if !reflect.DeepEqual(got[name], []any{map[string]any{"id": id, "seen": false}}) {
					t.Fatal(got)
				}
			}
		}
		const mark = `mutation Seen($id:ID!){watchEvents(where:{id:{eq:$id}},expectedCount:1,update:{seen:true}){id seen}}`
		for _, tc := range []struct {
			ctx context.Context
			id  string
		}{{owner, "event-x"}, {stranger, "event-1"}} {
			res := api.Execute(tc.ctx, mark, "", map[string]any{"id": tc.id})
			if len(res.Errors) != 1 || res.Errors[0].Message != "change target unavailable" || res.Data != nil {
				t.Fatal(res)
			}
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM watch_events WHERE seen=false").Scan(&n); err != nil || n != 2 {
				t.Fatal(n, err)
			}
		}
		got := success(t, api.Execute(owner, mark, "", map[string]any{"id": "event-1"}))
		if !reflect.DeepEqual(got["watchEvents"], []any{map[string]any{"id": "event-1", "seen": true}}) {
			t.Fatal(got)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM watch_events WHERE (owner_ref='one' AND seen=true) OR (owner_ref='two' AND seen=false)").Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}
