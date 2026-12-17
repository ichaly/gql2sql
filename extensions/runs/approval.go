package runs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"time"
)

// Ask pauses one running worker. The heartbeat continues while waiting for
// a decision, without holding a connection or transaction across polls.
func (my *Store) Ask(ctx context.Context, id, body string) (bool, error) {
	if body == "" {
		return false, ErrInactive
	}
	if err := my.write(ctx, id, body, my.ask, id, time.Now().UnixMilli()); err != nil {
		return false, err
	}
	delay := 100 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(delay):
		}
		var state string
		if err := my.db.QueryRowContext(ctx, my.decision, id, time.Now().UnixMilli()).Scan(&state); err != nil {
			return false, err
		}
		switch state {
		case "asking":
			delay = min(delay*2, time.Second)
		case "approved", "denied":
			if err := changed(my.db.ExecContext(ctx, my.resume, id, time.Now().UnixMilli(), state)); err != nil {
				return false, err
			}
			return state == "approved", nil
		default:
			return false, ErrInactive
		}
	}
}

// Decide atomically consumes the exact question revision once. Authorization
// belongs to the caller, ownership and freshness are enforced by the store.
func (my *Store) Decide(ctx context.Context, owner, id string, revision int64, allow bool) error {
	held, state := "refused", "denied"
	if allow {
		held, state = "ready", "approved"
	}
	return my.write(ctx, id, "", my.decide, held, state, id, time.Now().UnixMilli(), owner, revision)
}

// Propose holds one transaction-safe operation without a running worker.
// Label and preview are public, immutable event bodies. The deadline includes
// the time needed to process the decision. No heartbeat extends it.
func (my *Store) Propose(ctx context.Context, owner, slot, label, preview string, ttl time.Duration) (string, error) {
	if owner == "" || slot == "" || label == "" || preview == "" || ttl < time.Second {
		return "", ErrInactive
	}
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id := rand.Text()
	if err := changed(tx.ExecContext(ctx, my.hold, id, owner, slot, time.Now().Add(ttl).UnixMilli())); err != nil {
		return "", err
	}
	if _, err := tx.ExecContext(ctx, my.questions, id, label, id, preview); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

// Ready lists decided proposals for trusted workers. Restart from the empty
// boundary after the last page to pick up earlier IDs decided during the scan.
func (my *Store) Ready(ctx context.Context, after string, limit int) ([]string, error) {
	if limit < 1 || limit > 200 {
		return nil, ErrInactive
	}
	return my.ids(ctx, my.ready, time.Now().UnixMilli(), after, limit)
}

type Proposal struct{ Owner, Label, Preview string }

// Apply serializes workers on the run row. Only approved decisions invoke
// apply. Reauthorize inside the callback and use the given transaction for
// all effects. Errors roll back the claim and writes together for retry.
func (my *Store) Apply(ctx context.Context, id string, apply func(context.Context, *sql.Tx, Proposal) (string, error)) error {
	if apply == nil {
		return ErrInactive
	}
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := changed(tx.ExecContext(ctx, my.take, id, time.Now().UnixMilli())); err != nil {
		return err
	}
	var p Proposal
	var decision, body string
	if err := tx.QueryRowContext(ctx, my.proposal, id).Scan(&p.Owner, &p.Label, &p.Preview, &decision); err != nil {
		return err
	}
	switch decision {
	case "approved":
		body, err = apply(ctx, tx, p)
		if err != nil {
			return err
		}
	case "denied":
	default:
		return ErrInactive
	}
	if err := my.append(ctx, tx, id, body, my.finish, "result", id, time.Now().UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}
