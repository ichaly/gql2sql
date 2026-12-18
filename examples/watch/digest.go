package watch

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"gitee.com/ichaly/gql2sql/catalog"
)

// FlowOutcome distinguishes non-deliverable events from regular frames.
type FlowOutcome uint8

const (
	Deliver FlowOutcome = iota
	Suppressed
	FlowFailed
)

// Frame describes a successful observation. A zero Window requests immediate delivery.
type Frame struct {
	Outcome           FlowOutcome
	Cursor            string
	Window            time.Duration
	Severity, Summary string
}

// Normalize validates the frame and canonicalizes its digest severity.
func (my *Frame) Normalize() error {
	if my.Outcome > FlowFailed || my.Outcome != Deliver && (my.Window != 0 || my.Severity != "" || my.Summary != "") {
		return errors.New("invalid flow outcome")
	}
	if my.Window != 0 && (my.Window < time.Minute || my.Window > 7*24*time.Hour || my.Window%time.Millisecond != 0) {
		return errors.New("invalid digest window")
	}
	if my.Severity == "" && my.Summary == "" {
		if my.Window != 0 {
			my.Severity = "info"
		}
		return nil
	}
	if my.Window != 0 { // Normalize the existing digest level before storing it.
		my.Severity = strings.ToLower(strings.TrimSpace(my.Severity))
		if my.Severity == "warning" {
			my.Severity = "warn"
		}
	}
	switch my.Severity {
	case "info", "warn", "critical":
	default:
		return errors.New("invalid flow severity")
	}
	if len(my.Summary) > 280*utf8.UTFMax || !utf8.ValidString(my.Summary) || utf8.RuneCountInString(my.Summary) > 280 || strings.TrimSpace(my.Summary) == "" {
		return errors.New("invalid flow summary")
	}
	return nil
}

type digestQueries struct{ queue, due, members, mark, emit string }

func digestSQL(d catalog.Dialect, r, e, eligible string) digestQueries {
	b := d.Bind
	group := func(i int) string {
		return " WHERE owner_ref=" + b(i) + " AND watch_id=" + b(i+1) + " AND delivery_status='digest_queued'" +
			" AND window_ms=" + b(i+2) + " AND action_hash=" + b(i+3)
	}
	return digestQueries{
		queue: "INSERT INTO " + e + "(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at,action_hash,delivery_status,retry_at,seen,digest_at,window_ms,severity,summary)" +
			" SELECT " + b(1) + ",owner_ref,id,revision,data_hash," + b(2) + "," + b(3) + ",updated_at,action_hash" +
			",CASE WHEN " + eligible + " THEN 'digest_queued' ELSE 'approval_required' END,NULL" +
			",CASE WHEN " + eligible + " THEN TRUE ELSE FALSE END" +
			",CASE WHEN " + eligible + " THEN CAST(" + b(4) + " AS DECIMAL(19,0)) END," + b(5) + "," + b(6) + "," + b(7) + " FROM " + r + " WHERE owner_ref=" + b(8) + " AND id=" + b(9),
		due: "SELECT e.id,e.owner_ref,e.watch_id,e.window_ms,e.action_hash" +
			" FROM " + e + " e" +
			" JOIN " + r + " r ON r.id=e.watch_id AND r.owner_ref=e.owner_ref" +
			" WHERE e.digest_at<=" + b(1) + " AND e.delivery_status='digest_queued' ORDER BY e.digest_at,e.id LIMIT 1",
		members: "SELECT id,revision,created_at,severity,summary" +
			" FROM " + e + group(1) + " ORDER BY created_at,revision",
		mark: "UPDATE " + e + " SET delivery_status='digested',digest_at=NULL,receipt_json=" + b(1) + ",completed_at=" + b(2) + group(3) + " AND revision<=" + b(7),
		emit: "INSERT INTO " + e + "(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at,action_hash,delivery_status,retry_at,is_digest,severity,window_ms)" +
			" SELECT " + b(1) + ",owner_ref,id," + b(2) + "," + b(3) + "," + b(4) + "," + b(5) + "," + b(6) + "," + b(7) + ",CASE WHEN " + eligible + " AND action_hash=" + b(8) + " THEN 'pending' ELSE 'approval_required' END" +
			",CASE WHEN " + eligible + " AND action_hash=" + b(9) + " THEN CAST(" + b(10) + " AS DECIMAL(19,0)) END,TRUE," + b(11) + "," + b(12) + " FROM " + r + " WHERE owner_ref=" + b(13) + " AND id=" + b(14),
	}
}

type digestEntry struct {
	Created  int64  `json:"createdAt"`
	ID       string `json:"id"`
	Severity string `json:"severity"`
	Summary  string `json:"summary"`
}

// FlushDigest merges one due group. Call until sql.ErrNoRows. Concurrent
// workers may lose the conditional update and receive ErrStale.
func (my *Inbox) FlushDigest(ctx context.Context) (string, error) {
	now := time.Now().UnixMilli()
	var first, owner, id, action string
	var ms int64
	q := my.digest
	if err := my.db.QueryRowContext(ctx, q.due, now).Scan(&first, &owner, &id, &ms, &action); err != nil {
		return "", err
	}
	rows, err := my.db.QueryContext(ctx, q.members, owner, id, ms, action)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	entries := make([]digestEntry, 0, 50)
	var ids []string
	var rev, from, to int64
	highest := "info"
	for rows.Next() {
		var entry digestEntry
		var n int64
		if err := rows.Scan(&entry.ID, &n, &entry.Created, &entry.Severity, &entry.Summary); err != nil {
			return "", err
		}
		rev = max(rev, n)
		if len(ids) == 0 {
			from = entry.Created
		}
		to = entry.Created
		ids = append(ids, entry.ID)
		if entry.Severity == "critical" || highest == "info" {
			highest = entry.Severity
		}
		if len(entries) < 50 {
			entry.Summary = strings.TrimSpace(entry.Summary)
			entries = append(entries, entry)
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	if !slices.Contains(ids, first) {
		return "", ErrStale
	}
	slices.Sort(ids)
	data, err := json.Marshal(map[string]any{"kind": "digest", "windowMs": ms, "count": len(ids), "maxSeverity": highest, "from": from, "to": to, "events": entries, "eventIds": ids})
	if err != nil {
		return "", err
	}
	hash := digestHex(data)
	event := "d" + hash[:39]
	body, truncated := snapshot(data, my.limit)
	receipt := `{"digestEventId":"` + event + `"}`
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// A revision bound keeps frames arriving after the read in the next batch.
	result, err := tx.ExecContext(ctx, q.mark, receipt, now, owner, id, ms, action, rev)
	if err != nil {
		return "", err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return "", err
	}
	if count != int64(len(ids)) {
		return "", ErrStale
	}
	if err := oneRow(tx.ExecContext(ctx, q.emit, event, rev, hash, body, truncated, now, action, action, action, now/1000, highest, ms, owner, id)); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return event, nil
}
