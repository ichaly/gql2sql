// Package runs records finite work and its ordered events. The host owns
// authorization, task execution and the database schema.
package runs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"strings"
	"time"

	"gitee.com/ichaly/gql2sql/catalog"
)

var ErrInactive = errors.New("run unavailable")

type workSQL struct{ claim, renew, finish string }

type Store struct {
	// OnReview runs after a new question is recorded, before commit. Set it
	// before sharing the store. Return an error to roll back the question.
	OnReview func(context.Context, *sql.Tx, string) error
	workSQL
	d                                                 catalog.Dialect
	runs, events                                      string
	db                                                *sql.DB
	start, cancel, drop                               string
	appendEvent, expired, sweep, recover              string
	record, read                                      string
	ask, decide, decision, resume                     string
	hold, automatic, firstPair, ready, take, proposal string
}

// New expects a unique (owner_ref,active_key) and never reused run IDs.
// Terminal runs release the key by setting it to NULL.
func New(db *sql.DB, d catalog.Dialect, runs, events string) *Store {
	r, e, b := catalog.TableSQL(d, runs), catalog.TableSQL(d, events), d.Bind
	insert := "INSERT INTO " + r + "(id,owner_ref,active_key,lease_until,state,revision) VALUES(" + b(1) + "," + b(2) + "," + b(3) + "," + b(4)
	update := "UPDATE " + r + " SET "
	live := " WHERE id=" + b(2) + " AND lease_until>" + b(3)
	advance := "revision=revision+1"
	const working = " IN ('running','asking','approved','denied')"
	release := update + advance + ",active_key=NULL,lease_until=NULL,state="
	terminal := release + "CASE WHEN state='stopping' THEN 'cancelled' ELSE "
	return &Store{db: db, d: d, runs: r, events: e,
		workSQL: workSQL{
			claim:  update + "lease_until=" + b(1) + ",state='running'" + live + " AND state='queued'",
			renew:  update + "lease_until=" + b(1) + live + " AND state" + working,
			finish: terminal + b(1) + " END" + live + " AND (state" + working + " OR state='stopping')",
		},
		start:       insert + ",'queued',1)",
		drop:        release + "'cancelled' WHERE owner_ref=" + b(1) + " AND id=" + b(2) + " AND state IN ('queued','held','ready','refused')",
		cancel:      update + "state='stopping' WHERE owner_ref=" + b(1) + " AND id=" + b(2) + " AND state" + working,
		appendEvent: update + advance + " WHERE id=" + b(1) + " AND lease_until>" + b(2) + " AND state='running'",
		ask:         update + advance + ",state='asking' WHERE id=" + b(1) + " AND lease_until>" + b(2) + " AND state='running'",
		decide:      update + advance + ",state=CASE WHEN state='held' THEN " + b(1) + " ELSE " + b(2) + " END WHERE id=" + b(3) + " AND lease_until>" + b(4) + " AND owner_ref=" + b(5) + " AND revision=" + b(6) + " AND state IN ('asking','held')",
		hold:        insert + ",'held',2)",
		automatic:   insert + ",'running',1)",
		firstPair:   "INSERT INTO " + e + "(run_id,revision,kind,body) VALUES(" + b(1) + ",1," + b(2) + "," + b(3) + "),(" + b(4) + ",2," + b(5) + "," + b(6) + ")",
		ready:       "SELECT id FROM " + r + " WHERE state IN ('ready','refused') AND lease_until>" + b(1) + " AND id>" + b(2) + " ORDER BY id LIMIT " + b(3),
		take:        update + "state='running' WHERE id=" + b(1) + " AND lease_until>" + b(2) + " AND state IN ('ready','refused')",
		proposal:    "SELECT r.owner_ref,l.kind,l.body,q.body,a.kind,r.active_key FROM " + r + " r JOIN " + e + " l ON l.run_id=r.id AND l.revision=1 JOIN " + e + " q ON q.run_id=r.id AND q.revision=2 JOIN " + e + " a ON a.run_id=r.id AND a.revision=r.revision WHERE r.id=" + b(1),
		decision:    "SELECT state FROM " + r + " WHERE id=" + b(1) + " AND lease_until>" + b(2),
		resume:      update + "state='running' WHERE id=" + b(1) + " AND lease_until>" + b(2) + " AND state=" + b(3),
		expired:     "SELECT id FROM " + r + " WHERE lease_until<=" + b(1) + " ORDER BY lease_until,id LIMIT 200",
		recover:     update + advance + ",state='queued',lease_until=" + b(1) + " WHERE id=" + b(2) + " AND lease_until<=" + b(3) + " AND state='running' AND revision=1",
		sweep:       terminal + "'failed' END WHERE id=" + b(1) + " AND lease_until<=" + b(2),
		record:      "INSERT INTO " + e + "(run_id,revision,kind,body) SELECT id,revision,CASE state WHEN 'queued' THEN CASE WHEN revision=1 THEN 'run' ELSE 'retry' END WHEN 'running' THEN 'action' WHEN 'ready' THEN 'approved' WHEN 'refused' THEN 'denied' ELSE state END,CASE WHEN state IN ('cancelled','failed') THEN '' ELSE " + b(1) + " END FROM " + r + " WHERE id=" + b(2),
		read:        "SELECT e.revision,e.kind,CASE WHEN e.revision=" + b(1) + " THEN '' ELSE e.body END FROM " + r + " r JOIN " + e + " e ON e.run_id=r.id WHERE r.owner_ref=" + b(2) + " AND r.id=" + b(3) + " AND e.revision>=" + b(4) + " ORDER BY e.revision LIMIT " + b(5),
	}
}

func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n != 1 {
		return ErrInactive
	}
	return err
}

// write serializes revision allocation and event insertion on the run row.
func (my *Store) write(ctx context.Context, id, body, query string, args ...any) error {
	tx, err := my.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := my.append(ctx, tx, id, body, query, args...); err != nil {
		return err
	}
	return tx.Commit()
}

func (my *Store) append(ctx context.Context, tx *sql.Tx, id, body, query string, args ...any) error {
	if err := changed(tx.ExecContext(ctx, query, args...)); err != nil {
		return err
	}
	return changed(tx.ExecContext(ctx, my.record, body, id))
}

// Start reserves one active slot. Work must begin before the lease expires.
func (my *Store) Start(ctx context.Context, owner, slot, body string, ttl time.Duration) (string, error) {
	if owner == "" || slot == "" || ttl < time.Second {
		return "", ErrInactive
	}
	id := rand.Text()
	if err := my.write(ctx, id, body, my.start, id, owner, slot, time.Now().Add(ttl).UnixMilli()); err != nil {
		return "", err
	}
	return id, nil
}

// Cancel requests cooperative cancellation without releasing a busy slot.
func (my *Store) Cancel(ctx context.Context, owner, id string) error {
	if err := my.write(ctx, id, "", my.drop, owner, id); !errors.Is(err, ErrInactive) {
		return err
	}
	return changed(my.db.ExecContext(ctx, my.cancel, owner, id))
}

// Work claims the task once. The callback must respect cancellation and
// stop emitting before returning. Failures never persist private error text.
func (my *Store) Work(ctx context.Context, id string, ttl time.Duration, run func(context.Context, func(string) error) (string, error)) error {
	if strings.HasPrefix(id, followPrefix) || run == nil {
		return ErrInactive
	}
	return my.work(ctx, id, ttl, &my.workSQL, run, nil)
}

func (my *Store) work(ctx context.Context, id string, ttl time.Duration, q *workSQL, run func(context.Context, func(string) error) (string, error), commit func(context.Context, string) error) error {
	if ttl < time.Second {
		return ErrInactive
	}
	now := time.Now()
	if err := changed(my.db.ExecContext(ctx, q.claim, now.Add(ttl).UnixMilli(), id, now.UnixMilli())); err != nil {
		return err
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		ticker := time.NewTicker(min(ttl/3, time.Second))
		defer ticker.Stop()
		for {
			select {
			case <-work.Done():
				done <- nil
				return
			case <-ticker.C:
				now := time.Now()
				if err := changed(my.db.ExecContext(work, q.renew, now.Add(ttl).UnixMilli(), id, now.UnixMilli())); err != nil {
					if work.Err() != nil {
						err = nil
					}
					cancel()
					done <- err
					return
				}
			}
		}
	}()
	body, err := run(work, func(body string) error { return my.write(work, id, body, my.appendEvent, id, time.Now().UnixMilli()) })
	cancel()
	monitor := <-done
	state := "result"
	if err != nil || monitor != nil || ctx.Err() != nil {
		state = "failed"
	}
	final, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	if state == "result" && commit != nil {
		return commit(final, body)
	}
	if end := my.write(final, id, body, q.finish, state, id, time.Now().UnixMilli()); end != nil {
		return end
	}
	return errors.Join(err, monitor, ctx.Err())
}

// Sweep handles at most 200 expired tasks. Only a lost, side-effect-free
// follow-up gets one minute for another worker to claim the next revision.
func (my *Store) Sweep(ctx context.Context) (int, error) {
	now := time.Now().UnixMilli()
	ids, err := my.ids(ctx, my.expired, now)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		err := ErrInactive
		if strings.HasPrefix(id, followPrefix) {
			err = my.write(ctx, id, "", my.recover, now+time.Minute.Milliseconds(), id, now)
		}
		if errors.Is(err, ErrInactive) {
			err = my.write(ctx, id, "", my.sweep, id, now)
		}
		if errors.Is(err, ErrInactive) {
			continue
		}
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func (my *Store) ids(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := my.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
