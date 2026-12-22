package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// GraphJin serv/watch_first_wave_test.go:410. A snooze changes the badge,
// never ownership, visibility in the list, or delivery and read status.
func TestWatchSnooze(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		inboxFixture(t, db, d)
		exec(t, db, "ALTER TABLE watch_events ADD COLUMN snoozed_until BIGINT")
		exec(t, db, `INSERT INTO watch_events(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at,seen) VALUES
 ('visible','A','orders',1,'x','{}',false,1,false),('read','A','orders',2,'y','{}',false,2,true),('other','B','other',1,'z','{}',false,1,false)`)
		type row = map[string]any
		api := setup(t, db, d, &engine.Config{Refresh: 20 * time.Millisecond,
			Resources: []engine.Resource{{Table: "watch_events", Tenant: "owner_ref", Fields: []string{"id", "seen", "snoozed_until"}, Writable: []string{"snoozed_until", "seen"}, Operations: []string{"count", "list", "update"}}},
			Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				g, err := policy(ctx, a)
				if a.Action == "count" {
					g.MatchAny = []row{{"snoozed_until": nil}, {"snoozed_until": engine.ReadComparison{Operator: "lte", Value: time.Now().UnixMilli()}}}
				}
				return g, err
			},
			Extensions: []engine.Extension{func(s *engine.Schema) error {
				return s.OnWrite("watch_events", "暂缓至将来的 Unix 毫秒时间，传 null 立即恢复。", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
					if value, ok := in.Value("snoozed_until"); ok && value != nil {
						text, _ := value.(string)
						if until, err := strconv.ParseInt(text, 10, 64); err != nil || until <= time.Now().UnixMilli() {
							return errors.New("snooze must be in the future")
						}
					}
					return nil
				}})
			}},
		})
		checkWatchGuide(t, api, "Snooze")
		ctx, cancel := context.WithCancel(context.WithValue(t.Context(), identity{}, "A"))
		defer cancel()
		sub, err := api.Subscribe(ctx, `subscription{watchEvents(where:{seen:{eq:false}}){countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		badge := func(n int) { t.Helper(); frame(t, sub, fmt.Sprintf(`{"watchEvents":[{"countRows":"%d"}]}`, n)) }
		badge(1)
		const doc = `mutation($id:ID!,$until:String){watchEvents(id:$id,update:{snoozedUntil:$until}){id seen snoozedUntil}}`
		set := func(until any) {
			t.Helper()
			var expected any
			if until != nil {
				expected = fmt.Sprint(until)
			}
			got := success(t, api.Execute(ctx, doc, "", row{"id": "visible", "until": expected}))
			if !reflect.DeepEqual(got["watchEvents"], []any{row{"id": "visible", "seen": false, "snoozedUntil": expected}}) {
				t.Fatal(got)
			}
			var seen bool
			var stamp sql.NullInt64
			var status string
			if err := db.QueryRow("SELECT seen,snoozed_until,delivery_status FROM watch_events WHERE id='visible'").Scan(&seen, &stamp, &status); err != nil || seen || status != "pending" || stamp.Valid != (until != nil) || stamp.Valid && stamp.Int64 != until {
				t.Fatal(err, seen, stamp, status)
			}
		}
		later := time.Now().Add(time.Hour).UnixMilli()
		set(later)
		badge(0)
		other := success(t, api.Execute(ctx, doc, "", row{"id": "other", "until": fmt.Sprint(later)}))
		if !reflect.DeepEqual(other["watchEvents"], []any{}) {
			t.Fatal(other)
		}
		set(nil)
		badge(1)
		if result := api.Execute(ctx, doc, "", row{"id": "visible", "until": "1"}); len(result.Errors) != 1 || result.Errors[0].Message != "snooze must be in the future" {
			t.Fatal(result)
		}
		until := time.Now().Add(500 * time.Millisecond).UnixMilli()
		set(until)
		badge(0)
		badge(1)
		var n int
		if time.Now().UnixMilli() < until {
			t.Fatal("early wake")
		}
		if err := db.QueryRow("SELECT count(*) FROM watch_events WHERE NOT seen AND ((id='visible' AND snoozed_until="+d.Bind(1)+") OR (id='other' AND snoozed_until IS NULL))", until).Scan(&n); err != nil || n != 2 {
			t.Fatal(n, err)
		}
	})
}
