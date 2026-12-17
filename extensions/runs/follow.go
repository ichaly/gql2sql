package runs

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// rand.Text uses base32 without hyphens. One decision has one distinct turn.
const followPrefix = "follow-"

// Continue applies the decision and queues its committed summary as the
// next prompt. The host must recover the original thread from trusted state.
// A busy or foreign thread rolls back the approved operation as well.
func (my *Threads) Continue(ctx context.Context, id, thread string, ttl time.Duration, check CheckOrigin, apply func(context.Context, *sql.Tx, Proposal) (string, error)) error {
	if thread == "" || apply == nil || ttl < time.Second {
		return ErrInactive
	}
	return my.store.Apply(ctx, id, check, func(ctx context.Context, tx *sql.Tx, p Proposal) (string, error) {
		owner := p.Owner
		summary, err := apply(ctx, tx, p)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(summary) == "" {
			return "", ErrInactive
		}
		_, err = my.enqueue(ctx, tx, owner, thread, followPrefix+id, summary, ttl)
		return summary, err
	})
}

// Followups lists unclaimed turns. Restart the scan after the last page.
func (my *Threads) Followups(ctx context.Context, after string, limit int) ([]string, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInactive
	}
	s := my.store
	b := s.d.Bind
	return s.ids(ctx, "SELECT id FROM "+s.runs+" WHERE state='queued' AND id LIKE '"+followPrefix+"%' AND lease_until>"+b(1)+" AND id>"+b(2)+" ORDER BY id LIMIT "+b(3), time.Now().UnixMilli(), after, limit)
}

type Followup struct {
	Turn
	Owner, ProposalID, Summary string
	Origin                     *Origin
}

// Follow claims a committed follow-up once. Reauthorize in both callbacks.
// Generate outside the transaction without side effects. Persist local
// notifications or an outbox entry in the same transaction as the answer.
func (my *Threads) Follow(ctx context.Context, id string, ttl time.Duration, generate func(context.Context, Followup) (string, error), notify func(context.Context, *sql.Tx, Followup, string) error) error {
	parent, ok := strings.CutPrefix(id, followPrefix)
	if !ok || parent == "" || generate == nil || notify == nil {
		return ErrInactive
	}
	s := my.store
	b := s.d.Bind
	f := Followup{Turn: Turn{RunID: id}, ProposalID: parent}
	return s.work(ctx, id, ttl, func(ctx context.Context, _ func(string) error) (string, error) {
		var kind, label string
		query := "SELECT c.owner_ref,c.thread_id,l.kind,l.body,a.body FROM " + s.runs + " c JOIN " + s.runs + " p ON p.owner_ref=c.owner_ref AND p.id=" + b(1) + " JOIN " + s.events + " l ON l.run_id=p.id AND l.revision=1 JOIN " + s.events + " a ON a.run_id=p.id AND a.revision=p.revision WHERE c.id=" + b(2) + " AND p.state='result' AND c.state='running'"
		if err := s.db.QueryRowContext(ctx, query, parent, id).Scan(&f.Owner, &f.ThreadID, &kind, &label, &f.Summary); err != nil {
			return "", err
		}
		_, origin, err := source(kind, label)
		if err != nil {
			return "", err
		}
		f.Origin = origin
		answer, err := generate(ctx, f)
		if err == nil && strings.TrimSpace(answer) == "" {
			return "", ErrInactive
		}
		return answer, err
	}, func(ctx context.Context, body string) error {
		err := my.completeFollowup(ctx, f, body, notify)
		if err == nil {
			return nil
		}
		// The worker has stopped. A failed local commit can be retried while
		// the lease is still valid. Never reopen a completed or cancelled turn.
		_, retry := s.db.ExecContext(ctx, "UPDATE "+s.runs+" SET state='queued' WHERE id="+b(1)+" AND state='running' AND lease_until>"+b(2), id, time.Now().UnixMilli())
		return errors.Join(err, retry)
	})
}

func (my *Threads) completeFollowup(ctx context.Context, f Followup, body string, notify func(context.Context, *sql.Tx, Followup, string) error) error {
	s, id := my.store, f.RunID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.append(ctx, tx, id, body, s.finish, "result", id, time.Now().UnixMilli()); err != nil {
		return err
	}
	var state string
	if err := tx.QueryRowContext(ctx, "SELECT state FROM "+s.runs+" WHERE id="+s.d.Bind(1), id).Scan(&state); err != nil {
		return err
	}
	if state == "result" {
		if err := notify(ctx, tx, f, body); err != nil {
			return err
		}
	}
	return tx.Commit()
}
