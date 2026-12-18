package watch

import (
	"context"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

type cleanupQuery struct{ read, write string }

type cleanupPlan struct {
	groups [4]cleanupQuery
	byAge  cleanupQuery
}

func cleanupQueries(d catalog.Dialect, rules, events string) cleanupPlan {
	makeQuery := func(table, action, keys, condition string) cleanupQuery {
		where := " WHERE owner_ref=" + d.Bind(1) + " AND " + condition + d.Bind(2)
		return cleanupQuery{
			"SELECT owner_ref," + keys + " FROM " + table + where + " ORDER BY id LIMIT 200",
			action + where + " AND (" + keys + ") IN (",
		}
	}
	const ruleKeys = "id,fence,revision,updated_at"
	const eventKeys = "id,watch_id,revision,created_at"
	const terminal = "delivery_status IN ('delivered','failed','digested','suppressed','flow_failed') AND retry_at IS NULL AND digest_at IS NULL"
	attached := "EXISTS (SELECT 1 FROM " + rules + " r WHERE r.owner_ref=" + events + ".owner_ref AND r.id=" + events + ".watch_id)"
	// Only the count limit needs a window. MySQL materializes the ranked
	// subquery, so the same predicate can also guard the DELETE.
	ranked := " FROM (SELECT owner_ref," + eventKeys + ",ROW_NUMBER() OVER (PARTITION BY watch_id ORDER BY created_at DESC,revision DESC,is_digest DESC) AS rn FROM " + events +
		" WHERE owner_ref=" + d.Bind(1) + " AND " + terminal + " AND " + attached + ") ranked WHERE created_at<" + d.Bind(2) + " OR rn>" + d.Bind(3)
	remove := "DELETE FROM " + events
	return cleanupPlan{
		byAge: makeQuery(events, remove, eventKeys, terminal+" AND "+attached+" AND created_at<"),
		groups: [4]cleanupQuery{
			makeQuery(rules, "UPDATE "+rules+" SET state='expired'", ruleKeys, "state='active' AND expires_at<="),
			makeQuery(rules, "DELETE FROM "+rules, ruleKeys, "state='paused' AND expires_at IS NULL AND updated_at<"),
			makeQuery(events, remove, eventKeys, "NOT "+attached+" AND created_at<"),
			{"SELECT owner_ref," + eventKeys + ranked + " ORDER BY created_at,id LIMIT 200",
				remove + " WHERE " + terminal + " AND (owner_ref,id) IN (SELECT owner_ref,id" + ranked + ") AND (" + eventKeys + ") IN ("},
		},
	}
}

type candidate struct {
	id, key         string
	revision, stamp int64
}

// CleanupPolicy separates inactive rules and orphaned events from completed
// history. Zero values disable the corresponding retention criterion.
type CleanupPolicy struct {
	InactiveBefore, HistoryBefore time.Time
	MaxEventsPerWatch             int
}

// Cleanup is a short-lived host-side preview. Keep it private to the requesting
// identity. Each group contains at most 200 items.
type Cleanup struct {
	box    *Inbox
	owner  string
	at     int64
	policy CleanupPolicy
	groups [4][]candidate
}

// Selection identifies individual rows within one preview.
type Selection struct{ Expire, DeletePaused, DeleteEvents, TrimHistory []string }

func (my *Inbox) Preview(ctx context.Context, owner string, policy CleanupPolicy) (*Cleanup, error) {
	now := time.Now()
	if owner == "" || policy.InactiveBefore.After(now) || policy.HistoryBefore.After(now) || policy.MaxEventsPerWatch < 0 {
		return nil, ErrStale
	}
	p := &Cleanup{box: my, owner: owner, at: now.UnixMilli(), policy: policy}
	for i := range p.groups {
		q, args := p.query(i)
		if args == nil {
			continue
		}
		rows, err := my.db.QueryContext(ctx, q.read, args...)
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

func (my *Cleanup) query(i int) (cleanupQuery, []any) {
	q := my.box.cleanup.groups[i]
	switch i {
	case 0:
		return q, []any{my.owner, my.at}
	case 1, 2:
		if !my.policy.InactiveBefore.IsZero() {
			return q, []any{my.owner, my.policy.InactiveBefore.UnixMilli()}
		}
	case 3:
		var cutoff any
		if t := my.policy.HistoryBefore; !t.IsZero() {
			cutoff = t.UnixMilli()
		}
		if n := my.policy.MaxEventsPerWatch; n > 0 {
			return q, []any{my.owner, cutoff, n}
		}
		if cutoff != nil {
			return my.box.cleanup.byAge, []any{my.owner, cutoff}
		}
	}
	return q, nil
}

func (my *Cleanup) Candidates() Selection {
	var s Selection
	for i, ids := range []*[]string{&s.Expire, &s.DeletePaused, &s.DeleteEvents, &s.TrimHistory} {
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
	for i, ids := range [][]string{s.Expire, s.DeletePaused, s.DeleteEvents, s.TrimHistory} {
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
		q, base := my.query(i)
		args := make([]any, len(base), len(base)+4*len(ids))
		copy(args, base)
		for _, c := range my.groups[i] {
			if wanted[c.id] {
				args = append(args, c.id, c.key, c.revision, c.stamp)
			}
		}
		if len(args) != len(base)+4*len(ids) {
			return ErrStale
		}
		query := q.write + catalog.BindRows(my.box.d, len(ids), 4, len(base)) + ")"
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
