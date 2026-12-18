package runs

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"time"
)

// rand.Text uses base32 without hyphens. One decision has one distinct turn.
const followPrefix = "follow-"

type followSQL struct {
	input    string
	attempts [2]workSQL
}

func (my *Store) followSQL() followSQL {
	b := my.d.Bind
	query := "SELECT c.revision,c.owner_ref,c.thread_id,l.kind,l.body,a.body FROM " + my.runs + " c JOIN " + my.runs + " p ON p.owner_ref=c.owner_ref AND p.thread_id=c.thread_id AND p.turn_no IS NULL AND p.id=" + b(1) + " JOIN " + my.events + " l ON l.run_id=p.id AND l.revision=1 JOIN " + my.events + " a ON a.run_id=p.id AND a.revision=p.revision WHERE c.id=" + b(2) + " AND p.state='result' AND c.state='queued'"
	q := followSQL{input: query}
	for i := range q.attempts {
		guard := " AND revision=" + strconv.Itoa(i+1)
		q.attempts[i] = workSQL{claim: my.claim + guard, renew: my.renew + guard, finish: my.finish + guard}
	}
	return q
}

// Propose reserves an existing conversation for its owner until decision,
// cancellation or expiration. The proposal itself is not a chat turn.
func (my *Threads) Propose(ctx context.Context, owner, thread, label, preview string, ttl time.Duration, bind BindOrigin) (string, error) {
	return my.store.propose(ctx, my, owner, thread, label, preview, ttl, bind)
}

// Continue queues the approved summary only in the original conversation.
// Releasing the proposal slot and reserving the next turn are atomic.
func (my *Threads) Continue(ctx context.Context, id string, ttl time.Duration, check CheckOrigin, apply func(context.Context, *sql.Tx, Proposal) (string, error)) error {
	return my.store.apply(ctx, my, id, ttl, check, apply)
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
	// Fetch the immutable input before claiming. The revision fences the
	// claim, heartbeat and every terminal transition if another worker takes over.
	var revision int64
	var kind, label string
	if err := s.db.QueryRowContext(ctx, my.follow.input, parent, id).Scan(&revision, &f.Owner, &f.ThreadID, &kind, &label, &f.Summary); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrInactive
		}
		return err
	}
	r, err := source(kind, label)
	if err != nil || r.ThreadID != f.ThreadID || revision < 1 || revision > int64(len(my.follow.attempts)) {
		return ErrInactive
	}
	f.Origin = r.Origin
	q := &my.follow.attempts[revision-1]
	return s.work(ctx, id, ttl, q, func(ctx context.Context, _ func(string) error) (string, error) {
		answer, err := generate(ctx, f)
		if err == nil && strings.TrimSpace(answer) == "" {
			return "", ErrInactive
		}
		return answer, err
	}, func(ctx context.Context, body string) error {
		err := my.completeFollowup(ctx, f, body, q.finish, notify)
		if err == nil {
			return nil
		}
		// The worker has stopped. A failed local commit can be retried while
		// the lease is still valid. Never reopen a completed or cancelled turn.
		_, retry := s.db.ExecContext(ctx, "UPDATE "+s.runs+" SET state='queued' WHERE id="+b(1)+" AND state='running' AND lease_until>"+b(2)+" AND revision="+b(3), id, time.Now().UnixMilli(), revision)
		return errors.Join(err, retry)
	})
}

func (my *Threads) completeFollowup(ctx context.Context, f Followup, body, finish string, notify func(context.Context, *sql.Tx, Followup, string) error) error {
	s, id := my.store, f.RunID
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.append(ctx, tx, id, body, finish, "result", id, time.Now().UnixMilli()); err != nil {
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
