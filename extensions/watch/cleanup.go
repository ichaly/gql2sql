package watch

import (
	"context"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type cleanupQuery struct{ read, write string }

func cleanupQueries(d catalog.Dialect, rules, events string) [3]cleanupQuery {
	makeQuery := func(table, action, keys, condition string) cleanupQuery {
		where := " WHERE owner_ref=" + d.Bind(1) + " AND " + condition + d.Bind(2)
		return cleanupQuery{
			"SELECT owner_ref," + keys + " FROM " + table + where + " ORDER BY id LIMIT 200",
			action + where + " AND (" + keys + ") IN (",
		}
	}
	const ruleKeys = "id,fence,revision,updated_at"
	return [3]cleanupQuery{
		makeQuery(rules, "UPDATE "+rules+" SET state='expired'", ruleKeys, "state='active' AND expires_at<="),
		makeQuery(rules, "DELETE FROM "+rules, ruleKeys, "state='paused' AND expires_at IS NULL AND updated_at<"),
		makeQuery(events, "DELETE FROM "+events, "id,watch_id,revision,created_at", "NOT EXISTS (SELECT 1 FROM "+rules+" r WHERE r.owner_ref="+events+".owner_ref AND r.id="+events+".watch_id) AND created_at<"),
	}
}

type candidate struct {
	id, key         string
	revision, stamp int64
}

// Cleanup is a short-lived host-side preview. Keep it private to the requesting
// identity. Each group contains at most 200 items, ordered by ID.
type Cleanup struct {
	box        *Inbox
	owner      string
	at, cutoff int64
	groups     [3][]candidate
}

// Selection identifies individual rows within one preview.
type Selection struct{ Expire, DeletePaused, DeleteEvents []string }

func (my *Inbox) Preview(ctx context.Context, owner string, cutoff time.Time) (*Cleanup, error) {
	now := time.Now()
	if owner == "" || cutoff.IsZero() || cutoff.After(now) {
		return nil, ErrStale
	}
	p := &Cleanup{box: my, owner: owner, at: now.UnixMilli(), cutoff: cutoff.UnixMilli()}
	for i, q := range my.cleanup {
		rows, err := my.db.QueryContext(ctx, q.read, owner, p.bound(i))
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var c candidate
			var actual string
			if err = rows.Scan(&actual, &c.id, &c.key, &c.revision, &c.stamp); err != nil || actual != owner {
				rows.Close()
				if err != nil {
					return nil, err
				}
				return nil, ErrStale
			}
			p.groups[i] = append(p.groups[i], c)
		}
		if err = rows.Err(); err != nil {
			return nil, err
		}
	}
	return p, nil
}

func (my *Cleanup) bound(i int) int64 {
	if i == 0 {
		return my.at
	}
	return my.cutoff
}

func (my *Cleanup) Candidates() Selection {
	var s Selection
	for i, ids := range []*[]string{&s.Expire, &s.DeletePaused, &s.DeleteEvents} {
		for _, c := range my.groups[i] {
			*ids = append(*ids, c.id)
		}
	}
	return s
}

// Apply rechecks the original predicates and versions. Any missing or changed
// target rolls back all selected actions. Never infer durable IDs from a reason.
func (my *Cleanup) Apply(ctx context.Context, owner string, s Selection) error {
	if my.box == nil || owner != my.owner || time.Now().UnixMilli()-my.at >= 300000 {
		return ErrStale
	}
	tx, err := my.box.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, ids := range [][]string{s.Expire, s.DeletePaused, s.DeleteEvents} {
		if len(ids) == 0 {
			continue
		}
		if len(ids) > len(my.groups[i]) {
			return ErrStale
		}
		wanted := make(map[string]bool, len(ids))
		for _, id := range ids {
			wanted[id] = true
		}
		args := make([]any, 2, 2+4*len(ids))
		args[0], args[1] = owner, my.bound(i)
		for _, c := range my.groups[i] {
			if wanted[c.id] {
				args = append(args, c.id, c.key, c.revision, c.stamp)
			}
		}
		if len(args) != 2+4*len(ids) {
			return ErrStale
		}
		query := my.box.cleanup[i].write + catalog.BindRows(my.box.d, len(ids), 4, 2) + ")"
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n != int64(len(ids)) {
			return ErrStale
		}
	}
	return tx.Commit()
}
