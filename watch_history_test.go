package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
)

// GraphJin serv/watches_test.go:372-405,1141-1223,1760-1779.
func TestWatchHistory(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		exec(t, db, `INSERT INTO watch_rules(id,owner_ref,fence,cursor_value) VALUES
 ('d1','A','f',''),('d2','A','f',''),('d3','A','f',''),('d4','A','f',''),('d5','A','f',''),('news','A','v3','')`)
		const insert = "INSERT INTO watch_events(id,owner_ref,watch_id,revision,created_at,delivery_status,retry_at,data_hash,data_json,data_truncated) VALUES "
		var rows, ids []string
		for i := range 210 {
			id := fmt.Sprintf("evt_%03d", i)
			ids = append(ids, id)
			rows = append(rows, fmt.Sprintf("('%s','A','orders',%d,%d,'delivered',NULL,'','{}',FALSE)", id, i, 100+i/2))
		}
		exec(t, db, insert+strings.Join(rows, ","))
		exec(t, db, insert+`
 ('expired','A','news',1,199,'failed',NULL,'','{}',FALSE),
 ('boundary','A','news',2,200,'suppressed',NULL,'','{}',FALSE),
 ('foreign','B','other',1,1,'delivered',NULL,'','{}',FALSE),
 ('orphan','A','gone',1,1,'delivered',NULL,'','{}',FALSE),
 ('leased','A','orders',300,1,'pending',123,'','{}',FALSE),
 ('queued','A','orders',301,1,'digest_queued',NULL,'','{}',FALSE),
 ('approval','A','orders',302,1,'approval_required',NULL,'','{}',FALSE)`)
		api := setup(t, db, d, &engine.Config{Policy: policy, Refresh: 20 * time.Millisecond, DefaultLimit: 5, Resources: []engine.Resource{{Table: "watch_events", Tenant: "owner_ref", Groups: []string{"watch_id"}, Fields: []string{"id", "watch_id", "delivery_status", "created_at", "revision"}}}})
		type row = map[string]any
		checkWatchGuide(t, api, "Watch")
		counter := &counting{Runner: db}
		latest := success(t, api.ExecuteOn(ctx, counter, `{watchEvents(where:{createdAt:{gte:"200"},deliveryStatus:{in:["delivered","suppressed"]}},distinct:[watchId],orderBy:[{createdAt:desc},{revision:desc}]){id watchId}}`, "", nil))
		if counter.queries.Load() != 1 || !reflect.DeepEqual(latest, row{"watchEvents": []any{row{"id": "evt_209", "watchId": "orders"}, row{"id": "boundary", "watchId": "news"}}}) {
			t.Fatal(latest, counter.queries.Load())
		}
		preview := func(retention watch.CleanupPolicy, want []string) *watch.Cleanup {
			t.Helper()
			p, err := box.Preview(ctx, "A", retention)
			if err != nil {
				t.Fatal(err)
			}
			if got := p.Candidates(); !reflect.DeepEqual(got, watch.Selection{TrimHistory: want}) {
				t.Fatal(got, want)
			}
			return p
		}
		for _, bad := range []watch.CleanupPolicy{{MaxEventsPerWatch: -1}, {HistoryBefore: time.Now().Add(time.Hour)}} {
			if _, err := box.Preview(ctx, "A", bad); err != watch.ErrStale {
				t.Fatal(err)
			}
		}
		live, stop := context.WithCancel(ctx)
		defer stop()
		stream, err := api.Subscribe(live, `subscription{watchEvents{countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"watchEvents":[{"countRows":"216"}]}`)
		preview(watch.CleanupPolicy{}, nil)
		retention := watch.CleanupPolicy{MaxEventsPerWatch: 3}
		p := preview(retention, ids[:200])
		if err := p.Apply(ctx, "B", p.Candidates()); err != watch.ErrStale {
			t.Fatal(err)
		}
		if err := p.Apply(ctx, "A", watch.Selection{TrimHistory: []string{"leased"}}); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_events SET delivery_status='pending' WHERE id='evt_199'")
		if err := p.Apply(ctx, "A", p.Candidates()); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE watch_events SET delivery_status='delivered' WHERE id='evt_199'")
		p = preview(retention, ids[:200])
		if err := p.Apply(ctx, "A", p.Candidates()); err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"watchEvents":[{"countRows":"16"}]}`)
		stop()
		p = preview(retention, ids[200:207])
		// Recompute ranks on commit. A previous candidate is now among the newest three.
		exec(t, db, "DELETE FROM watch_events WHERE id='evt_209'")
		if err := p.Apply(ctx, "A", p.Candidates()); err != watch.ErrStale {
			t.Fatal(err)
		}
		exec(t, db, insert+rows[209])
		p = preview(retention, ids[200:207])
		if err := p.Apply(ctx, "A", p.Candidates()); err != nil {
			t.Fatal(err)
		}
		preview(watch.CleanupPolicy{HistoryBefore: time.UnixMilli(200)}, []string{"expired"})
		retention.HistoryBefore = time.UnixMilli(200)
		p = preview(retention, []string{"expired"})
		if err := p.Apply(ctx, "A", p.Candidates()); err != nil {
			t.Fatal(err)
		}
		preview(retention, nil)
		// The same revision may have both a digest and its original member.
		exec(t, db, insert+"('member','A','news',3,201,'digested',NULL,'','{}',FALSE)")
		exec(t, db, "INSERT INTO watch_events(id,owner_ref,watch_id,revision,created_at,delivery_status,retry_at,data_hash,data_json,data_truncated,is_digest) VALUES('digest','A','news',3,201,'delivered',NULL,'','{}',FALSE,TRUE)")
		preview(watch.CleanupPolicy{MaxEventsPerWatch: 1}, []string{"boundary", "member", "evt_207", "evt_208"})
		p = preview(watch.CleanupPolicy{HistoryBefore: time.UnixMilli(202)}, []string{"boundary", "digest", "member"})
		if err := p.Apply(ctx, "A", watch.Selection{TrimHistory: []string{"member", "digest"}}); err != nil {
			t.Fatal(err)
		}
		got := success(t, api.Execute(ctx, `{watchEvents(where:{watchId:{eq:"orders"},deliveryStatus:{eq:"delivered"}},orderBy:[{createdAt:desc},{revision:desc}]){id}}`, "", nil))
		if !reflect.DeepEqual(got, row{"watchEvents": []any{row{"id": "evt_209"}, row{"id": "evt_208"}, row{"id": "evt_207"}}}) {
			t.Fatal(got)
		}
		result, err := db.Query("SELECT id FROM watch_events ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer result.Close()
		var kept []string
		for result.Next() {
			var id string
			if err := result.Scan(&id); err != nil {
				t.Fatal(err)
			}
			kept = append(kept, id)
		}
		if err := result.Err(); err != nil || !slices.Equal(kept, []string{"approval", "boundary", "evt_207", "evt_208", "evt_209", "foreign", "leased", "orphan", "queued"}) {
			t.Fatal(err, kept)
		}
	})
}
