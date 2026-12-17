package runs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

func (my *Store) commitReview(ctx context.Context, tx *sql.Tx, id string) error {
	if my.OnReview != nil {
		if err := my.OnReview(ctx, tx, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (my *Store) askWorker(ctx context.Context, id, body string) error {
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := my.append(ctx, tx, id, body, my.ask, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	return my.commitReview(ctx, tx, id)
}

// Ask pauses one running worker. The heartbeat continues while waiting for
// a decision, without holding a connection or transaction across polls.
func (my *Store) Ask(ctx context.Context, id, body string) (bool, error) {
	if body == "" {
		return false, ErrInactive
	}
	if err := my.askWorker(ctx, id, body); err != nil {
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

// Origin identifies the immutable event behind a proposal. These values
// are visible to the owner. Keep private validation data in the source.
type Origin struct {
	Kind, ID, EventID string
	Revision          int64
}

type BindOrigin func(context.Context, *sql.Tx, string, string) (Origin, error)
type CheckOrigin func(context.Context, *sql.Tx, string, string, Origin) error

type record struct {
	Label    string
	ThreadID string  `json:",omitempty"`
	Origin   *Origin `json:",omitempty"`
}

func source(kind, body string) (record, error) {
	if kind == "run" {
		return record{Label: body}, nil
	}
	var r record
	if kind != "origin" || json.Unmarshal([]byte(body), &r) != nil || r.Label == "" || r.Origin == nil && r.ThreadID == "" || r.Origin != nil && !r.Origin.valid() {
		return record{}, ErrInactive
	}
	return r, nil
}

func (my Origin) valid() bool {
	return my.Kind != "" && my.ID != "" && my.EventID != "" && my.Revision > 0
}

// Propose holds one transaction-safe operation without a running worker.
// Label and preview are public, immutable event bodies. The deadline includes
// the time needed to process the decision. No heartbeat extends it.
func (my *Store) Propose(ctx context.Context, owner, slot, label, preview string, ttl time.Duration, bind BindOrigin) (string, error) {
	return my.propose(ctx, nil, owner, slot, label, preview, ttl, bind)
}

func (my *Store) propose(ctx context.Context, threads *Threads, owner, slot, label, preview string, ttl time.Duration, bind BindOrigin) (string, error) {
	if owner == "" || slot == "" || label == "" || preview == "" || ttl < time.Second {
		return "", ErrInactive
	}
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	id := rand.Text()
	r := record{Label: label}
	until := time.Now().Add(ttl).UnixMilli()
	if threads != nil {
		r.ThreadID = slot
		err = changed(tx.ExecContext(ctx, threads.hold, id, until, owner, slot))
	} else {
		err = changed(tx.ExecContext(ctx, my.hold, id, owner, slot, until))
	}
	if err != nil {
		return "", err
	}
	kind := "run"
	if bind != nil {
		origin, err := bind(ctx, tx, owner, id)
		if err != nil {
			return "", err
		}
		if !origin.valid() {
			return "", ErrInactive
		}
		r.Origin = &origin
	}
	if threads != nil || bind != nil {
		raw, err := json.Marshal(r)
		if err != nil {
			return "", err
		}
		kind, label = "origin", string(raw)
	}
	if _, err := tx.ExecContext(ctx, my.firstPair, id, kind, label, id, "asking", preview); err != nil {
		return "", err
	}
	if err := my.commitReview(ctx, tx, id); err != nil {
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

type Proposal struct {
	Owner, Label, Preview string
	Origin                *Origin
}

// Apply serializes workers on the run row. Only approved decisions invoke
// apply. Reauthorize inside the callback and use the given transaction for
// all effects. Errors roll back the claim and writes together for retry.
func (my *Store) Apply(ctx context.Context, id string, check CheckOrigin, apply func(context.Context, *sql.Tx, Proposal) (string, error)) error {
	return my.apply(ctx, nil, id, 0, check, apply)
}

func (my *Store) apply(ctx context.Context, threads *Threads, id string, ttl time.Duration, check CheckOrigin, apply func(context.Context, *sql.Tx, Proposal) (string, error)) error {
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
	var kind, decision, body, slot string
	if err := tx.QueryRowContext(ctx, my.proposal, id).Scan(&p.Owner, &kind, &p.Label, &p.Preview, &decision, &slot); err != nil {
		return err
	}
	r, err := source(kind, p.Label)
	if err != nil || (threads != nil) != (r.ThreadID != "") || threads != nil && (r.ThreadID != slot || ttl < time.Second) {
		return ErrInactive
	}
	p.Label, p.Origin = r.Label, r.Origin
	switch decision {
	case "approved":
		if (check == nil) != (p.Origin == nil) {
			return ErrInactive
		}
		if check != nil {
			if err := check(ctx, tx, p.Owner, id, *p.Origin); err != nil {
				return err
			}
		}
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
	if threads != nil && decision == "approved" {
		if strings.TrimSpace(body) == "" {
			return ErrInactive
		}
		if _, err := threads.enqueue(ctx, tx, p.Owner, r.ThreadID, followPrefix+id, body, ttl); err != nil {
			return err
		}
	}
	return tx.Commit()
}
