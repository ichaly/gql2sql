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
	cleanup                                                 [3]cleanupQuery
	limit                                                   int
	rules, samples, load, advance, insert, terminal, active string
	digest                                                  digestQueries
	queue                                                   outbox.Queue[string]
	readDelivery, complete, approved                        string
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
	base := "INSERT INTO " + e + "(id,owner_ref,watch_id,revision,data_hash,data_json,data_truncated,created_at,action_hash,delivery_status,retry_at,seen) SELECT " +
		b(1) + ",owner_ref,id,revision,data_hash," + b(2) + "," + b(3) + ",updated_at,action_hash,"
	return &Inbox{db: db, d: d, rules: r, cleanup: cleanupQueries(d, r, e), limit: limit,
		active:       "SELECT owner_ref,id,fence FROM " + r + " WHERE state='active' AND " + eligible + " AND action_hash=" + b(1) + " AND flow_hash=" + b(2) + " AND (expires_at IS NULL OR expires_at>" + b(3) + ") ORDER BY id",
		samples:      "SELECT owner_ref,watch_id,data_json FROM " + e + " WHERE owner_ref=" + b(1) + " AND watch_id=" + b(2) + " AND data_truncated=FALSE AND is_digest=FALSE ORDER BY created_at DESC,revision DESC LIMIT " + b(3),
		digest:       digestSQL(d, r, e, eligible),
		queue:        outbox.New[string](db, d, events, "id"),
		readDelivery: "SELECT e.owner_ref,e.watch_id,e.revision,e.data_json,e.data_truncated,e.action_hash,r.action_hash,CASE WHEN r.flow_hash='' OR r.flow_hash=r.approved_flow_hash THEN 1 ELSE 0 END,r.approved_hash FROM " + e + " e LEFT JOIN " + r + " r ON r.id=e.watch_id AND r.owner_ref=e.owner_ref WHERE e.id=" + b(1) + " AND e.retry_at=" + b(2) + " AND e.delivery_status='pending'",
		approved:     " AND EXISTS (SELECT 1 FROM " + r + " r WHERE r.id=" + e + ".watch_id AND r.owner_ref=" + e + ".owner_ref AND r.action_hash=" + e + ".action_hash AND " + eligible + ")",
		complete:     "UPDATE " + e + " SET retry_at=NULL, delivery_status=" + b(1) + ", delivery_attempts=delivery_attempts+" + b(2) + ", receipt_json=" + b(3) + ", completed_at=" + b(4) + " WHERE id=" + b(5) + " AND retry_at=" + b(6) + " AND delivery_status='pending'",
		load:         "SELECT owner_ref,id,fence,revision,data_hash,cursor_value FROM " + r + " WHERE owner_ref=" + b(1) + " AND id=" + b(2) + enabled + " AND (expires_at IS NULL OR expires_at>" + b(3) + ")",
		advance:      "UPDATE " + r + " SET data_hash=" + b(1) + ",cursor_value=" + b(2) + ",revision=revision+1,last_error=NULL,updated_at=" + b(3) + " WHERE owner_ref=" + b(4) + " AND id=" + b(5) + " AND fence=" + b(6) + " AND revision=" + b(7) + enabled + " AND (expires_at IS NULL OR expires_at>" + b(8) + ")",
		insert:       base + "CASE WHEN " + eligible + " THEN 'pending' ELSE 'approval_required' END,CASE WHEN " + eligible + " THEN CAST(" + b(4) + " AS DECIMAL(19,0)) END,FALSE FROM " + r + " WHERE owner_ref=" + b(5) + " AND id=" + b(6),
		terminal:     base + b(4) + ",NULL," + b(5) + " FROM " + r + " WHERE owner_ref=" + b(6) + " AND id=" + b(7),
	}, nil
}

// Position is immutable. Keep the returned position only after Record succeeds.
type Position struct {
	inbox                          *Inbox
	owner, id, fence, hash, cursor string
	revision                       int64
}

func (my Position) Cursor() string { return my.cursor }

// Load binds a worker to its own lease. Do not acquire a replacement worker's
// fence from the live row when retrying an old delivery.
func (my *Inbox) Load(ctx context.Context, owner, id, fence string) (Position, error) {
	if owner == "" || id == "" || fence == "" {
		return Position{}, ErrStale
	}
	p := Position{inbox: my}
	err := my.db.QueryRowContext(ctx, my.load, owner, id, time.Now().UnixMilli()).Scan(&p.owner, &p.id, &p.fence, &p.revision, &p.hash, &p.cursor)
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
		return my, false, nil
	}
	store := my.inbox
	data, truncated := snapshot(raw, store.limit)
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return my, false, err
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	if err := oneRow(tx.ExecContext(ctx, store.advance, hash, cursor, now, my.owner, my.id, my.fence, my.revision, now)); err != nil {
		return my, false, err
	}
	// Keep the queue's (retry_at, id) index chronological within each second.
	eventID := strconv.FormatInt(now, 10) + rand.Text()
	if frame.Outcome != Deliver {
		status := "suppressed"
		if frame.Outcome == FlowFailed {
			status = "flow_failed"
		}
		err = oneRow(tx.ExecContext(ctx, store.terminal, eventID, data, truncated, status, frame.Outcome == Suppressed, my.owner, my.id))
	} else if frame.Window > 0 {
		ms := frame.Window.Milliseconds()
		err = oneRow(tx.ExecContext(ctx, store.digest.queue, eventID, data, truncated, now+ms, ms, level(frame.Severity), frame.Summary, my.owner, my.id))
	} else {
		err = oneRow(tx.ExecContext(ctx, store.insert, eventID, data, truncated, now/1000, my.owner, my.id))
	}
	if err != nil {
		return my, false, err
	}
	if err = tx.Commit(); err != nil {
		return my, false, err
	}
	my.hash, my.cursor = hash, cursor
	my.revision++
	return my, true, nil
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
