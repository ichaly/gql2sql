package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/outbox"
)

func TestDeliveryReceipts(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		ctx := t.Context()
		exec(t, db, "CREATE TABLE receipts(event_id VARCHAR(64) NOT NULL,target_id VARCHAR(32) NOT NULL,payload_hash VARCHAR(64) NOT NULL,batch_id VARCHAR(32) NOT NULL,PRIMARY KEY(event_id,target_id))")
		exec(t, db, "CREATE TABLE delivered(target_id VARCHAR(32) NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE delivered"); exec(t, db, "DROP TABLE receipts") })
		abort := errors.New("rollback")
		send := func(ctx context.Context, targets []string, body string, fail bool) ([]string, error) {
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				return nil, err
			}
			defer tx.Rollback()
			fresh, err := outbox.Claim(ctx, tx, d, "receipts", "run1", body, targets)
			if err != nil {
				return nil, err
			}
			for _, id := range fresh {
				if _, err = tx.ExecContext(ctx, "INSERT INTO delivered VALUES("+d.Bind(1)+")", id); err != nil {
					return nil, err
				}
			}
			if fail {
				return nil, abort
			}
			return fresh, tx.Commit()
		}
		if _, err := send(ctx, []string{"A"}, "one", true); !errors.Is(err, abort) {
			t.Fatal(err)
		}
		if _, err := send(ctx, []string{"A", "A"}, "one", false); err == nil {
			t.Fatal("duplicate accepted")
		}
		type result struct {
			ids []string
			err error
		}
		ch := make(chan result, 2)
		for range 2 {
			go func() { ids, err := send(ctx, []string{"B", "A"}, "one", false); ch <- result{ids, err} }()
		}
		a, b := <-ch, <-ch
		if len(a.ids) == 0 {
			a, b = b, a
		}
		if a.err != nil || b.err != nil || !reflect.DeepEqual(a.ids, []string{"A", "B"}) || len(b.ids) != 0 {
			t.Fatal(a, b)
		}
		if _, err := send(ctx, []string{"B", "C"}, "two", false); err == nil {
			t.Fatal("changed payload")
		}
		if got, err := send(ctx, []string{"C", "B"}, "one", false); err != nil || !reflect.DeepEqual(got, []string{"C"}) {
			t.Fatal(got, err)
		}
		var total, distinct, receipts int
		if err := db.QueryRow("SELECT COUNT(*),COUNT(DISTINCT target_id),(SELECT COUNT(*) FROM receipts) FROM delivered").Scan(&total, &distinct, &receipts); err != nil || total != 3 || distinct != 3 || receipts != 3 {
			t.Fatal(total, distinct, receipts, err)
		}
	})
}
