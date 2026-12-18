package runs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"time"
)

// Rule binds a single host-selected, transaction-safe operation. Write must
// reauthorize and return exactly one public row per changed target, including
// its stable key. Never use a projection that hides changes or nested writes.
type Rule struct {
	Action, Resource string
	MaxRows          int
	Write            func(context.Context, *sql.Tx) ([]any, error)
	Notify           func(context.Context, *sql.Tx, Change) error
}

// Change names the operation independently of any generated text.
// An empty DecidedBy means that the preview still needs a human decision.
type Change struct {
	RunID     string `json:"-"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	Rows      int    `json:"rows"`
	DecidedBy string `json:"decidedBy,omitempty"`
}

// Submit executes the bound operation once. A positive limit permits an
// automatic commit within the cap. Zero always rolls back and requests review.
// The caller must revalidate the exact preview in Apply after manual approval.
func (my *Store) Submit(ctx context.Context, owner, slot string, ttl time.Duration, rule Rule) (Change, error) {
	if owner == "" || slot == "" || ttl < time.Second || rule.MaxRows < 0 || rule.Action == "" || rule.Resource == "" || rule.Write == nil {
		return Change{}, ErrInactive
	}
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return Change{}, err
	}
	defer tx.Rollback()
	rows, err := rule.Write(ctx, tx)
	if err != nil {
		return Change{}, err
	}
	if len(rows) == 0 {
		return Change{}, ErrInactive
	}
	preview, err := json.Marshal(rows)
	if err != nil {
		return Change{}, err
	}
	change := Change{Action: rule.Action, Resource: rule.Resource, Rows: len(rows)}
	automatic := change.Rows <= rule.MaxRows
	if automatic {
		change.DecidedBy = "autonomy:" + rule.Action + ":" + rule.Resource
	}
	label, err := json.Marshal(change)
	if err != nil {
		return Change{}, err
	}
	if !automatic {
		if err := tx.Rollback(); err != nil {
			return Change{}, err
		}
		change.RunID, err = my.Propose(ctx, owner, slot, string(label), string(preview), ttl, nil)
		if err != nil {
			return Change{}, err
		}
		return change, nil
	}
	change.RunID = rand.Text()
	deadline := time.Now().Add(ttl).UnixMilli()
	if err := changed(tx.ExecContext(ctx, my.automatic, change.RunID, owner, slot, deadline)); err != nil {
		return Change{}, err
	}
	if _, err := tx.ExecContext(ctx, my.firstPair, change.RunID, "run", string(label), change.RunID, "result", string(preview)); err != nil {
		return Change{}, err
	}
	if rule.Notify != nil {
		if err := rule.Notify(ctx, tx, change); err != nil {
			return Change{}, err
		}
	}
	if err := changed(tx.ExecContext(ctx, my.finish, "result", change.RunID, time.Now().UnixMilli())); err != nil {
		return Change{}, err
	}
	if err := tx.Commit(); err != nil {
		return Change{}, err
	}
	return change, nil
}
