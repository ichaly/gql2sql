// Package outbox leases durable work by primary key. The host creates rows in
// its business transaction and owns delivery, authorization and completion.
package outbox

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type Queue[K int64 | string] struct {
	db          *sql.DB
	next, claim string
}

// New expects a never-reused key and an index on (retry_at, key). retry_at
// is Unix seconds, zero for immediate delivery and NULL for completed rows.
func New[K int64 | string](db *sql.DB, d catalog.Dialect, table, key string) Queue[K] {
	t, k := catalog.TableSQL(d, table), d.Quote(key)
	b := d.Bind
	return Queue[K]{db: db,
		next:  "SELECT " + k + ",retry_at FROM " + t + " WHERE retry_at IS NOT NULL ORDER BY retry_at," + k + " LIMIT 1",
		claim: "UPDATE " + t + " SET retry_at=" + b(1) + " WHERE " + k + "=" + b(2) + " AND retry_at=" + b(3),
	}
}

type Lease[K int64 | string] struct {
	ID    K
	Until int64
}

// Take returns sql.ErrNoRows for an empty queue. A nonzero second result
// gives the next due Unix second without claiming anything. On success,
// match both ID and Until when reading or completing work.
func (my Queue[K]) Take(ctx context.Context, ttl time.Duration) (Lease[K], int64, error) {
	var empty Lease[K]
	if ttl < time.Second {
		return empty, 0, errors.New("lease must last at least one second")
	}
	for {
		var item Lease[K]
		var due int64
		if err := my.db.QueryRowContext(ctx, my.next).Scan(&item.ID, &due); err != nil {
			return empty, 0, err
		}
		now := time.Now()
		if due > now.Unix() {
			return empty, due, nil
		}
		item.Until = now.Add(ttl).Unix()
		res, err := my.db.ExecContext(ctx, my.claim, item.Until, item.ID, due)
		if err != nil {
			return empty, 0, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return empty, 0, err
		}
		if n == 1 {
			return item, 0, nil
		}
	}
}
