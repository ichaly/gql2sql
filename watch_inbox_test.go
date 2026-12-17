package gql2sql_test

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/change"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

func inboxFixture(t *testing.T, db *sql.DB, d catalog.Dialect) *watch.Inbox {
	t.Helper()
	exec(t, db, `CREATE TABLE watch_rules(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40) NOT NULL,fence VARCHAR(40) NOT NULL,
 revision BIGINT NOT NULL DEFAULT 0,state VARCHAR(12) NOT NULL DEFAULT 'active',
 data_hash VARCHAR(64) NOT NULL DEFAULT '',cursor_value TEXT NOT NULL,last_error VARCHAR(160),last_data_at BIGINT NOT NULL DEFAULT 0,absence_at BIGINT NOT NULL DEFAULT 0,absence_count BIGINT NOT NULL DEFAULT 0,failure_count INT4 NOT NULL DEFAULT 0,retry_at BIGINT,
 updated_at BIGINT NOT NULL DEFAULT 0,expires_at BIGINT,action_hash VARCHAR(64) NOT NULL DEFAULT '',flow_hash VARCHAR(64) NOT NULL DEFAULT '',approved_flow_hash VARCHAR(64),rejected_flow_hash VARCHAR(64),flow_preview TEXT,approved_hash VARCHAR(64),rejected_hash VARCHAR(64))`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE watch_rules") })
	exec(t, db, `CREATE TABLE watch_events(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(40) NOT NULL,watch_id VARCHAR(40) NOT NULL,
 revision BIGINT NOT NULL,data_hash VARCHAR(64) NOT NULL,data_json TEXT NOT NULL,data_truncated BOOLEAN NOT NULL,
 action_hash VARCHAR(64) NOT NULL DEFAULT '',delivery_status VARCHAR(20) NOT NULL DEFAULT 'pending',
 retry_at BIGINT DEFAULT 0,delivery_attempts INT4 NOT NULL DEFAULT 0,receipt_json TEXT,completed_at BIGINT,seen BOOLEAN NOT NULL DEFAULT FALSE,
 created_at BIGINT NOT NULL,digest_at BIGINT,window_ms BIGINT,severity VARCHAR(8),summary TEXT,is_digest BOOLEAN NOT NULL DEFAULT FALSE,is_absence BOOLEAN NOT NULL DEFAULT FALSE,
 UNIQUE(owner_ref,watch_id,revision,is_digest))`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE watch_events") })
	exec(t, db, "CREATE INDEX preview_history ON watch_events(owner_ref,watch_id,is_digest,is_absence,data_truncated,created_at,revision)")
	exec(t, db, "CREATE INDEX digest_due ON watch_events(digest_at,id)")
	exec(t, db, "CREATE INDEX digest_members ON watch_events(owner_ref,watch_id,delivery_status,window_ms,action_hash,created_at,revision)")
	exec(t, db, "CREATE INDEX watch_due ON watch_events(retry_at,id)")
	exec(t, db, `INSERT INTO watch_rules(id,owner_ref,fence,cursor_value,last_error) VALUES('orders','A','v1','','retry'),('other','B','v2','','retry')`)
	box, err := watch.NewInbox(db, d, "watch_rules", "watch_events", 128)
	if err != nil {
		t.Fatal(err)
	}
	return box
}

// GraphJin serv/watches_test.go:542-766,1224-1304,2129-2174.
func TestWatchInbox(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		exec(t, db, "CREATE TABLE watch_orders(id INTEGER PRIMARY KEY,owner_ref VARCHAR(40),status VARCHAR(50))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_orders") })
		exec(t, db, "INSERT INTO watch_orders VALUES(1,'A','new'),(2,'B','other'),(3,'A','paid')")
		type row = map[string]any
		cfg := engine.Config{Policy: policy, Refresh: time.Second, Resources: []engine.Resource{
			{Table: "watch_orders", Tenant: "owner_ref", Fields: []string{"id", "status"}},
			{Table: "watch_events", Tenant: "owner_ref", Fields: []string{"id", "watch_id", "revision", "seen", "data_hash", "data_json", "data_truncated", "delivery_status"}, Operations: []string{"get", "list", "count", "update"}, Writable: []string{"seen"}},
		}}
		api := setup(t, db, d, &cfg)
		load := func() watch.Position {
			t.Helper()
			pos, err := box.Load(ctx, "A", "orders", "v1")
			if err != nil {
				t.Fatal(err)
			}
			return pos
		}
		for _, bad := range [][3]string{{"B", "orders", "v1"}, {"A", "other", "v2"}, {"A", "orders", "v2"}, {"a", "orders", "v1"}} {
			if _, err := box.Load(ctx, bad[0], bad[1], bad[2]); err != watch.ErrStale {
				t.Fatal(bad, err)
			}
		}
		const doc = `subscription Orders($cursor:ID){watchOrders(follow:true,limit:1,after:$cursor){id status cursor}}`
		next := func(p watch.Position, wantID, status string) (*gql.Result, string) {
			t.Helper()
			var cursor any
			if p.Cursor() != "" {
				cursor = p.Cursor()
			}
			sub, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			stream, err := api.Subscribe(sub, doc, "", row{"cursor": cursor})
			if err != nil {
				t.Fatal(err)
			}
			result := <-stream
			if result == nil {
				t.Fatal("no frame")
			}
			rows := success(t, result)["watchOrders"].([]any)
			if len(rows) != 1 {
				t.Fatal(rows)
			}
			item := rows[0].(row)
			pos := item["cursor"].(string)
			if len(item) != 3 || pos == "" || item["id"] != wantID || item["status"] != status {
				t.Fatal(item)
			}
			return result, pos
		}
		check := func(n int, token string) {
			t.Helper()
			var rev, events int
			var cursor string
			var reason sql.NullString
			if err := db.QueryRow("SELECT revision,cursor_value,last_error,(SELECT COUNT(*) FROM watch_events) FROM watch_rules WHERE id='orders'").Scan(&rev, &cursor, &reason, &events); err != nil || rev != n || events != n || cursor != token || reason.Valid {
				t.Fatal(rev, cursor, events, reason, err)
			}
		}
		p := load()
		r, token := next(p, "1", "new")
		// Competing workers hold the same position. Exactly one advances it.
		outcomes := make(chan error, 2)
		for range 2 {
			go func() {
				_, ok, err := p.Record(ctx, r, watch.Frame{Cursor: token})
				if ok != (err == nil) {
					err = fmt.Errorf("inserted=%v: %v", ok, err)
				}
				outcomes <- err
			}()
		}
		a, b := <-outcomes, <-outcomes
		if !(a == nil && b == watch.ErrStale || b == nil && a == watch.ErrStale) {
			t.Fatal(a, b)
		}
		check(1, token)
		p = load()
		if _, ok, err := p.Record(ctx, r, watch.Frame{Cursor: token}); err != nil || ok {
			t.Fatal(ok, err)
		}
		check(1, token)
		const unread = `{watchEvents(where:{seen:{eq:false}}){countRows}}`
		for user, want := range map[string]string{"A": "1", "B": "0"} {
			got := success(t, api.Execute(context.WithValue(ctx, identity{}, user), unread, "", nil))
			if !reflect.DeepEqual(got["watchEvents"], []any{row{"countRows": want}}) {
				t.Fatal(got)
			}
		}
		updated := success(t, api.Execute(ctx, `mutation{watchEvents(where:{seen:{eq:false}},expectedCount:1,update:{seen:true}){seen}}`, "", nil))
		if !reflect.DeepEqual(updated["watchEvents"], []any{row{"seen": true}}) {
			t.Fatal(updated)
		}
		if got := success(t, api.Execute(ctx, unread, "", nil)); !reflect.DeepEqual(got["watchEvents"], []any{row{"countRows": "0"}}) {
			t.Fatal(got)
		}
		second, last := next(p, "3", "paid")
		// Force insertion to fail after the update. Neither change may escape.
		exec(t, db, "INSERT INTO watch_events SELECT 'block',owner_ref,watch_id,2,data_hash,data_json,data_truncated,action_hash,delivery_status,retry_at,delivery_attempts,receipt_json,completed_at,seen,created_at,digest_at,window_ms,severity,summary,is_digest,is_absence FROM watch_events WHERE revision=1")
		if _, ok, err := p.Record(ctx, second, watch.Frame{Cursor: last}); err == nil || err == watch.ErrStale || ok {
			t.Fatal(ok, err)
		}
		exec(t, db, "DELETE FROM watch_events WHERE id='block'")
		check(1, token)
		p, ok, err := p.Record(ctx, second, watch.Frame{Cursor: last})
		if err != nil || !ok {
			t.Fatal(err)
		}
		check(2, last)
		for _, q := range []string{"state='paused'", "state='active',expires_at=1", "expires_at=NULL,fence='next'", "delete"} {
			if q == "delete" {
				exec(t, db, "DELETE FROM watch_rules WHERE id='orders'")
			} else {
				exec(t, db, "UPDATE watch_rules SET "+q+" WHERE id='orders'")
			}
			if _, ok, err := p.Record(ctx, r, watch.Frame{Cursor: token}); ok || err != watch.ErrStale {
				t.Fatal(q, err)
			}
			if _, err := box.Load(ctx, "A", "orders", "v1"); err != watch.ErrStale {
				t.Fatal(q, err)
			}
		}
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM watch_events").Scan(&count); err != nil || count != 2 {
			t.Fatal(count, err)
		}
		// A capped snapshot still hashes the entire payload, including the tail.
		p, err = box.Load(ctx, "B", "other", "v2")
		if err != nil {
			t.Fatal(err)
		}
		const small = `{"orders":[{"id":"1","status":"new"}]}`
		p, ok, err = p.Record(ctx, &gql.Result{Data: json.RawMessage(small)}, watch.Frame{})
		if err != nil || !ok {
			t.Fatal(err)
		}
		var body, digest string
		var capped bool
		if err = db.QueryRow("SELECT e.data_json,e.data_truncated,e.data_hash FROM watch_events e JOIN watch_rules r ON r.owner_ref=e.owner_ref AND r.id=e.watch_id AND r.revision=e.revision AND r.data_hash=e.data_hash WHERE r.id='other'").Scan(&body, &capped, &digest); err != nil || capped || body != small || digest != fmt.Sprintf("%x", sha256.Sum256([]byte(small))) {
			t.Fatal(body, capped, digest, err)
		}
		for i, end := range []string{"a", "b", "a"} {
			data := row{"orders": []any{row{"note": strings.Repeat("界🙂", 100) + end}}}
			raw, _ := json.Marshal(data)
			p, ok, err = p.Record(ctx, &gql.Result{Data: data}, watch.Frame{})
			if err != nil || !ok {
				t.Fatal(err)
			}
			var payload, hash, status string
			var truncated bool
			if err := db.QueryRow("SELECT data_json,data_hash,data_truncated,delivery_status FROM watch_events WHERE owner_ref='B' AND revision="+d.Bind(1), i+2).Scan(&payload, &hash, &truncated, &status); err != nil {
				t.Fatal(err)
			}
			var env struct {
				Truncated bool
				Prefix    string
			}
			if len(payload) > 128 || !truncated || status != "pending" || hash != fmt.Sprintf("%x", sha256.Sum256(raw)) || json.Unmarshal([]byte(payload), &env) != nil || !env.Truncated || env.Prefix == "" || !strings.HasPrefix(string(raw), env.Prefix) {
				t.Fatal(payload, hash, truncated, status)
			}
		}
	})
}

// GraphJin serv/watches_test.go:1857-1922.
func TestWatchCleanup(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := t.Context()
		exec(t, db, "UPDATE watch_rules SET expires_at=1")
		exec(t, db, `INSERT INTO watch_rules(id,owner_ref,fence,cursor_value,state,updated_at) VALUES
 ('old','A','old1','','paused',1),('new','A','new1','','paused',9999999999999),('live','A','l','','active',1)`)
		exec(t, db, `INSERT INTO watch_events(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at) VALUES
 ('orphan','A','gone',1,'x','{}',false,1),('fresh','A','gone',2,'y','{}',false,9999999999999),
 ('attached','A','old',1,'z','{}',false,1),('foreign','B','gone',1,'x','{}',false,1)`)
		preview := func(want watch.Selection) *watch.Cleanup {
			t.Helper()
			p, err := box.Preview(ctx, "A", watch.CleanupPolicy{InactiveBefore: time.Now().Add(-time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Candidates(); !reflect.DeepEqual(got, want) {
				t.Fatal(got, want)
			}
			return p
		}
		all := watch.Selection{Expire: []string{"orders"}, DeletePaused: []string{"old"}, DeleteEvents: []string{"orphan"}}
		p := preview(all)
		if err := p.Apply(ctx, "B", all); err != watch.ErrStale {
			t.Fatal(err)
		}
		forged := p.Candidates()
		forged.DeletePaused[0] = "new"
		if err := p.Apply(ctx, "A", forged); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_rules SET fence='old2' WHERE id='old'")
		if err := p.Apply(ctx, "A", all); err != watch.ErrStale {
			t.Fatal(err)
		}
		p = preview(all)
		exec(t, db, "INSERT INTO watch_rules(id,owner_ref,fence,cursor_value) VALUES('gone','A','v3','')")
		if err := p.Apply(ctx, "A", all); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, "DELETE FROM watch_rules WHERE id='gone'")
		p = preview(all)
		broad := watch.Selection{Expire: all.Expire, DeleteEvents: all.DeleteEvents}
		if err := p.Apply(ctx, "A", broad); err != nil {
			t.Fatal(err)
		}
		if err := p.Apply(ctx, "A", broad); err != watch.ErrStale {
			t.Fatal(err)
		}
		explicit := watch.Selection{DeletePaused: all.DeletePaused}
		if err := preview(explicit).Apply(ctx, "A", explicit); err != nil {
			t.Fatal(err)
		}
		preview(watch.Selection{DeleteEvents: []string{"attached"}})
		for query, want := range map[string][]string{
			"SELECT id,state FROM watch_rules ORDER BY id":      {"live active", "new paused", "orders expired", "other active"},
			"SELECT id,owner_ref FROM watch_events ORDER BY id": {"attached A", "foreign B", "fresh A"},
		} {
			rows, err := db.Query(query)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for rows.Next() {
				var a, b string
				if err := rows.Scan(&a, &b); err != nil {
					t.Fatal(err)
				}
				got = append(got, a+" "+b)
			}
			if rows.Err() != nil || !reflect.DeepEqual(got, want) {
				t.Fatal(rows.Err(), got, want)
			}
		}
	})
}

// GraphJin serv/watches_test.go:848-904. Empty is a valid snapshot.
func TestWatchInitial(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		api := setup(t, db, d, &engine.Config{Policy: policy, Refresh: time.Second, Resources: []engine.Resource{
			{Table: "watch_events", Tenant: "owner_ref", Fields: []string{"id", "watch_id"}},
		}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		for attempt := range 2 {
			p, err := box.Load(ctx, "A", "orders", "v1")
			if err != nil {
				t.Fatal(err)
			}
			sub, cancel := context.WithTimeout(ctx, 3*time.Second)
			stream, err := api.Subscribe(sub, `subscription{watchEvents(where:{watchId:{eq:"other"}}){id}}`, "", nil)
			if err != nil {
				cancel()
				t.Fatal(err)
			}
			frame := <-stream
			cancel()
			if frame == nil || !reflect.DeepEqual(success(t, frame), map[string]any{"watchEvents": []any{}}) {
				t.Fatal(frame)
			}
			failed := api.Execute(ctx, "{watchEvents{unknown}}", "", nil)
			if len(failed.Errors) != 1 {
				t.Fatal(failed)
			}
			failed.Data = frame.Data
			if _, ok, err := p.Record(ctx, failed, watch.Frame{}); ok || err == nil || err.Error() != "invalid watch result" {
				t.Fatal(ok, err)
			}
			_, ok, err := p.Record(ctx, frame, watch.Frame{})
			if err != nil || ok != (attempt == 0) {
				t.Fatal(ok, err)
			}
			var n int
			var payload, hash string
			if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM watch_events),data_json,data_hash FROM watch_events WHERE revision=1").Scan(&n, &payload, &hash); err != nil || n != 1 || payload != `{"watchEvents":[]}` || hash != fmt.Sprintf("%x", sha256.Sum256([]byte(payload))) {
				t.Fatal(n, payload, hash, err)
			}
		}
	})
}

const unusedSubscription = `managed:{eq:true},kind:{eq:"subscription"},not:{observers:{id:{isNull:false}}}`

func observerFixture(t *testing.T, db *sql.DB, d catalog.Dialect) *engine.Engine {
	t.Helper()
	if _, ok := d.(sqlite.Dialect); ok {
		exec(t, db, "PRAGMA foreign_keys=ON")
	}
	exec(t, db, `CREATE TABLE saved_docs(id INTEGER PRIMARY KEY, owner_ref VARCHAR(10) NOT NULL,name VARCHAR(50) NOT NULL,kind VARCHAR(20) NOT NULL,managed BOOLEAN NOT NULL)`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE saved_docs") })
	exec(t, db, `CREATE TABLE observers(id INTEGER PRIMARY KEY,owner_ref VARCHAR(10) NOT NULL,doc_id INTEGER NOT NULL, UNIQUE(id,owner_ref), FOREIGN KEY(doc_id) REFERENCES saved_docs(id))`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE observers") })
	exec(t, db, `CREATE TABLE observer_events(id INTEGER PRIMARY KEY, observer_id INTEGER NOT NULL,owner_ref VARCHAR(10) NOT NULL,FOREIGN KEY(observer_id,owner_ref) REFERENCES observers(id,owner_ref) ON DELETE CASCADE)`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE observer_events") })
	exec(t, db, `INSERT INTO saved_docs VALUES(1,'A','live_routes','subscription',true),(2,'A','stale_routes','subscription',true),(3,'A','user_subscription','subscription',false),(4,'A','plain_query','query',false),(5,'B','stale_routes','subscription',true),(6,'A','generated_query','query',true)`)
	exec(t, db, "INSERT INTO observers VALUES(1,'A',1)")
	return setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{
		{Table: "saved_docs", Tenant: "owner_ref", Fields: []string{"id", "name", "kind", "managed"}, Delete: true},
		{Table: "observers", Relations: map[string]string{"doc": "doc_id"}, Tenant: "owner_ref", Fields: []string{"id", "doc_id"}, Delete: true},
	}})
}

// GraphJin serv/watches_test.go:1070-1138. Keep the original user documents.
func TestWatchArtifacts(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		api := observerFixture(t, db, d)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const preview = `{savedDocs(where:{` + unusedSubscription + `}){id name}}`
		const remove = `mutation{savedDocs(where:{id:{eq:2},` + unusedSubscription + `},delete:true,expectedCount:1){id name}}`
		check := func(doc string, want []any) {
			t.Helper()
			got := success(t, api.Execute(ctx, doc, "", nil))
			if !reflect.DeepEqual(got["savedDocs"], want) {
				t.Fatal(got, want)
			}
		}
		target := []any{map[string]any{"id": "2", "name": "stale_routes"}}
		check(preview, target)
		exec(t, db, "INSERT INTO observers VALUES(2,'A',2)")
		if r := api.Execute(ctx, remove, "", nil); r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" {
			t.Fatal(r)
		}
		exec(t, db, "DELETE FROM observers WHERE id=2")
		check(preview, target)
		check(remove, target)
		check(preview, []any{})
		rows, err := db.Query("SELECT id,owner_ref,name FROM saved_docs ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var id int
			var owner, name string
			if err := rows.Scan(&id, &owner, &name); err != nil {
				t.Fatal(err)
			}
			got = append(got, fmt.Sprint(id, owner, "/", name))
		}
		if rows.Err() != nil || !reflect.DeepEqual(got, []string{"1A/live_routes", "3A/user_subscription", "4A/plain_query", "5B/stale_routes", "6A/generated_query"}) {
			t.Fatal(rows.Err(), got)
		}
	})
}

// GraphJin serv/watches_test.go:906-1069. Bind cleanup to the deleted row's
// document, including when two rules shared one generated subscription.
func TestWatchCascade(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		api := observerFixture(t, db, d)
		exec(t, db, "INSERT INTO observers VALUES(2,'A',1),(3,'A',3),(4,'B',5)")
		exec(t, db, "INSERT INTO observer_events VALUES(11,1,'A'),(12,1,'A'),(21,2,'A'),(31,3,'A'),(41,4,'B')")
		eventsResource := engine.Resource{Name: "ObserverEvent", Table: "observer_events", Tenant: "owner_ref", Fields: []string{"id"}}
		source := engine.Resource{Name: "Observer", Table: "observers", Tenant: "owner_ref"}
		clock, err := change.New(d.(change.Source), eventsResource, source)
		if err != nil {
			t.Fatal(err)
		}
		for _, deps := range [][]string{{"ObserverEvent"}, {"Observer", "Observer"}, {"missing"}} {
			if ddl, err := clock.Migration("ObserverEvent", deps...); err == nil || ddl != nil {
				t.Fatal(deps, err)
			}
		}
		ddl, err := clock.Migration("ObserverEvent", "Observer")
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range ddl {
			exec(t, db, q)
		}
		t.Cleanup(func() {
			for _, q := range ddl {
				if strings.HasPrefix(q, "CREATE FUNCTION ") {
					exec(t, db, "DROP FUNCTION "+strings.Fields(q)[2]+" CASCADE")
				}
			}
			exec(t, db, "DROP TABLE "+strings.Fields(ddl[0])[2])
		})
		peer := setup(t, db, d, &engine.Config{Resources: []engine.Resource{eventsResource}, Policy: policy, Revision: clock.Revision, Refresh: 15 * time.Millisecond})
		revision := func(owner string) string {
			t.Helper()
			v, err := clock.Revision(t.Context(), db, eventsResource.Name, owner)
			if err != nil || v == "" {
				t.Fatal(v, err)
			}
			return v
		}
		before, other := revision("A"), revision("B")

		const remove = `mutation Remove($rule:ID!,$doc:ID!){
 observers(where:{id:{eq:$rule},docId:{eq:$doc}},expectedCount:1,delete:true){id}
 savedDocs(where:{id:{eq:$doc},` + unusedSubscription + `},delete:true){id}
 }`
		const rollback = `mutation Rollback{
 observers(where:{id:{eq:1}},expectedCount:1,delete:true){id}
 savedDocs(where:{id:{eq:5}},expectedCount:1,delete:true){id}
 }`
		api, err = api.WithDocuments([]string{remove, rollback})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := peer.Subscribe(live, `subscription{observerEvents{countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"observerEvents":[{"countRows":"4"}]}`)
		verify := func(rules, events, docs []int) {
			t.Helper()
			expected := []any{}
			for _, id := range events {
				if id != 41 {
					expected = append(expected, map[string]any{"id": fmt.Sprint(id)})
				}
			}
			gotEvents := success(t, peer.Execute(ctx, `{observerEvents(orderBy:{id:asc}){id}}`, "", nil))
			if !reflect.DeepEqual(gotEvents["observerEvents"], expected) || revision("B") != other {
				t.Fatal(gotEvents, expected)
			}
			for table, want := range map[string][]int{"observers": rules, "observer_events": events, "saved_docs": docs} {
				rows, err := db.Query("SELECT id FROM " + table + " ORDER BY id")
				if err != nil {
					t.Fatal(err)
				}
				var got []int
				for rows.Next() {
					var id int
					if err := rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					got = append(got, id)
				}
				if rows.Err() != nil || !reflect.DeepEqual(got, want) {
					t.Fatal(table, rows.Err(), got, want)
				}
			}
		}
		type row = map[string]any
		verify([]int{1, 2, 3, 4}, []int{11, 12, 21, 31, 41}, []int{1, 2, 3, 4, 5, 6})
		for _, vars := range []row{nil, {"rule": "4", "doc": "5"}, {"rule": "1", "doc": "2"}} {
			doc := remove
			if vars == nil {
				doc = rollback
			}
			r := api.Execute(ctx, doc, "", vars)
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" {
				t.Fatal(r)
			}
			verify([]int{1, 2, 3, 4}, []int{11, 12, 21, 31, 41}, []int{1, 2, 3, 4, 5, 6})
		}
		if revision("A") != before {
			t.Fatal("rollback advanced revision")
		}
		drop := func(rule, doc string, removed []any) {
			t.Helper()
			got := success(t, api.Execute(ctx, remove, "", row{"rule": rule, "doc": doc}))
			if !reflect.DeepEqual(got, row{"observers": []any{row{"id": rule}}, "savedDocs": removed}) {
				t.Fatal(got)
			}
		}
		drop("1", "1", []any{})
		frame(t, stream, `{"observerEvents":[{"countRows":"2"}]}`)
		if revision("A") == before {
			t.Fatal("cascade did not advance revision")
		}
		verify([]int{2, 3, 4}, []int{21, 31, 41}, []int{1, 2, 3, 4, 5, 6})
		drop("2", "1", []any{row{"id": "1"}})
		frame(t, stream, `{"observerEvents":[{"countRows":"1"}]}`)
		verify([]int{3, 4}, []int{31, 41}, []int{2, 3, 4, 5, 6})
		drop("3", "3", []any{})
		frame(t, stream, `{"observerEvents":[{"countRows":"0"}]}`)
		cancel()
		frame(t, stream, "")
		verify([]int{4}, []int{41}, []int{2, 3, 4, 5, 6})
	})
}

// GraphJin serv/watch_delivery.go:659-752. Independent workers must claim
// once, and a late completion cannot overwrite a replacement's receipt.
func TestWatchDelivery(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := t.Context()
		if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		p, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		const data = `{"orders":[{"id":"1"}]}`
		result := &gql.Result{Data: json.RawMessage(data)}
		for _, bad := range []watch.Frame{{Severity: "fatal", Summary: "x"}, {Severity: "warn"}, {Summary: "x"}, {Severity: "info", Summary: strings.Repeat("界", 281)}, {Severity: "warn", Summary: "\xff"}, {Window: time.Minute, Severity: "fatal", Summary: "x"}} {
			if _, sent, err := p.Record(ctx, result, bad); err == nil || sent {
				t.Fatal(bad, sent, err)
			}
		}
		summary := strings.Repeat("界", 280)
		p, ok, err := p.Record(ctx, result, watch.Frame{Severity: "critical", Summary: summary})
		if err != nil || !ok {
			t.Fatal(err)
		}
		type claim struct {
			item  watch.Delivery
			retry int64
			err   error
		}
		results := make(chan claim, 2)
		for range 2 {
			go func() { item, next, err := box.Take(ctx, time.Minute, nil); results <- claim{item, next, err} }()
		}
		winner, waiter := <-results, <-results
		if winner.retry != 0 {
			winner, waiter = waiter, winner
		}
		item := winner.item
		if winner.err != nil || waiter.err != nil || winner.retry != 0 || waiter.retry != item.Deadline().Unix() || waiter.item.ID != "" || item.ID == "" || item.WatchID != "orders" || item.Owner != "A" || item.Revision != 1 || item.Truncated || string(item.Data) != data {
			t.Fatal(winner, waiter)
		}
		// Simulate lease expiry in storage without sleeping.
		exec(t, db, "UPDATE watch_events SET retry_at=1")
		next, retry, err := box.Take(ctx, 2*time.Minute, nil)
		if err != nil || retry != 0 || next.ID != item.ID || next.Verdict != "notify" || next.Severity != "critical" || next.Summary != summary || next.Deadline() == item.Deadline() {
			t.Fatal(next, retry, err)
		}
		receipt := map[string]any{"kind": "workflow"}
		if err := item.Complete(ctx, db, false, 3, receipt); err != watch.ErrStale {
			t.Fatal(err)
		}
		if err := next.Complete(ctx, db, true, -1, receipt); err == nil || err.Error() != "invalid delivery receipt" {
			t.Fatal(err)
		}
		if err := next.Complete(ctx, db, true, 1, receipt); err != nil {
			t.Fatal(err)
		}
		if err := next.Complete(ctx, db, false, 3, receipt); err != watch.ErrStale {
			t.Fatal(err)
		}
		if _, ok, err := p.Record(ctx, &gql.Result{Data: json.RawMessage(`{"orders":[]}`)}, watch.Frame{}); err != nil || !ok {
			t.Fatal(err)
		}
		second, retry, err := box.Take(ctx, time.Minute, nil)
		if err != nil || retry != 0 || second.ID == item.ID || second.Revision != 2 {
			t.Fatal(second, retry, err)
		}
		if err := second.Complete(ctx, db, false, 3, receipt); err != nil {
			t.Fatal(err)
		}
		if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		api := setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{
			{Table: "watch_events", Tenant: "owner_ref", Fields: []string{"id", "delivery_status", "delivery_attempts", "revision", "seen"}, Operations: []string{"get", "list", "update"}, Writable: []string{"seen"}},
		}})
		type row = map[string]any
		for user, want := range map[string][]any{"A": {row{"id": item.ID, "deliveryStatus": "delivered", "deliveryAttempts": 1}, row{"id": second.ID, "deliveryStatus": "failed", "deliveryAttempts": 3}}, "B": {}} {
			got := success(t, api.Execute(context.WithValue(ctx, identity{}, user), `{watchEvents(orderBy:{revision:asc}){id deliveryStatus deliveryAttempts}}`, "", nil))
			if !reflect.DeepEqual(got["watchEvents"], want) {
				t.Fatalf("%#v %#v", got, want)
			}
		}
		for i, status := range []string{"delivered", "failed"} {
			var got, raw string
			var attempts int
			var completed int64
			var due sql.NullInt64
			var seen bool
			err := db.QueryRow("SELECT delivery_status,delivery_attempts,receipt_json,completed_at,retry_at,seen FROM watch_events WHERE revision="+d.Bind(1), i+1).Scan(&got, &attempts, &raw, &completed, &due, &seen)
			if err != nil || got != status || attempts != 1+2*i || raw != `{"kind":"workflow"}` || completed <= 0 || due.Valid || seen {
				t.Fatal(got, attempts, raw, completed, due, seen, err)
			}
		}
	})
}

// GraphJin serv/watches_test.go:2220-2235. The host resolves account and
// user to one opaque owner key. Receivers filter the rule independently.
func TestWatchUnseen(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		exec(t, db, `INSERT INTO watch_rules(id,owner_ref,fence,cursor_value) VALUES('stock','A','v3',''),('prices','C','v4','')`)
		cfg := engine.Config{Policy: policy, Refresh: 15 * time.Millisecond, Resources: []engine.Resource{
			{Table: "watch_events", Tenant: "owner_ref", Fields: []string{"id", "watch_id", "seen"}, Operations: []string{"list", "get", "count", "update"}, Writable: []string{"seen"}},
		}}
		api := setup(t, db, d, &cfg)
		const doc = `subscription Unread($source:String!){watchEvents(where:{watchId:{eq:$source},seen:{eq:false}}){countRows}}`
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		type row = map[string]any
		scopes := []struct{ owner, id, key string }{{"A", "orders", "v1"}, {"A", "stock", "v3"}, {"B", "other", "v2"}, {"C", "prices", "v4"}}
		streams := make([]<-chan *gql.Result, len(scopes))
		positions := make([]watch.Position, len(scopes))
		for i, s := range scopes {
			caller := context.WithValue(ctx, identity{}, s.owner)
			var err error
			streams[i], err = api.Subscribe(caller, doc, "", row{"source": s.id})
			if err != nil {
				t.Fatal(err)
			}
			frame(t, streams[i], `{"watchEvents":[{"countRows":"0"}]}`)
			positions[i], err = box.Load(ctx, s.owner, s.id, s.key)
			if err != nil {
				t.Fatal(err)
			}
		}
		for _, i := range []int{2, 3, 1, 0} {
			s := scopes[i]
			for n := 1; n <= 2; n++ {
				p, inserted, err := positions[i].Record(ctx, &gql.Result{Data: row{"items": []any{row{"id": n}}}}, watch.Frame{})
				if err != nil || !inserted {
					t.Fatal(err)
				}
				positions[i] = p
				frame(t, streams[i], fmt.Sprintf(`{"watchEvents":[{"countRows":"%d"}]}`, n))
			}
			var count int
			if err := db.QueryRow("SELECT COUNT(*) FROM watch_events WHERE owner_ref="+d.Bind(1)+" AND watch_id="+d.Bind(2)+" AND seen=false", s.owner, s.id).Scan(&count); err != nil || count != 2 {
				t.Fatal(count, err)
			}
		}
		actor := context.WithValue(ctx, identity{}, "A")
		got := success(t, api.Execute(actor, `mutation{watchEvents(where:{watchId:{eq:"orders"}},expectedCount:2,update:{seen:true}){seen}}`, "", nil))
		if !reflect.DeepEqual(got["watchEvents"], []any{row{"seen": true}, row{"seen": true}}) {
			t.Fatal(got)
		}
		frame(t, streams[0], `{"watchEvents":[{"countRows":"0"}]}`)
		cancel()
		for _, stream := range streams {
			frame(t, stream, "")
		}
		var other int
		if err := db.QueryRow("SELECT COUNT(*) FROM watch_events WHERE watch_id<>'orders' AND seen=false").Scan(&other); err != nil || other != 6 {
			t.Fatal(other, err)
		}
	})
}

// GraphJin serv/watch_review_test.go:489 and serv/watch_delivery.go:568.
func TestWatchApproval(t *testing.T) {
	type row = map[string]any
	def := watch.Definition{Document: "subscription Watch { orders { id } }", Operation: "Watch", Variables: row{"region": "west"}}
	const source = "function main(){return 1}"
	settings := row{"workflow": "notify", "flow": "review"}
	digest := func(def watch.Definition, source string, settings row) string {
		t.Helper()
		value, err := def.ActionHash(source, settings)
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	hash := digest(def, source, settings)
	script := digest(def, "function main(){return 2}", settings)
	changed := def
	changed.Document += "\n# changed"
	east := def
	east.Variables = row{"region": "east"}
	for _, other := range []string{script, digest(changed, source, settings), digest(east, source, settings), digest(def, source, row{"workflow": "notify"}), digest(def, source, row{"workflow": "other", "flow": "review"})} {
		if hash == other {
			t.Fatal("action digest did not change")
		}
	}
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		box := inboxFixture(t, db, d)
		exec(t, db, "UPDATE watch_rules SET action_hash='"+hash+"' WHERE id='orders'")
		p, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		record := func(n int) {
			t.Helper()
			next, ok, err := p.Record(ctx, &gql.Result{Data: row{"orders": []any{row{"id": n}}}}, watch.Frame{})
			if err != nil || !ok {
				t.Fatal(ok, err)
			}
			p = next
		}
		check := func(n int, status string) {
			t.Helper()
			var got, digest string
			var retry sql.NullInt64
			var attempts int
			if err := db.QueryRow("SELECT delivery_status,action_hash,retry_at,delivery_attempts FROM watch_events WHERE revision="+d.Bind(1), n).Scan(&got, &digest, &retry, &attempts); err != nil || got != status || digest != hash || retry.Valid || attempts != 0 {
				t.Fatal(got, digest, retry, attempts, err)
			}
		}
		record(1)
		check(1, "approval_required")
		if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_rules SET approved_hash=action_hash WHERE id='orders'")
		calls := 0
		live := script
		resolve := func(_ context.Context, _ engine.Runner, owner, id string) (string, error) {
			calls++
			if owner != "A" || id != "orders" {
				t.Fatal(owner, id)
			}
			return live, nil
		}
		record(2)
		if item, _, err := box.Take(ctx, time.Minute, resolve); err != watch.ErrApproval || item.ID != "" || item.Data != nil || calls != 1 {
			t.Fatal(err, calls)
		}
		check(2, "approval_required")
		live = hash
		record(3)
		item, _, err := box.Take(ctx, time.Minute, resolve)
		if err != nil || calls != 2 || item.Revision != 3 {
			t.Fatal(err, calls)
		}
		exec(t, db, "UPDATE watch_rules SET approved_hash=NULL WHERE id='orders'")
		if err = item.Complete(ctx, db, true, 1, row{"ok": true}); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_events SET retry_at=1 WHERE revision=3")
		if item, _, err := box.Take(ctx, time.Minute, resolve); err != watch.ErrApproval || item.Data != nil || calls != 2 {
			t.Fatal(err, calls)
		}
		check(3, "approval_required")
		exec(t, db, "UPDATE watch_rules SET approved_hash=action_hash WHERE id='orders'")
		record(4)
		exec(t, db, "UPDATE watch_rules SET action_hash='"+script+"',approved_hash='"+script+"',fence='new' WHERE id='orders'")
		if _, _, err := box.Take(ctx, time.Minute, resolve); err != watch.ErrApproval || calls != 2 {
			t.Fatal(err, calls)
		}
		check(4, "approval_required")
		if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
			t.Fatal(err)
		}
	})
}

// GraphJin serv/watch_first_wave_test.go:343 and serv/watches_test.go:433.
func TestWatchDigest(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		inboxFixture(t, db, d)
		box, err := watch.NewInbox(db, d, "watch_rules", "watch_events", 65535)
		if err != nil {
			t.Fatal(err)
		}
		check := func(want int, where string) {
			t.Helper()
			var n int
			if err := db.QueryRow("SELECT COUNT(*) FROM watch_events WHERE " + where).Scan(&n); err != nil || n != want {
				t.Fatalf("%s got %d want %d: %v", where, n, want, err)
			}
		}
		a, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		b, err := box.Load(ctx, "B", "other", "v2")
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range []time.Duration{-1, time.Second, 8 * 24 * time.Hour} {
			if _, ok, err := a.Record(ctx, &gql.Result{Data: 1}, watch.Frame{Window: w}); ok || err == nil {
				t.Fatal(w, ok, err)
			}
		}
		add := func(p *watch.Position, n int, w time.Duration, severity string) {
			t.Helper()
			next, ok, err := p.Record(ctx, &gql.Result{Data: map[string]int{"value": n}}, watch.Frame{Window: w, Severity: severity, Summary: fmt.Sprintf(" item %d ", n)})
			if err != nil || !ok {
				t.Fatal(n, ok, err)
			}
			*p = next
		}
		for i := range 53 {
			sev := "info"
			if i == 1 {
				sev = " WARNING "
			}
			if i == 52 {
				sev = "critical"
			}
			add(&a, i, time.Minute, sev)
		}
		add(&a, 53, time.Hour, "warn")
		add(&b, 1, time.Minute, "warn")
		check(55, "delivery_status='digest_queued' AND seen AND retry_at IS NULL AND digest_at=created_at+window_ms")
		if _, err := box.FlushDigest(ctx); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_events SET digest_at=1,created_at=0 WHERE owner_ref='A' AND revision=1")
		// Force failure after the member update. No receipt may escape rollback.
		exec(t, db, "INSERT INTO watch_events(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at,is_digest,retry_at) VALUES('collision','A','orders',53,'','{}',FALSE,0,TRUE,NULL)")
		if _, err := box.FlushDigest(ctx); err == nil || err == sql.ErrNoRows {
			t.Fatal(err)
		}
		check(55, "delivery_status='digest_queued' AND receipt_json IS NULL")
		exec(t, db, "DELETE FROM watch_events WHERE id='collision'")
		id, err := box.FlushDigest(ctx)
		if err != nil || id == "" {
			t.Fatal(id, err)
		}
		if _, err := box.FlushDigest(ctx); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		check(53, `delivery_status='digested' AND owner_ref='A' AND seen AND digest_at IS NULL AND retry_at IS NULL AND completed_at IS NOT NULL AND receipt_json='{"digestEventId":"`+id+`"}'`)
		check(1, "is_digest AND delivery_status='pending' AND NOT seen AND severity='critical' AND revision=53")
		check(2, "delivery_status='digest_queued' AND (owner_ref='B' OR window_ms=3600000)")
		item, wait, err := box.Take(ctx, time.Minute, nil)
		if err != nil || wait != 0 || item.ID != id || item.Verdict != "digest" || item.Severity != "critical" || item.Truncated || item.Owner != "A" || item.WatchID != "orders" {
			t.Fatal(item.ID, wait, err)
		}
		rows, err := db.Query("SELECT id,revision,created_at FROM watch_events WHERE delivery_status='digested' ORDER BY created_at,revision")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []string
		var entries []map[string]any
		var last int64
		for rows.Next() {
			var key string
			var n int
			if err := rows.Scan(&key, &n, &last); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, key)
			if n <= 50 {
				severity := "info"
				if n == 2 {
					severity = "warn"
				}
				entries = append(entries, map[string]any{"id": key, "severity": severity, "createdAt": last, "summary": fmt.Sprintf("item %d", n-1)})
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		slices.Sort(ids)
		want, err := json.Marshal(map[string]any{"kind": "digest", "windowMs": 60000, "count": 53, "maxSeverity": "critical", "from": 0, "to": last, "events": entries, "eventIds": ids})
		if err != nil || string(item.Data) != string(want) {
			t.Fatalf("digest mismatch %s vs %s", item.Data, want)
		}
		if err := item.Complete(ctx, db, true, 1, map[string]any{"id": id}); err != nil {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_rules SET action_hash='changed' WHERE id='other'")
		exec(t, db, "UPDATE watch_events SET digest_at=1 WHERE owner_ref='B'")
		if _, err := box.FlushDigest(ctx); err != nil {
			t.Fatal(err)
		}
		check(1, "is_digest AND owner_ref='B' AND delivery_status='approval_required' AND retry_at IS NULL AND NOT seen")
		add(&b, 2, time.Minute, "critical")
		check(1, "owner_ref='B' AND revision=2 AND delivery_status='approval_required' AND retry_at IS NULL AND digest_at IS NULL AND NOT seen")
		if _, _, err := box.Take(ctx, time.Minute, nil); err != sql.ErrNoRows {
			t.Fatal(err)
		}
		api := setup(t, db, d, &engine.Config{Policy: policy, Refresh: 15 * time.Millisecond, Resources: []engine.Resource{
			{Table: "watch_events", Tenant: "owner_ref", Fields: []string{"id", "seen", "is_digest"}, Operations: []string{"list", "get", "count"}},
		}})
		caller, cancel := context.WithCancel(context.WithValue(ctx, identity{}, "A"))
		defer cancel()
		stream, err := api.Subscribe(caller, `subscription {watchEvents(where:{seen:{eq:false},isDigest:{eq:true}}){countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"watchEvents":[{"countRows":"1"}]}`)
		exec(t, db, "UPDATE watch_events SET digest_at=1 WHERE window_ms=3600000 AND delivery_status='digest_queued'")
		results := make(chan error, 4)
		for range cap(results) {
			go func() { _, err := box.FlushDigest(ctx); results <- err }()
		}
		wins := 0
		for range cap(results) {
			switch err := <-results; err {
			case nil:
				wins++
			case watch.ErrStale, sql.ErrNoRows:
			default:
				t.Error(err)
			}
		}
		if wins != 1 {
			t.Fatal(wins)
		}
		frame(t, stream, `{"watchEvents":[{"countRows":"2"}]}`)
		check(1, "is_digest AND owner_ref='A' AND revision=54 AND severity='warn' AND delivery_status='pending'")

	})
}

// GraphJin serv/revision_signal_test.go:363. Recover an event persisted without a wake signal.
func TestWatchWorker(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		defer cancel()
		if err := box.Run(ctx, watch.Worker{}); err == nil {
			t.Fatal("invalid worker accepted")
		}
		type receipt struct {
			id, owner, rule string
			revision        int64
		}
		delivered := make(chan receipt, 50)
		reported := make(chan error, 50)
		wake := make(chan struct{})
		transient := fmt.Errorf("temporarily unavailable")
		var failed, missing bool
		worker := watch.Worker{Sweep: time.Hour, Lease: 2 * time.Second, Wake: wake, Report: func(err error) { reported <- err },
			Resolve: func(call context.Context, _ engine.Runner, owner, id string) (string, error) {
				if _, ok := call.Deadline(); !ok {
					return "", fmt.Errorf("missing resolver deadline")
				}
				if !missing {
					missing = true
					return "", sql.ErrNoRows
				}
				return "", nil
			},
			Handle: func(call context.Context, item watch.Delivery) error {
				if end, ok := call.Deadline(); !ok || end.After(item.Deadline()) {
					return fmt.Errorf("missing lease deadline")
				}
				if item.ID == "retry" && !failed {
					failed = true
					return transient
				}
				if err := item.Complete(call, db, true, 1, map[string]any{"id": item.ID}); err != nil {
					return err
				}
				delivered <- receipt{item.ID, item.Owner, item.WatchID, item.Revision}
				return nil
			},
		}
		start := func(w watch.Worker) func() {
			child, stop := context.WithCancel(ctx)
			done := make(chan error, 1)
			go func() { done <- box.Run(child, w) }()
			return func() {
				stop()
				if err := <-done; err != context.Canceled {
					t.Fatal(err)
				}
			}
		}
		signal := func() {
			t.Helper()
			select {
			case wake <- struct{}{}:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		read := func() receipt {
			t.Helper()
			select {
			case r := <-delivered:
				return r
			case err := <-reported:
				t.Fatal(err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			return receipt{}
		}
		insert := func(id string, n int) {
			t.Helper()
			exec(t, db, fmt.Sprintf("INSERT INTO watch_events(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at) VALUES('%s','A','orders',%d,'hash','{}',FALSE,1)", id, n))
		}
		insert("missing", 4)
		insert("retry", 1)
		stop := start(worker)
		for _, want := range []error{sql.ErrNoRows, transient} {
			select {
			case err := <-reported:
				if !errors.Is(err, want) {
					t.Fatal(err, want)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		insert("hint", 2)
		signal()
		for _, want := range []receipt{{"hint", "A", "orders", 2}, {"missing", "A", "orders", 4}, {"retry", "A", "orders", 1}} {
			if got := read(); got != want {
				t.Fatal(got, want)
			}
		}
		stop()
		worker.Sweep = 100 * time.Millisecond
		stop = start(worker)
		// Wait through the initial sweep before the out-of-process write.
		signal()
		time.Sleep(30 * time.Millisecond)
		insert("missed", 3)
		if got := read(); got != (receipt{"missed", "A", "orders", 3}) {
			t.Fatal(got)
		}
		close(wake)
		p, err := box.Load(ctx, "B", "other", "v2")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := p.Record(ctx, &gql.Result{Data: map[string]bool{"ok": true}}, watch.Frame{Window: time.Minute}); err != nil || !ok {
			t.Fatal(ok, err)
		}
		exec(t, db, "UPDATE watch_events SET digest_at=1 WHERE owner_ref='B'")
		summary := read()
		if summary.owner != "B" || summary.rule != "other" || summary.revision != 1 {
			t.Fatal(summary)
		}
		stop()
		var n int
		if err := db.QueryRow("SELECT count(*) FROM watch_events WHERE delivery_status='delivered' AND retry_at IS NULL AND delivery_attempts=1 AND (owner_ref='A' OR (is_digest AND id="+d.Bind(1)+"))", summary.id).Scan(&n); err != nil || n != 5 {
			t.Fatal(n, err)
		}
		if len(delivered)+len(reported) != 0 {
			t.Fatal("unexpected worker activity")
		}
	})
}
