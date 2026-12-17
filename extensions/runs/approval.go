package runs

import (
	"context"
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
	state := "denied"
	if allow {
		state = "approved"
	}
	return my.write(ctx, id, "", my.decide, state, id, time.Now().UnixMilli(), owner, revision)
}
