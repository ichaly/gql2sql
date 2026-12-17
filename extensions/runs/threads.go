package runs

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

var ErrLimit = errors.New("thread limit reached")

// Threads groups tasks by owner and ordered turn. The run table needs
// nullable thread_id and turn_no with a cascading FK and a unique pair.
type Threads struct {
	follow                                              followSQL
	store                                               *Store
	limit                                               int
	duplicate                                           func(error) bool
	create, advance, start, remove, list, history, hold string
}

// Threads requires a unique constraint named <table>_slot on (owner_ref,slot).
func (my *Store) Threads(table string, limit int) (*Threads, error) {
	d, ok := my.d.(catalog.ConflictGetter)
	if !ok || limit < 1 || table == "" {
		return nil, errors.New("invalid thread configuration")
	}
	t, b := catalog.TableSQL(my.d, table), my.d.Bind
	suffix, duplicate := d.ConflictGet(table, catalog.UniqueKey{Name: table + "_slot", Columns: []string{"owner_ref", "slot"}})
	scope := " WHERE owner_ref=" + b(1) + " AND id=" + b(2)
	insert := "INSERT INTO " + my.runs + "(id,owner_ref,active_key,lease_until,state,revision,thread_id,turn_no) SELECT " + b(1) + ",owner_ref,id," + b(2)
	from := " FROM " + t + " WHERE owner_ref=" + b(3) + " AND id=" + b(4)
	return &Threads{store: my, follow: my.followSQL(), limit: limit, duplicate: duplicate,
		create:  "INSERT INTO " + t + "(owner_ref,id,slot,title,turn_no) VALUES " + catalog.BindRows(my.d, 1, 5, 0) + suffix,
		advance: "UPDATE " + t + " SET turn_no=turn_no+1" + scope,
		start:   insert + ",'queued',1,id,turn_no" + from,
		hold:    insert + ",'held',2,id,NULL" + from,
		remove:  "DELETE FROM " + t + scope + " AND NOT EXISTS (SELECT 1 FROM " + my.runs + " WHERE thread_id=" + b(3) + " AND active_key IS NOT NULL)",
		list:    "SELECT t.id,t.title,t.turn_no,COALESCE(r.id,'') FROM " + t + " t LEFT JOIN " + my.runs + " r ON r.owner_ref=t.owner_ref AND r.active_key=t.id WHERE t.owner_ref=" + b(1) + " ORDER BY t.slot",
		history: "SELECT r.id,r.turn_no,r.state,p.body,a.body FROM (SELECT id,turn_no,state,revision,active_key FROM " + my.runs + " WHERE owner_ref=" + b(1) + " AND thread_id=" + b(2) + " AND turn_no IS NOT NULL",
	}, nil
}

type Turn struct{ ThreadID, RunID string }

// Start creates a thread on the first prompt or appends to an idle thread.
// Reserving the slot, numbering the turn and recording the prompt are atomic.
func (my *Threads) Start(ctx context.Context, owner, id, prompt string, ttl time.Duration) (Turn, error) {
	if owner == "" || strings.TrimSpace(prompt) == "" || ttl < time.Second {
		return Turn{}, ErrInactive
	}
	tx, err := my.store.db.BeginTx(ctx, nil)
	if err != nil {
		return Turn{}, err
	}
	defer tx.Rollback()
	turn, err := my.enqueue(ctx, tx, owner, id, rand.Text(), prompt, ttl)
	if err != nil {
		return Turn{}, err
	}
	if err := tx.Commit(); err != nil {
		return Turn{}, err
	}
	return turn, nil
}

func (my *Threads) enqueue(ctx context.Context, tx *sql.Tx, owner, id, run, prompt string, ttl time.Duration) (Turn, error) {
	if id == "" {
		id = rand.Text()
		title := fmt.Sprintf("%.100s", strings.TrimSpace(prompt))
		var err error
		for slot := range my.limit {
			err = changed(tx.ExecContext(ctx, my.create, owner, id, slot, title, 1))
			if err == nil {
				break
			}
			if !errors.Is(err, ErrInactive) && (my.duplicate == nil || !my.duplicate(err)) {
				return Turn{}, err
			}
		}
		if err != nil {
			return Turn{}, ErrLimit
		}
	} else if err := changed(tx.ExecContext(ctx, my.advance, owner, id)); err != nil {
		return Turn{}, err
	}
	if err := my.store.append(ctx, tx, run, prompt, my.start, run, time.Now().Add(ttl).UnixMilli(), owner, id); err != nil {
		return Turn{}, err
	}
	return Turn{id, run}, nil
}

// Delete locks the same owner row as Start before checking for active work.
// This prevents a competing start from being cascaded away on a stale read.
func (my *Threads) Delete(ctx context.Context, owner, id string) error {
	tx, err := my.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := changed(tx.ExecContext(ctx, my.advance, owner, id)); err != nil {
		return err
	}
	if err := changed(tx.ExecContext(ctx, my.remove, owner, id, id)); err != nil {
		return err
	}
	return tx.Commit()
}

type Thread struct {
	ID, Title, ActiveRunID string
	Turns                  int
}

func (my *Threads) List(ctx context.Context, r engine.Runner, owner string) ([]Thread, error) {
	rows, err := r.QueryContext(ctx, my.list, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Thread{}
	for rows.Next() {
		var item Thread
		if err := rows.Scan(&item.ID, &item.Title, &item.Turns, &item.ActiveRunID); err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

type Message struct {
	RunID, Role, Status, Body string
	Turn                      int
}

// Messages returns the latest turns before the exclusive boundary, in
// chronological order. Only successfully completed pairs may feed a model.
func (my *Threads) Messages(ctx context.Context, r engine.Runner, owner, id string, before, limit int, completed bool) ([]Message, error) {
	if owner == "" || id == "" || limit < 1 || limit > 200 || before < 0 {
		return nil, ErrInactive
	}
	q := my.history
	args := []any{owner, id}
	if completed {
		q += " AND state='result'"
	}
	if before > 0 {
		q += " AND turn_no<" + my.store.d.Bind(3)
		args = append(args, before)
	}
	q += " ORDER BY turn_no DESC LIMIT " + my.store.d.Bind(len(args)+1) + ") r JOIN " + my.store.events + " p ON p.run_id=r.id AND p.revision=1 LEFT JOIN " + my.store.events + " a ON a.run_id=r.id AND a.revision=r.revision AND r.active_key IS NULL ORDER BY r.turn_no"
	rows, err := r.QueryContext(ctx, q, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	messages := []Message{}
	for rows.Next() {
		m := Message{Role: "user"}
		var answer sql.NullString
		if err := rows.Scan(&m.RunID, &m.Turn, &m.Status, &m.Body, &answer); err != nil {
			return nil, err
		}
		messages = append(messages, m)
		if answer.Valid {
			m.Role, m.Body = "assistant", answer.String
			messages = append(messages, m)
		}
	}
	return messages, rows.Err()
}
