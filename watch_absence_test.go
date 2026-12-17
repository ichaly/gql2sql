package gql2sql_test

import (
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

// GraphJin serv/watch_first_wave_test.go:195-307.
func TestWatchAbsence(t *testing.T) {
	hash := func(window time.Duration, repeat bool) string {
		t.Helper()
		h, err := (watch.Definition{Document: "subscription{orders{id}}", Absence: watch.Absence{Window: window, Repeat: repeat}}).ActionHash("notice", nil)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if hash(0, true) != hash(0, false) || hash(0, false) == hash(time.Second, false) || hash(time.Second, false) != hash(time.Minute, false) || hash(720*time.Hour, true) != hash(2160*time.Hour, true) || hash(time.Minute, true) == hash(time.Minute, false) {
		t.Fatal("absence approval mismatch")
	}
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		inboxFixture(t, db, d)
		box, err := watch.NewInbox(db, d, "watch_rules", "watch_events", 512)
		if err != nil {
			t.Fatal(err)
		}
		load := func() watch.Position {
			p, err := box.Load(ctx, "A", "orders", "v1")
			if err != nil {
				t.Fatal(err)
			}
			return p
		}
		p := load()
		start := time.Now().Add(-10 * time.Minute).Truncate(time.Millisecond)
		cfg := watch.Absence{Window: 10 * time.Second}
		check := func(s, now time.Time, want bool) {
			t.Helper()
			var fired bool
			p, fired, err = p.CheckAbsence(ctx, s, now, cfg)
			if fired != want || err != nil {
				t.Fatal(fired, err)
			}
		}
		check(time.Time{}, start, false)
		check(start, start.Add(30*time.Second), false)
		old := p
		check(start, start.Add(time.Minute), true)
		if _, _, err := old.CheckAbsence(ctx, start, start.Add(time.Minute), cfg); !errors.Is(err, watch.ErrStale) {
			t.Fatal(err)
		}
		p = load()
		check(start, start.Add(3*time.Minute), false)
		var raw string
		if err := db.QueryRow("SELECT data_json FROM watch_events WHERE owner_ref='A' AND watch_id='orders' AND revision=1 AND is_absence=TRUE AND delivery_status='pending' AND data_truncated=FALSE").Scan(&raw); err != nil || raw != fmt.Sprintf(`{"detectedAt":%d,"fireCount":1,"kind":"absence","repeat":false,"silentSince":%d,"watchId":"orders","windowMs":60000}`, start.Add(time.Minute).UnixMilli(), start.UnixMilli()) {
			t.Fatal(err, raw)
		}
		result := &gql.Result{Data: map[string]any{"orders": []any{map[string]any{"id": 1}}}}
		record := func(want bool) {
			t.Helper()
			var sent bool
			p, sent, err = p.Record(ctx, result, watch.Frame{Cursor: "one"})
			if err != nil || sent != want {
				t.Fatal(err, sent)
			}
		}
		record(true)
		due := p.NextAbsence(start, cfg)
		if due.Before(time.Now().Add(59 * time.Second)) {
			t.Fatal(due)
		}
		check(start, due.Add(-time.Millisecond), false)
		check(start, due, true)
		p = load()
		record(false)
		check(start, due.Add(time.Minute), false)
		cfg.Repeat = true
		restart := due.Add(time.Hour)
		check(restart, restart.Add(30*time.Second), false)
		check(restart, restart.Add(time.Minute), true)
		check(restart, restart.Add(90*time.Second), false)
		check(restart, restart.Add(2*time.Minute), true)
		var n int
		if err := db.QueryRow("SELECT count(*) FROM watch_events e JOIN watch_rules r ON e.watch_id=r.id AND e.owner_ref=r.owner_ref WHERE r.id='orders' AND r.revision=5 AND r.absence_count=4 AND r.cursor_value='one' AND e.is_absence=TRUE AND e.data_hash<>r.data_hash").Scan(&n); err != nil || n != 4 {
			t.Fatal(err, n)
		}
	})
}
