package watch

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"gitee.com/ichaly/gql2sql/extensions/runs"
)

// Lock the original event and its current rule for the entire transaction.
// An action must include the effective flow in its hash (see Revise).
func (my *Inbox) origin(ctx context.Context, tx *sql.Tx, owner string, o runs.Origin, status string) (action, fence string, receipt []byte, err error) {
	if my.lockOrigin == "" || o.Kind != "watch" || tx == nil {
		return "", "", nil, ErrStale
	}
	err = tx.QueryRowContext(ctx, my.lockOrigin, o.EventID, owner, o.ID, o.Revision, status, time.Now().UnixMilli()).Scan(&action, &fence, &receipt)
	if err == sql.ErrNoRows {
		err = ErrStale
	}
	return
}

// BindOrigin transfers a leased event to a durable proposal. Delivered means
// the handoff committed, not that the proposed write has been approved.
func (my Delivery) BindOrigin(ctx context.Context, tx *sql.Tx, owner, run string) (runs.Origin, error) {
	if my.box == nil || my.Owner != owner || my.ID != my.lease.ID || my.fence == "" || run == "" || !time.Now().Before(my.Deadline()) {
		return runs.Origin{}, ErrStale
	}
	o := runs.Origin{Kind: "watch", ID: my.WatchID, EventID: my.ID, Revision: my.Revision}
	_, fence, _, err := my.box.origin(ctx, tx, owner, o, "pending")
	if err != nil {
		return runs.Origin{}, err
	}
	if fence != my.fence {
		return runs.Origin{}, ErrStale
	}
	err = my.Complete(ctx, tx, true, 1, map[string]any{"runId": run, "version": digestHex([]byte(fence))})
	return o, err
}

// CheckOrigin rechecks the approval, original handoff and live action before
// any host write. A revoked and later reapproved rule has a new fence.
func (my *Inbox) CheckOrigin(resolve ResolveAction) runs.CheckOrigin {
	return func(ctx context.Context, tx *sql.Tx, owner, run string, o runs.Origin) error {
		action, fence, raw, err := my.origin(ctx, tx, owner, o, "delivered")
		if err != nil {
			return err
		}
		var receipt struct{ RunID, Version string }
		if resolve == nil || json.Unmarshal(raw, &receipt) != nil || receipt.RunID != run || receipt.Version != digestHex([]byte(fence)) {
			return ErrStale
		}
		actual, err := resolve(ctx, tx, owner, o.ID)
		if err != nil {
			return err
		}
		if actual != action {
			return ErrApproval
		}
		return nil
	}
}
