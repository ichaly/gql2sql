package gql2sql_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

func TestCursorReplicas(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE cursor_items(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), title VARCHAR(80))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE cursor_items") })
		exec(t, db, "INSERT INTO cursor_items VALUES(1,'A','private-sort-value'),(2,'A','second'),(3,'B','secret')")
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		cfg := engine.Config{Policy: policy, Refresh: 10 * time.Millisecond, CursorKey: []byte{}}
		if _, err := engine.New(ctx, db, d, cfg); err == nil {
			t.Fatal("accepted empty key")
		}
		cfg.CursorKey = make([]byte, 64)
		rand.Read(cfg.CursorKey)
		a, b := setup(t, db, d, &cfg), setup(t, db, d, &cfg)
		rand.Read(cfg.CursorKey)
		rotated := setup(t, db, d, &cfg)
		cfg.CursorKey = nil
		local := setup(t, db, d, &cfg)
		const page = `{cursorItems(limit:1,orderBy:{title:asc}){cursor}}`
		const next = `query($pos:ID!){cursorItems(limit:1,after:$pos,orderBy:{title:asc}){id}}`
		extract := func(data map[string]any) string {
			return data["cursorItems"].([]any)[0].(map[string]any)["cursor"].(string)
		}
		const listed = `query($pos:ID){cursorItems(limit:1,after:$pos,orderBy:{idList:[3,2]}){id cursor}}`
		first := success(t, a.Execute(ctx, listed, "", nil))
		vars := map[string]any{"pos": extract(first)}
		second := success(t, b.Execute(ctx, listed, "", vars))
		if first["cursorItems"].([]any)[0].(map[string]any)["id"] != "2" || second["cursorItems"].([]any)[0].(map[string]any)["id"] != "1" {
			t.Fatalf("list order: %v %v", first, second)
		}
		previous := strings.Replace(listed, "after:", "before:", 1)
		back := success(t, a.Execute(ctx, previous, "", map[string]any{"pos": extract(second)}))
		if extract(back) != extract(first) {
			t.Fatal("reverse list did not restore original cursor")
		}
		if len(b.Execute(ctx, strings.Replace(listed, "3,2", "2,3", 1), "", vars).Errors) == 0 {
			t.Fatal("cursor accepted changed list")
		}
		token := extract(success(t, a.Execute(ctx, page, "", nil)))
		if token != extract(success(t, b.Execute(ctx, page, "", nil))) {
			t.Fatal("replicas differ")
		}
		prefix, data, ok := strings.Cut(token, ".")
		raw, err := base64.RawURLEncoding.DecodeString(data)
		if !ok || err != nil || len(raw) < 16 || bytes.Contains(raw, []byte("private-sort-value")) {
			t.Fatal("invalid encrypted payload")
		}
		raw[len(raw)-1] ^= 1
		counter := &counting{Runner: db}
		for _, tc := range []struct {
			e   *engine.Engine
			pos string
		}{
			{rotated, token}, {local, token}, {b, prefix + "." + base64.RawURLEncoding.EncodeToString(raw)}, {b, token + "\n"}, {b, prefix + "."}, {b, extract(success(t, local.Execute(ctx, page, "", nil)))},
		} {
			r := tc.e.ExecuteOn(ctx, counter, next, "", map[string]any{"pos": tc.pos})
			if len(r.Errors) == 0 || counter.queries.Load() != 0 {
				t.Fatal("invalid cursor reached SQL")
			}
		}
		got := success(t, b.ExecuteOn(ctx, counter, next, "", map[string]any{"pos": token}))
		if got["cursorItems"].([]any)[0].(map[string]any)["id"] != "2" || counter.queries.Load() != 1 {
			t.Fatal("replica failed to continue page")
		}
		stream, err := b.Subscribe(ctx, "subscription "+page, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		read := func() string {
			select {
			case r := <-stream:
				return extract(success(t, r))
			case <-time.After(3 * time.Second):
				t.Fatal("no snapshot")
				return ""
			}
		}
		if read() != token {
			t.Fatal("initial snapshot differed")
		}
		select {
		case <-stream:
			t.Fatal("unchanged page emitted again")
		case <-time.After(60 * time.Millisecond):
		}
		exec(t, db, "UPDATE cursor_items SET title='alpha' WHERE id=2")
		if read() == token {
			t.Fatal("stale cursor after reordering")
		}
	})
}

func TestFollowSubscription(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE feed_rows(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),body VARCHAR(30))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE feed_rows") })
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		cfg := engine.Config{Policy: policy, Refresh: 10 * time.Millisecond}
		e := setup(t, db, d, &cfg)
		if len(e.Execute(ctx, `{feedRows(follow:true){id}}`, "", nil).Errors) == 0 {
			t.Fatal("follow on query")
		}
		for _, body := range []string{"feedRows(follow:true,before:2){id}", "feedRows(follow:true,offset:1){id}", "feedRows(follow:true,limit:0){id}", "feedRows(follow:true){countRows}"} {
			stream, err := e.Subscribe(ctx, "subscription{"+body+"}", "", nil)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case r := <-stream:
				if r == nil || len(r.Errors) == 0 {
					t.Fatal("accepted", body)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timeout", body)
			}
		}
		const doc = `subscription Feed($last:ID){batch:feedRows(follow:true,limit:2,after:$last){body}}`
		vars := map[string]any{"last": "1"}
		stream, err := e.Subscribe(ctx, doc, "", vars)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"batch":[]}`)
		exec(t, db, `INSERT INTO feed_rows VALUES (1,'A','past'),(2,'A','same'),(3,'B','other'),(4,'A','same'),(5,'A','same'),(6,'A','same'),(7,'A','last')`)
		for range 2 {
			frame(t, stream, `{"batch":[{"body":"same"},{"body":"same"}]}`)
		}
		frame(t, stream, `{"batch":[{"body":"last"}]}`)
		exec(t, db, "UPDATE feed_rows SET body='old changed' WHERE id=7")
		select {
		case <-stream:
			t.Fatal("advanced page repeated")
		case <-time.After(50 * time.Millisecond):
		}
		exec(t, db, "INSERT INTO feed_rows VALUES (8,'A','more')")
		frame(t, stream, `{"batch":[{"body":"more"}]}`)
		prior, err := e.Subscribe(ctx, `subscription{feedRows(before:7,limit:2){id}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, prior, `{"feedRows":[{"id":"5"},{"id":"6"}]}`)
		exec(t, db, "DELETE FROM feed_rows WHERE id=5")
		frame(t, prior, `{"feedRows":[{"id":"4"},{"id":"6"}]}`)
		cancel()
		frame(t, stream, "")
		frame(t, prior, "")
		if vars["last"] != "1" {
			t.Fatal("caller variables mutated")
		}
	})
}

func TestNestedCursors(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE shelves(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE shelves") })
		exec(t, db, "CREATE TABLE books(id INTEGER PRIMARY KEY, tenant_id VARCHAR(8), shelf_id INTEGER, priority SMALLINT, FOREIGN KEY(shelf_id) REFERENCES shelves(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE books") })
		exec(t, db, "INSERT INTO shelves VALUES(1,'A'),(2,'A'),(3,'A'),(4,'B')")
		exec(t, db, "INSERT INTO books VALUES(1,'A',1,3),(2,'A',1,3),(3,'B',1,2),(4,'A',1,NULL),(5,'A',2,5),(6,'A',2,2),(7,'A',2,1)")
		ctx := context.WithValue(t.Context(), identity{}, "A")
		e := setup(t, db, d, &engine.Config{Policy: policy})
		counter := &counting{Runner: db}
		const query = `query Page($s:ID,$b:ID){shelves(after:$s,limit:2){id cursor items:books(after:$b,limit:1,orderBy:{priority:descNullsLast}){id cursor}}}`
		read := func(s, b any) []any {
			t.Helper()
			n := counter.queries.Load()
			rows := success(t, e.ExecuteOn(ctx, counter, query, "", map[string]any{"s": s, "b": b}))["shelves"].([]any)
			if len(rows) != 2 || counter.queries.Load() != n+1 {
				t.Fatalf("unexpected page size %d or query count %d", len(rows), counter.queries.Load()-n)
			}
			return rows
		}
		check := func(row any, parent, book string) any {
			t.Helper()
			shelf := row.(map[string]any)
			items := shelf["items"].([]any)
			if shelf["id"] != parent {
				t.Fatal(shelf)
			}
			if book == "" && len(items) == 0 {
				return nil
			}
			if len(items) != 1 || items[0].(map[string]any)["id"] != book {
				t.Fatal(items)
			}
			return items[0].(map[string]any)["cursor"]
		}
		first := read(nil, nil)
		s := first[0].(map[string]any)["cursor"]
		b := check(first[0], "1", "1")
		check(first[1], "2", "5")
		next := read(nil, b)
		second := check(next[0], "1", "2")
		check(next[1], "2", "6")
		last := check(read(nil, second)[0], "1", "4")
		both := read(s, b)
		var expected string
		if err := db.QueryRow("SELECT id FROM books WHERE tenant_id='A' AND shelf_id=2 AND (priority<3 OR (priority=3 AND id>1) OR priority IS NULL) ORDER BY priority IS NULL,priority DESC,id LIMIT 1").Scan(&expected); err != nil {
			t.Fatal(err)
		}
		check(both[0], "2", expected)
		check(both[1], "3", "")
		// One shared boundary applies independently inside each parent.
		const previous = `query($s:ID!,$b:ID!){shelves(before:$s,limit:2){id items:books(before:$b,limit:2,orderBy:{priority:descNullsLast}){id}}}`
		n := counter.queries.Load()
		got := success(t, e.ExecuteOn(ctx, counter, previous, "", map[string]any{"s": both[1].(map[string]any)["cursor"], "b": last}))
		raw, _ := json.Marshal(got)
		if string(raw) != `{"shelves":[{"id":"1","items":[{"id":"1"},{"id":"2"}]},{"id":"2","items":[{"id":"6"},{"id":"7"}]}]}` || counter.queries.Load() != n+1 {
			t.Fatal(string(raw))
		}
		n = counter.queries.Load()
		for _, bad := range []struct {
			ctx context.Context
			q   string
		}{
			{ctx, `query($b:ID){books(after:$b,orderBy:{priority:descNullsLast}){id}}`},
			{ctx, `query($b:ID){shelves{books(after:$b,orderBy:{priority:asc}){id}}}`},
			{ctx, `query($b:ID){shelves{books(after:$b,orderBy:{priority:descNullsLast},where:{priority:{gt:0}}){id}}}`},
			{context.WithValue(ctx, identity{}, "B"), query},
			{ctx, `{books{shelf{cursor}}}`},
			{ctx, `{books(before:4,after:1){id}}`},
			{ctx, `{books(before:4,offset:1){id}}`},
			{ctx, `{books(before:4,orderBy:{priority:desc}){id}}`},
			{ctx, `query($b:ID){books(before:$b,orderBy:{priority:descNullsLast}){id}}`},
			{context.WithValue(ctx, identity{}, "B"), strings.ReplaceAll(query, "after:", "before:")},
		} {
			if len(e.ExecuteOn(bad.ctx, counter, bad.q, "", map[string]any{"b": b}).Errors) == 0 || counter.queries.Load() != n {
				t.Fatal("invalid cursor reached SQL", bad.q)
			}
		}
	})
}

func BenchmarkNestedCursor(b *testing.B) {
	e, c, ctx := manyFixture(b)
	first := success(b, e.ExecuteOn(ctx, c, `{users(limit:1){roles(limit:2){cursor}}}`, "", nil))
	roles := first["users"].([]any)[0].(map[string]any)["roles"].([]any)
	for _, tc := range []struct {
		name, boundary, want string
		value                any
	}{
		{"Key", "after", "2", "1"},
		{"Cursor", "after", "2", roles[0].(map[string]any)["cursor"]},
		{"Previous", "before", "1", roles[1].(map[string]any)["cursor"]},
	} {
		b.Run(tc.name, func(b *testing.B) {
			doc := `query($pos:ID!){users(limit:100){roles(` + tc.boundary + `:$pos,limit:1){id}}}`
			args := map[string]any{"pos": tc.value}
			read := func() []any { return success(b, e.ExecuteOn(ctx, c, doc, "", args))["users"].([]any) }
			rows := read()
			if len(rows) != 100 {
				b.Fatal(len(rows))
			}
			bound := "r.id > 1"
			if tc.boundary == "before" {
				bound = "r.id < 2"
			}
			var parents int
			const joined = "SELECT count(DISTINCT u.id) FROM users u JOIN user_roles ur ON ur.user_id=u.id JOIN roles r ON r.id=ur.role_id WHERE "
			if err := c.Runner.(*sql.DB).QueryRow(joined+bound+" AND r.id=?", tc.want).Scan(&parents); err != nil || parents != len(rows) {
				b.Fatal(err, parents)
			}
			for _, v := range rows {
				roles := v.(map[string]any)["roles"].([]any)
				if len(roles) != 1 || roles[0].(map[string]any)["id"] != tc.want {
					b.Fatal(roles)
				}
			}
			c.queries.Store(0)
			b.ReportAllocs()
			for b.Loop() {
				read()
			}
			if int(c.queries.Load()) != b.N {
				b.Fatalf("%d statements for %d pages", c.queries.Load(), b.N)
			}
			b.ReportMetric(float64(c.queries.Load())/float64(b.N), "SQL/op")
		})
	}
}

func TestCancelDuringSnapshot(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE cancel_rows(id INTEGER PRIMARY KEY)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE cancel_rows") })
		started := make(chan struct{}, 1)
		e := setup(t, db, d, &engine.Config{Policy: policy, Refresh: time.Second, Authenticate: func(ctx context.Context, _ engine.Runner) (context.Context, error) {
			started <- struct{}{}
			<-ctx.Done()
			return nil, ctx.Err()
		}})
		const doc = "subscription{cancelRows{id}}"
		view, err := e.WithDocuments([]string{doc})
		if err != nil {
			t.Fatal(err)
		}
		for i := range 13 {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			source := e
			if i == 12 {
				source = view
			}
			stream, err := source.Subscribe(ctx, doc, "", nil)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			select {
			case <-started:
				if i == 12 {
					e.Retire()
					e.Retire()
				} else {
					cancel()
				}
			case <-ctx.Done():
				cancel()
				t.Fatal("snapshot not started")
			}
			frame(t, stream, "")
			if i == 12 && ctx.Err() != nil {
				t.Fatal("snapshot not retired before caller timeout")
			}
			cancel()
		}
	})
}

func TestColumnListOrder(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE tickets(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),state VARCHAR(30),previous_state VARCHAR(30))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE tickets") })
		exec(t, db, `INSERT INTO tickets VALUES(1,'A','done','draft'),(2,'A','draft',NULL),(3,'A','review','draft'),(4,'A',NULL,'review'),(5,'A','review','review'),(6,'B','review','draft')`)
		type denied struct{}
		cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			switch ctx.Value(denied{}) {
			case "filter":
				if slices.Contains(a.Filters, "state") {
					return engine.Grant{}, engine.ErrFieldDenied
				}
			case "read":
				if slices.Contains(a.Reads, "state") {
					return engine.Grant{}, engine.ErrFieldDenied
				}
			}
			return policy(ctx, a)
		}, Refresh: 20 * time.Millisecond}
		api := setup(t, db, d, &cfg)
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		const body = `{tickets(orderBy:[{stateList:$states},{id:desc}]){id}}`
		const query = `query($states:[String!]!)` + body
		vars := map[string]any{"states": []any{"review", "draft", "review"}}
		trace := &recordQuery{Runner: db}
		got, _ := json.Marshal(success(t, api.ExecuteOn(ctx, trace, query, "", vars))["tickets"])
		expected := orderedKeys(t, db, `SELECT id FROM tickets WHERE tenant_id='A' ORDER BY CASE state WHEN 'review' THEN 1 WHEN 'draft' THEN 2 ELSE 3 END,id DESC`)
		if !bytes.Equal(got, expected) || strings.Contains(trace.query, "review") {
			t.Fatal(string(got), string(expected), trace.query)
		}
		counter := &counting{Runner: db}
		const page = `query($states:[String!]!,$after:ID){tickets(orderBy:{stateList:$states},after:$after,limit:1){id cursor}}`
		first := success(t, api.ExecuteOn(ctx, counter, page, "", vars))["tickets"].([]any)[0].(map[string]any)
		next := map[string]any{"states": vars["states"], "after": first["cursor"]}
		second := success(t, api.ExecuteOn(ctx, counter, page, "", next))["tickets"].([]any)[0].(map[string]any)
		if first["id"] != "3" || second["id"] != "5" || counter.queries.Load() != 2 {
			t.Fatal(first, second)
		}
		reject := func(c context.Context, doc string, input map[string]any) {
			t.Helper()
			if len(api.ExecuteOn(c, counter, doc, "", input).Errors) == 0 || counter.queries.Load() != 2 {
				t.Fatal(doc)
			}
		}
		reject(ctx, strings.Replace(page, "stateList", "previousStateList", 1), next)
		reject(context.WithValue(ctx, denied{}, "filter"), query, vars)
		reject(context.WithValue(ctx, denied{}, "read"), page, vars)
		reject(ctx, `{tickets(orderBy:[{stateList:["draft"]},{idList:[1]}]){id}}`, nil)
		reject(ctx, `{tickets(orderBy:{stateList:["draft"]}){state countRows}}`, nil)
		stream, err := api.Subscribe(ctx, "subscription($states:[String!]!)"+body, "", vars)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"tickets":`+string(expected)+`}`)
		exec(t, db, "UPDATE tickets SET state='done' WHERE id=5")
		frame(t, stream, `{"tickets":[{"id":"3"},{"id":"2"},{"id":"5"},{"id":"4"},{"id":"1"}]}`)
	})
}

func TestCursorDateOrder(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE dates(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),stamp TIMESTAMP)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE dates") })
		exec(t, db, `INSERT INTO dates VALUES(1,'A','2026-02-01 00:00:00'),(2,'A','2026-02-01 00:00:00'),(3,'A','2026-02-02 00:00:00')`)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		api := setup(t, db, d, &engine.Config{Discovery: &engine.Discovery{}, Policy: policy})
		const list = `dates(limit:1,orderBy:{stamp:asc},after:$a,before:$b){id stamp cursor}`
		const op = `query($a:ID,$b:ID){`
		read := func(extra string, a, b any, id string) map[string]any {
			t.Helper()
			got := success(t, api.Execute(ctx, op+list+extra+"}", "", map[string]any{"a": a, "b": b}))["dates"].([]any)
			if len(got) != 1 || got[0].(map[string]any)["id"] != id {
				t.Fatalf("expected id %s, got %d rows", id, len(got))
			}
			return got[0].(map[string]any)
		}
		first := read("", nil, nil, "1")
		second := read(" all:dates{countRows}", first["cursor"], nil, "2")
		if first["stamp"] != second["stamp"] {
			t.Fatal(first["stamp"], second["stamp"])
		}
		third := read("", second["cursor"], nil, "3")
		if read("", nil, third["cursor"], "2")["cursor"] != second["cursor"] {
			t.Fatal("cursor changed between direct and batched reads")
		}
	})
}

// serv/watches_test.go stores cursor variables between deliveries. Here the
// host owns the checkpoint and follow streams expose the cursor on each row.
func TestFollowCheckpoint(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE watch_events(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8),watch_id VARCHAR(16),created_at VARCHAR(24))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_events") })
		exec(t, db, "CREATE TABLE watch_delivery(event_id INTEGER PRIMARY KEY,variables TEXT NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_delivery") })
		exec(t, db, "INSERT INTO watch_events VALUES(1,'A','target','2026-01-01T00:00:00Z'),(2,'A','other','2026-01-01T00:00:00Z'),(3,'B','target','2026-01-01T00:00:00Z')")
		cfg := engine.Config{Policy: policy, Refresh: 10 * time.Millisecond, CursorKey: make([]byte, 64), Resources: []engine.Resource{{Table: "watch_events", Tenant: "tenant_id", Fields: []string{"id", "watch_id", "created_at"}}}}
		rand.Read(cfg.CursorKey)
		const doc = `subscription Watch($watch:String!,$pos:ID){watchEvents(follow:true,limit:1,after:$pos,where:{watchId:{eq:$watch}},orderBy:{createdAt:asc}){id watchId createdAt cursor}}`
		vars := map[string]any{"watch": "target", "pos": nil}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		for i := range 3 {
			if i == 1 {
				exec(t, db, "INSERT INTO watch_events VALUES(4,'A','target','2026-01-01T00:00:00Z'),(5,'A','target','2026-01-01T00:01:00Z')")
			}
			if i > 0 {
				var saved string
				if err := db.QueryRow("SELECT variables FROM watch_delivery ORDER BY event_id DESC LIMIT 1").Scan(&saved); err != nil {
					t.Fatal(err)
				}
				vars = nil
				if err := json.Unmarshal([]byte(saved), &vars); err != nil || vars["watch"] != "target" || vars["pos"] == nil {
					t.Fatal("invalid checkpoint", err)
				}
			}
			api := setup(t, db, d, &cfg)
			sub, stop := context.WithTimeout(ctx, 3*time.Second)
			stream, err := api.Subscribe(sub, doc, "", vars)
			if err != nil {
				stop()
				t.Fatal(err)
			}
			result := <-stream
			stop()
			if result == nil {
				t.Fatal("missing event", i)
			}
			rows := success(t, result)["watchEvents"].([]any)
			if len(rows) != 1 {
				t.Fatal("unexpected page", i, rows)
			}
			var id, watch, created string
			if err := db.QueryRow("SELECT id,watch_id,created_at FROM watch_events WHERE tenant_id='A' AND watch_id='target' ORDER BY created_at,id LIMIT 1 OFFSET "+d.Bind(1), i).Scan(&id, &watch, &created); err != nil {
				t.Fatal(err)
			}
			row := rows[0].(map[string]any)
			pos, _ := row["cursor"].(string)
			if len(row) != 4 || row["id"] != id || row["watchId"] != watch || row["createdAt"] != created || pos == "" || pos == vars["pos"] {
				t.Fatalf("page %d: %#v, expected %s %s %s", i, row, id, watch, created)
			}
			vars["pos"] = pos
			raw, err := json.Marshal(vars)
			if err != nil {
				t.Fatal(err)
			}
			insert := "INSERT INTO watch_delivery(event_id,variables) VALUES " + catalog.BindRows(d, 1, 2, 0)
			if _, err := db.Exec(insert, id, string(raw)); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec(insert, id, string(raw)); err == nil {
				t.Fatal("duplicate delivery")
			}
		}
		var count int
		if err := db.QueryRow("SELECT count(*) FROM watch_delivery").Scan(&count); err != nil || count != 3 {
			t.Fatal(count, err)
		}
	})
}

func TestRawCursorType(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE raw_numbers(id BIGINT PRIMARY KEY)")
		defer exec(t, db, "DROP TABLE raw_numbers")
		exec(t, db, "CREATE TABLE raw_names(id VARCHAR(16) PRIMARY KEY)")
		defer exec(t, db, "DROP TABLE raw_names")
		exec(t, db, "INSERT INTO raw_numbers VALUES(-2),(0),(9007199254740993)")
		exec(t, db, "INSERT INTO raw_names VALUES('a'),('b')")
		api := setup(t, db, d, &engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		count := &counting{Runner: db}
		for _, arg := range []string{"after", "before"} {
			q := "query($p:ID!){rawNumbers(" + arg + ":$p){id}}"
			for _, p := range []string{"a", "", "-", "+-1", "1.2", "1e2", "-9223372036854775809", "18446744073709551616"} {
				r := api.ExecuteOn(t.Context(), count, q, "", map[string]any{"p": p})
				if len(r.Errors) != 1 || r.Errors[0].Message != "invalid or out-of-scope cursor" || r.Data != nil || count.queries.Load() != 0 {
					t.Fatal(arg, p, r.Errors, count.queries.Load())
				}
			}
		}
		q := `{a:rawNumbers(after:"-2",limit:1){id} b:rawNumbers(before:"9007199254740993",limit:1){id} c:rawNames(after:"a"){id}}`
		got, err := json.Marshal(success(t, api.Execute(t.Context(), q, "", nil)))
		if err != nil || string(got) != `{"a":[{"id":"0"}],"b":[{"id":"0"}],"c":[{"id":"b"}]}` {
			t.Fatal(string(got), err)
		}
	})
}
