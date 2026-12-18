package outbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"slices"

	"gitee.com/ichaly/gql2sql/catalog"
)

// Claim reserves a delivery once per (event_id, target_id). The receipt table
// needs that primary key, no other unique keys, and non-null text columns
// payload_hash and batch_id (at least 26 characters for batch_id).
// Pass canonical, authorized target IDs. Deliver the returned targets in the
// same transaction and roll back on any error. Retain receipts across retries.
func Claim(ctx context.Context, tx *sql.Tx, d catalog.Dialect, table, event, fingerprint string, targets []string) ([]string, error) {
	if tx == nil || table == "" || event == "" || fingerprint == "" || len(targets) == 0 || len(targets) > 200 {
		return nil, errors.New("invalid delivery batch")
	}
	ids := slices.Clone(targets)
	slices.Sort(ids)
	batch := rand.Text()
	args := make([]any, 0, 4*len(ids))
	for i, id := range ids {
		if id == "" || i > 0 && ids[i-1] == id {
			return nil, errors.New("invalid delivery target")
		}
		args = append(args, event, id, fingerprint, batch)
	}
	t := catalog.TableSQL(d, table)
	const columns = "(event_id,target_id,payload_hash,batch_id)"
	var suffix string
	bulk, upsert := d.(interface{ IgnoreDuplicateKey(string) string })
	if upsert {
		suffix = bulk.IgnoreDuplicateKey("event_id")
	} else if getter, ok := d.(catalog.ConflictGetter); ok {
		suffix, _ = getter.ConflictGet(table, catalog.UniqueKey{Columns: []string{"event_id", "target_id"}})
	}
	if suffix == "" {
		return nil, errors.New("unsupported receipt dialect")
	}
	result, err := tx.ExecContext(ctx, "INSERT INTO "+t+columns+" VALUES "+catalog.BindRows(d, len(ids), 4, 0)+suffix, args...)
	if err != nil {
		return nil, err
	}
	// DO NOTHING counts inserts only. MySQL can count unchanged rows too.
	if !upsert {
		if n, err := result.RowsAffected(); err == nil && n == int64(len(ids)) {
			return ids, nil
		}
	}
	// Use a current read even if the transaction already has a MySQL snapshot.
	query := "SELECT target_id,payload_hash,batch_id FROM " + t + " WHERE event_id=" + d.Bind(1) + " AND target_id IN " + catalog.BindRows(d, 1, len(ids), 1) + " ORDER BY target_id"
	if lock, ok := d.(interface{ LockRows() string }); ok {
		query += lock.LockRows()
	}
	args = args[:1]
	for _, id := range ids {
		args = append(args, id)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fresh := ids[:0]
	n := 0
	for rows.Next() {
		var id, hash, attempt string
		if err := rows.Scan(&id, &hash, &attempt); err != nil {
			return nil, err
		}
		if hash != fingerprint {
			return nil, errors.New("delivery payload changed")
		}
		if attempt == batch {
			fresh = append(fresh, id)
		}
		n++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if n != len(ids) {
		return nil, errors.New("incomplete delivery receipts")
	}
	return fresh, nil
}
