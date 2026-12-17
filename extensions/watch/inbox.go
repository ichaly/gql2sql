package watch

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"
	"unicode/utf8"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/outbox"
	gql "github.com/gql-go/graphql"
)

// Inbox persists a subscription position and its pending events atomically.
// The host owns migrations, authorization and assignment of a fresh fence
// whenever a definition changes, is recreated or moves to another worker.
type Inbox struct {
	db                                                      *sql.DB
	d                                                       catalog.Dialect
	cleanup                                                 cleanupPlan
	limit                                                   int
	rules, samples, load, advance, insert, terminal, active string
	digest                                                  digestQueries
	queue                                                   outbox.Queue[string]
	readDelivery, complete, approved, lockOrigin            string
}

var ErrStale = errors.New("watch position no longer current")

// NewInbox uses trusted physical table names. The byte limit applies to stored
// event data only. Checkpoints and hashes always describe the full result.
func NewInbox(db *sql.DB, d catalog.Dialect, rules, events string, limit int) (*Inbox, error) {
	if db == nil || d == nil || rules == "" || events == "" || rules == events || limit < 64 || limit > 65535 {
		return nil, errors.New("invalid watch inbox")
	}
	r, e := catalog.TableSQL(d, rules), catalog.TableSQL(d, events)
	b := d.Bind
	const action = "(action_hash='' OR action_hash=approved_hash)"
	const flow = "(flow_hash='' OR flow_hash=approved_flow_hash)"
	const eligible = action + " AND " + flow
	const enabled = " AND state='active' AND (flow_hash='' OR (flow_hash=approved_flow_hash AND " + action + "))"
	base := "INSERT INTO " + e + "(id,owner_ref,watch_id,revision,data_json,data_truncated,created_at,action_hash,severity,summary,data_hash,is_absence,delivery_status,retry_at,seen) SELECT " +
		b(1) + ",owner_ref,id,revision," + b(2) + "," + b(3) + ",updated_at,action_hash," + b(4) + "," + b(5) + ","
	var locked string
	if lock, ok := d.(interface{ LockRows() string }); ok {
		locked = "SELECT r.action_hash,r.fence,e.receipt_json FROM " + e + " e JOIN " + r + " r ON r.id=e.watch_id AND r.owner_ref=e.owner_ref WHERE e.id=" + b(1) + " AND e.owner_ref=" + b(2) + " AND e.watch_id=" + b(3) + " AND e.revision=" + b(4) + " AND e.delivery_status=" + b(5) + " AND r.state='active' AND (r.expires_at IS NULL OR r.expires_at>" + b(6) + ") AND r.action_hash<>'' AND e.action_hash=r.action_hash AND r.action_hash=r.approved_hash AND (r.flow_hash='' OR r.flow_hash=r.approved_flow_hash)" + lock.LockRows()
	}
	return &Inbox{db: db, lockOrigin: locked, d: d, rules: r, cleanup: cleanupQueries(d, r, e), limit: limit,
		active:       "SELECT owner_ref,id,fence FROM " + r + " WHERE state='active' AND " + eligible + " AND action_hash=" + b(1) + " AND flow_hash=" + b(2) + " AND (expires_at IS NULL OR expires_at>" + b(3) + ") AND (retry_at IS NULL OR retry_at<=" + b(4) + ") ORDER BY id",
		samples:      "SELECT owner_ref,watch_id,data_json FROM " + e + " WHERE owner_ref=" + b(1) + " AND watch_id=" + b(2) + " AND data_truncated=FALSE AND is_digest=FALSE AND is_absence=FALSE ORDER BY created_at DESC,revision DESC LIMIT " + b(3),
		digest:       digestSQL(d, r, e, eligible),
		queue:        outbox.New[string](db, d, events, "id"),
		readDelivery: "SELECT e.owner_ref,e.watch_id,e.revision,e.data_json,e.data_truncated,CASE WHEN e.is_digest THEN 'digest' ELSE 'notify' END,COALESCE(e.severity,''),COALESCE(e.summary,''),e.action_hash,r.action_hash,CASE WHEN r.state='paused' THEN -1 WHEN r.flow_hash='' OR r.flow_hash=r.approved_flow_hash THEN 1 ELSE 0 END,r.approved_hash,COALESCE(r.fence,'') FROM " + e + " e LEFT JOIN " + r + " r ON r.id=e.watch_id AND r.owner_ref=e.owner_ref WHERE e.id=" + b(1) + " AND e.retry_at=" + b(2) + " AND e.delivery_status='pending'",
		approved:     " AND EXISTS (SELECT 1 FROM " + r + " r WHERE r.id=" + e + ".watch_id AND r.owner_ref=" + e + ".owner_ref AND r.state<>'paused' AND r.action_hash=" + e + ".action_hash AND " + eligible + ")",
		complete:     "UPDATE " + e + " SET retry_at=NULL, delivery_status=" + b(1) + ", delivery_attempts=delivery_attempts+" + b(2) + ", receipt_json=" + b(3) + ", completed_at=" + b(4) + " WHERE id=" + b(5) + " AND retry_at=" + b(6) + " AND delivery_status='pending'",
		load:         "SELECT owner_ref,id,fence,revision,data_hash,cursor_value,failure_count,last_data_at,absence_at,absence_count FROM " + r + " WHERE owner_ref=" + b(1) + " AND id=" + b(2) + enabled + " AND (expires_at IS NULL OR expires_at>" + b(3) + ") AND (retry_at IS NULL OR retry_at<=" + b(4) + ")",
		advance:      "UPDATE " + r + " SET last_data_at=" + b(1) + ",absence_at=" + b(2) + ",absence_count=" + b(3) + ",data_hash=" + b(4) + ",cursor_value=" + b(5) + ",revision=revision+1,failure_count=0,retry_at=NULL,last_error=NULL,updated_at=" + b(6) + " WHERE owner_ref=" + b(7) + " AND id=" + b(8) + " AND fence=" + b(9) + " AND revision=" + b(10) + enabled + " AND (expires_at IS NULL OR expires_at>" + b(11) + ") AND failure_count=" + b(12),
		insert:       base + b(6) + "," + b(7) + ",CASE WHEN " + eligible + " THEN 'pending' ELSE 'approval_required' END,CASE WHEN " + eligible + " THEN CAST(" + b(8) + " AS DECIMAL(19,0)) END,FALSE FROM " + r + " WHERE owner_ref=" + b(9) + " AND id=" + b(10),
		terminal:     base + "data_hash,FALSE," + b(6) + ",NULL," + b(7) + " FROM " + r + " WHERE owner_ref=" + b(8) + " AND id=" + b(9),
	}, nil
}

// Position is immutable. Keep the returned position only after Record succeeds.
type Position struct {
	inbox                             *Inbox
	owner, id, fence, hash, cursor    string
	revision, lastData, absent, count int64
	failures                          int
}

func (my Position) Cursor() string { return my.cursor }

// Load binds a worker to its own lease. Do not acquire a replacement worker's
// fence from the live row when retrying an old delivery.
func (my *Inbox) Load(ctx context.Context, owner, id, fence string) (Position, error) {
	if owner == "" || id == "" || fence == "" {
		return Position{}, ErrStale
	}
	p := Position{inbox: my}
	now := time.Now().UnixMilli()
	err := my.db.QueryRowContext(ctx, my.load, owner, id, now, now).Scan(&p.owner, &p.id, &p.fence, &p.revision, &p.hash, &p.cursor, &p.failures, &p.lastData, &p.absent, &p.count)
	if err == sql.ErrNoRows || err == nil && (p.owner != owner || p.id != id || p.fence != fence) {
		return Position{}, ErrStale
	}
	if err != nil {
		return Position{}, err
	}
	return p, nil
}

// Record stores one successful GraphQL frame. For follow, supply the last
// row's cursor. For snapshots, use an empty cursor. Consecutive identical
// deliveries are skipped, but returning to a prior value is a new event.
func (my Position) Record(ctx context.Context, result *gql.Result, frame Frame) (Position, bool, error) {
	cursor := frame.Cursor
	if err := frame.validate(); err != nil {
		return my, false, err
	}
	if my.inbox == nil {
		return my, false, ErrStale
	}
	if result == nil || len(result.Errors) != 0 || result.Data == nil || my.cursor != "" && cursor == "" {
		return my, false, errors.New("invalid watch result")
	}
	if err := ctx.Err(); err != nil {
		return my, false, err
	}
	raw, err := json.Marshal(result.Data)
	if err != nil {
		return my, false, err
	}
	hash := digestHex(raw)
	if my.hash == hash && my.cursor == cursor {
		if my.failures != 0 {
			return my.recovered(ctx)
		}
		return my, false, nil
	}
	return my.record(ctx, raw, hash, frame, time.Now().UnixMilli(), false)
}

func (my Position) record(ctx context.Context, raw []byte, hash string, frame Frame, now int64, absence bool) (Position, bool, error) {
	next := my
	if absence {
		next.absent = now
		next.count++
	} else {
		next.lastData, next.absent, next.hash, next.cursor = now, 0, hash, frame.Cursor
	}
	store := my.inbox
	data, truncated := snapshot(raw, store.limit)
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return my, false, err
	}
	defer tx.Rollback()
	if err := oneRow(tx.ExecContext(ctx, store.advance, next.lastData, next.absent, next.count, next.hash, next.cursor, now, my.owner, my.id, my.fence, my.revision, now, my.failures)); err != nil {
		return my, false, err
	}
	// Keep the queue's (retry_at, id) index chronological within each second.
	eventID := strconv.FormatInt(now, 10) + rand.Text()
	if frame.Outcome != Deliver {
		status := "suppressed"
		if frame.Outcome == FlowFailed {
			status = "flow_failed"
		}
		err = oneRow(tx.ExecContext(ctx, store.terminal, eventID, data, truncated, nil, nil, status, frame.Outcome == Suppressed, my.owner, my.id))
	} else if frame.Window > 0 {
		ms := frame.Window.Milliseconds()
		err = oneRow(tx.ExecContext(ctx, store.digest.queue, eventID, data, truncated, now+ms, ms, frame.Severity, frame.Summary, my.owner, my.id))
	} else {
		err = oneRow(tx.ExecContext(ctx, store.insert, eventID, data, truncated, frame.Severity, frame.Summary, hash, absence, now/1000, my.owner, my.id))
	}
	if err != nil {
		return my, false, err
	}
	if err = tx.Commit(); err != nil {
		return my, false, err
	}
	next.failures = 0
	next.revision++
	return next, true, nil
}

func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrStale
	}
	return nil
}

func digestHex(raw []byte) string {
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func snapshot(raw []byte, limit int) (string, bool) {
	if len(raw) <= limit {
		return string(raw), false
	}
	// Preserve a valid UTF-8 prefix even when JSON quoting expands the bytes.
	for n := limit - 32; ; n /= 2 {
		for n > 0 && !utf8.RuneStart(raw[n]) {
			n--
		}
		data, _ := json.Marshal(struct {
			Truncated bool   `json:"truncated"`
			Prefix    string `json:"prefix"`
		}{true, string(raw[:n])})
		if len(data) <= limit {
			return string(data), true
		}
	}
}
