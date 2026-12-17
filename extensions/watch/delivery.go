package watch

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/outbox"
)

// ActionHash binds the reviewed subscription, effective action settings and
// exact source. Resolve registered documents before hashing. Do not include
// transient cursor positions or credentials.
func (my Definition) ActionHash(source string, settings map[string]any) (string, error) {
	if my.Document == "" || source == "" {
		return "", errors.New("missing action source")
	}
	if my.Absence.Window < 0 {
		return "", errWindow
	}
	my.Absence = my.Absence.normalized()
	data, err := json.Marshal([]any{my, source, settings})
	if err != nil {
		return "", err
	}
	return digestHex(data), nil
}

var ErrApproval = errors.New("watch action requires approval")

// ResolveAction returns the freshly computed hash of the exact action that
// will run. Return an empty string only for inbox-only events.
type ResolveAction func(ctx context.Context, r engine.Runner, owner, watchID string) (string, error)

// Keep resolver failures (including sql.ErrNoRows) distinct from queue state.
type resolveError struct{ error }

func (my resolveError) Unwrap() error { return my.error }

// Delivery is one leased event. Use ID as the downstream idempotency key.
// The payload may be a truncated preview. Reauthorize as Owner before dispatch.
type Delivery struct {
	Verdict, Severity, Summary string
	ID, Owner, WatchID         string
	Revision                   int64
	Data                       json.RawMessage
	Truncated                  bool
	fence                      string
	box                        *Inbox
	lease                      outbox.Lease[string]
}

func (my Delivery) Deadline() time.Time { return time.Unix(my.lease.Until, 0) }

// Take is for a trusted queue worker across all owners. sql.ErrNoRows means
// empty. A nonzero retry time means no work is due yet. An unfinished event
// becomes eligible again when its lease expires.
func (my *Inbox) Take(ctx context.Context, ttl time.Duration, resolve ResolveAction) (Delivery, int64, error) {
	lease, retry, err := my.queue.Take(ctx, ttl)
	if err != nil || retry != 0 {
		return Delivery{}, retry, err
	}
	item := Delivery{ID: lease.ID, box: my, lease: lease}
	var raw []byte
	var event string
	var allowed int
	var current, approved sql.NullString
	err = my.db.QueryRowContext(ctx, my.readDelivery, lease.ID, lease.Until).Scan(&item.Owner, &item.WatchID, &item.Revision, &raw, &item.Truncated, &item.Verdict, &item.Severity, &item.Summary, &event, &current, &allowed, &approved, &item.fence)
	if err == sql.ErrNoRows || err == nil && !time.Now().Before(item.Deadline()) {
		return Delivery{}, 0, ErrStale
	}
	if err != nil {
		return Delivery{}, 0, err
	}
	if allowed < 0 {
		if err := item.finish(ctx, my.db, "suppressed", 0, map[string]any{"status": "paused"}); err != nil {
			return Delivery{}, 0, err
		}
		return Delivery{}, 0, ErrStale
	}
	if !current.Valid || allowed == 0 || event != current.String || event != "" && (event != approved.String || resolve == nil) {
		return item.reject(ctx, current.Valid)
	}
	if resolve != nil {
		call, cancel := context.WithDeadline(ctx, item.Deadline())
		actual, err := resolve(call, my.db, item.Owner, item.WatchID)
		cancel()
		if err != nil {
			return Delivery{}, 0, resolveError{err}
		}
		if actual != event {
			return item.reject(ctx, true)
		}
	}
	if !time.Now().Before(item.Deadline()) {
		return Delivery{}, 0, ErrStale
	}
	item.Data = raw
	return item, 0, nil
}

func (my Delivery) reject(ctx context.Context, exists bool) (Delivery, int64, error) {
	status, reason := "approval_required", ErrApproval
	if !exists {
		status, reason = "failed", ErrStale
	}
	if err := my.finish(ctx, my.box.db, status, 0, map[string]any{"status": status}); err != nil {
		return Delivery{}, 0, err
	}
	return Delivery{}, 0, reason
}

// Complete records a terminal result on the host runner for this database.
// Use the action runner to commit a local workflow and receipt together.
// Leave transient failures uncompleted for redelivery.
// Only include non-sensitive metadata in the receipt.
func (my Delivery) Complete(ctx context.Context, r engine.Runner, delivered bool, attempts int, receipt map[string]any) error {
	status := "failed"
	if delivered {
		status = "delivered"
	}
	return my.finish(ctx, r, status, attempts, receipt)
}

func (my Delivery) finish(ctx context.Context, r engine.Runner, status string, attempts int, receipt map[string]any) error {
	if my.box == nil || !time.Now().Before(my.Deadline()) {
		return ErrStale
	}
	if r == nil || attempts < 0 || receipt == nil {
		return errors.New("invalid delivery receipt")
	}
	raw, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	query := my.box.complete
	if status == "delivered" {
		query += my.box.approved
	}
	return oneRow(r.ExecContext(ctx, query, status, attempts, string(raw), time.Now().UnixMilli(), my.lease.ID, my.lease.Until))
}
