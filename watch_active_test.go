package gql2sql_test

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
)

// GraphJin serv/watches_test.go:302-322. Internal scheduling must not inherit
// the public result cap. Insert out of order and compare full assignments.
func TestWatchActive(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		const n = 205
		var values []string
		want := make([]watch.Assignment, n)
		for i := n - 1; i >= 0; i-- {
			id := fmt.Sprintf("w_%03d", i)
			owner := fmt.Sprintf("o_%02d", i%7)
			fence := "v_" + id
			want[i] = watch.Assignment{Owner: owner, ID: id, Fence: fence}
			values = append(values, fmt.Sprintf("('%s','%s','%s','','f','f','a','a')", id, owner, fence))
		}
		exec(t, db, "INSERT INTO watch_rules(id,owner_ref,fence,cursor_value,flow_hash,approved_flow_hash,action_hash,approved_hash) VALUES "+strings.Join(values, ","))
		check := func(expected []watch.Assignment) {
			t.Helper()
			got, err := box.Active(t.Context(), "a", "f")
			if err != nil || len(got) != len(expected) {
				t.Fatal(err, len(got), len(expected))
			}
			for i := range expected {
				if got[i] != expected[i] {
					t.Fatal(i, got[i], expected[i])
				}
			}
		}
		check(want)
		for i, set := range []string{"state='paused'", "expires_at=1", "approved_hash=NULL", "approved_flow_hash=NULL", "action_hash='b',approved_hash='b'", "flow_hash='g',approved_flow_hash='g'"} {
			exec(t, db, "UPDATE watch_rules SET "+set+" WHERE id='"+want[i].ID+"'")
		}
		check(want[6:])
	})
}

// GraphJin serv/watch_first_wave_test.go:97-194. The host switches the
// engine generation before retiring the previous subscription.
func TestWatchReconnect(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 6*time.Second)
		defer cancel()
		exec(t, db, "UPDATE watch_rules SET state='paused' WHERE id='other'")
		cfg := engine.Config{Policy: policy, Refresh: 50 * time.Millisecond, Resources: []engine.Resource{{Table: "watch_rules", Tenant: "owner_ref", Fields: []string{"id", "state"}}}}
		first, second := setup(t, db, d, &cfg), setup(t, db, d, &cfg)
		var current atomic.Pointer[engine.Engine]
		current.Store(first)
		type event struct {
			api      *engine.Engine
			inserted bool
		}
		events := make(chan event)
		observe := func(ctx context.Context, a watch.Assignment) error {
			api := current.Load()
			p, err := box.Load(ctx, a.Owner, a.ID, a.Fence)
			if err != nil {
				return err
			}
			stream, err := api.Subscribe(ctx, `subscription{watchRules(orderBy:{id:asc}){id state}}`, "", nil)
			if err != nil {
				return err
			}
			for result := range stream {
				var inserted bool
				p, inserted, err = p.Record(ctx, result, watch.Frame{})
				if err != nil {
					return err
				}
				select {
				case events <- event{api, inserted}:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		}
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			watch.Supervise(ctx, 20*time.Millisecond, func(ctx context.Context) ([]watch.Assignment, error) { return box.Active(ctx, "", "") }, observe, func(err error) { t.Error(err); cancel() })
		}()
		defer func() { cancel(); <-stopped }()
		receive := func(api *engine.Engine, inserted bool) {
			t.Helper()
			select {
			case got := <-events:
				if got != (event{api, inserted}) {
					t.Fatal(got)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
		receive(first, true)
		current.Store(second)
		first.Retire()
		receive(second, false)
		exec(t, db, "INSERT INTO watch_rules(id,owner_ref,state,fence,cursor_value) VALUES('stock','A','paused','v3','')")
		receive(second, true)
		var n int
		var raw string
		if err := db.QueryRow("SELECT data_json,(SELECT count(*) FROM watch_events) FROM watch_events WHERE watch_id='orders' AND revision=2").Scan(&raw, &n); err != nil || n != 2 || raw != `{"watchRules":[{"id":"orders","state":"active"},{"id":"stock","state":"paused"}]}` {
			t.Fatal(err, n, raw)
		}
	})
}
