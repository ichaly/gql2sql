package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/examples/runs"
)

const taskDDL = `
CREATE TABLE __gql2sql_task_threads(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(64) NOT NULL,slot INTEGER NOT NULL,title VARCHAR(100) NOT NULL,turn_no INT NOT NULL,CONSTRAINT __gql2sql_task_threads_slot UNIQUE(owner_ref,slot));
CREATE TABLE __gql2sql_task_runs(id VARCHAR(40) PRIMARY KEY,owner_ref VARCHAR(64) NOT NULL,active_key VARCHAR(40),lease_until BIGINT,state VARCHAR(16) NOT NULL,revision BIGINT NOT NULL,thread_id VARCHAR(40),turn_no INT,UNIQUE(owner_ref,active_key),UNIQUE(thread_id,turn_no),FOREIGN KEY(thread_id) REFERENCES __gql2sql_task_threads(id) ON DELETE CASCADE);
CREATE INDEX task_expiry ON __gql2sql_task_runs(lease_until,id);
CREATE TABLE __gql2sql_task_events(run_id VARCHAR(40) NOT NULL,revision BIGINT NOT NULL,kind VARCHAR(16) NOT NULL,body TEXT NOT NULL,PRIMARY KEY(run_id,revision),FOREIGN KEY(run_id) REFERENCES __gql2sql_task_runs(id) ON DELETE CASCADE);
`

// Only the approval and stock tests need a durable task store.
func setupTasks(t *testing.T, db *sql.DB) {
	t.Helper()
	for stmt := range strings.SplitSeq(strings.TrimSpace(taskDDL), ";\n") {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, table := range []string{"__gql2sql_task_events", "__gql2sql_task_runs", "__gql2sql_task_threads"} {
			if _, err := db.Exec("DROP TABLE " + table); err != nil {
				t.Error(err)
			}
		}
	})
}

func taskOwner(ctx context.Context) (string, error) {
	who, _ := ctx.Value(identity{}).(session)
	if who.id == "" || who.share != "" || !who.read {
		return "", unavailable
	}
	return digest(who.tenant + "\x00" + who.id), nil
}

type proposalOwner struct{}

func reviewStore(db *sql.DB, d catalog.Dialect) *runs.Store {
	store := runs.New(db, d, "__gql2sql_task_runs", "__gql2sql_task_events")
	b := d.Bind
	// Keep the private proposal out of the inbox.
	insert := `INSERT INTO app_notifications(tenant_id,recipient,review_run,subject)
 SELECT a.tenant_id,a.id,r.id,CASE WHEN a.ui_language='en-US' THEN 'Approval requested' ELSE '操作待确认' END
 FROM app_accounts a JOIN __gql2sql_task_runs r ON r.owner_ref=` + b(1) + `
 WHERE r.id=` + b(2) + " AND a.id=" + b(3) + " AND a.tenant_id=" + b(4) + " AND a.status='active'"
	store.OnReview = func(ctx context.Context, tx *sql.Tx, id string) error {
		owner, err := taskOwner(ctx)
		if err != nil {
			return err
		}
		who := ctx.Value(identity{}).(session)
		result, err := tx.ExecContext(ctx, insert, owner, id, who.id, who.tenant)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return unavailable
		}
		return nil
	}
	return store
}

// Exercise a fixed host operation across a restart.
func TestHeldFlow(t *testing.T) {
	db, d := storageDB(t)
	setupTasks(t, db)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := db.ExecContext(ctx, "INSERT INTO app_articles(id,tenant_id,title,status) VALUES(981009,'A','held','draft')"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_articles WHERE id=981009")
	defer db.Exec("DELETE FROM app_notifications WHERE article_id=981009")
	defer db.Exec("DELETE FROM app_runs WHERE item_id=981009")
	key := make([]byte, 64)
	rand.Read(key)
	host := func(lifetime context.Context) *engine.Engine {
		t.Helper()
		cfg := config(db, d, security{}, nil)
		cfg.CursorKey = key
		// A queued proposal must still belong to the same active user and tenant.
		authenticate := cfg.Authenticate
		cfg.Authenticate = func(ctx context.Context, r engine.Runner) (context.Context, error) {
			expected, _ := ctx.Value(proposalOwner{}).(string)
			fresh, err := authenticate(ctx, r)
			if err != nil || fresh == nil || expected == "" {
				return fresh, err
			}
			if got, err := taskOwner(fresh); err != nil || got != expected {
				return nil, unavailable
			}
			return fresh, nil
		}
		tasks := reviewStore(db, d)
		cfg.Extensions = append(cfg.Extensions, tasks.Events("taskEvents", taskOwner), tasks.Review("reviewTask", "pendingTasks", "taskEvents", taskOwner))
		api, err := engine.New(lifetime, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	store := func() *runs.Store { return reviewStore(db, d) }
	actor := session{id: "editor"}
	user := actor.context(ctx)
	issuer := session{id: "editor", tenant: "A", read: true}.context(ctx)
	owner, err := taskOwner(issuer)
	if err != nil {
		t.Fatal(err)
	}
	const label = "submitReview"
	const preview = `{"id":"981009","from":"draft","to":"review"}`
	id, err := store().Propose(issuer, owner, "submit:981009", label, preview, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_notifications WHERE review_run="+d.Bind(1), id)
	check := func(status string, count int) {
		t.Helper()
		var got string
		var logs, notices int
		err := db.QueryRowContext(ctx, "SELECT status,(SELECT COUNT(*) FROM app_runs WHERE item_id=981009 AND actor='editor' AND event='submitReview' AND tenant_id='A'),(SELECT COUNT(*) FROM app_notifications WHERE article_id=981009 AND recipient='publisher' AND tenant_id='A') FROM app_articles WHERE id=981009").Scan(&got, &logs, &notices)
		if err != nil || got != status || logs != count || notices != count {
			t.Fatal(err, got, logs, notices)
		}
	}
	check("draft", 0)
	prior, stop := context.WithCancel(ctx)
	defer stop()
	api := host(prior)
	const submit = `mutation{submitReview(id:981009)}`
	if held := api.Execute(engine.WithWritesHeld(user), submit, "", nil); held.Data != nil || len(held.Errors) != 1 || held.Errors[0].Message != "mutation requires approval" {
		t.Fatal(held)
	}
	check("draft", 0)
	type row = map[string]any
	res := api.Execute(user, `{pendingTasks{runId body cursor}}`, "", nil)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	items := res.Data.(row)["pendingTasks"].([]any)
	if len(items) != 1 || items[0].(row)["runId"] != id || items[0].(row)["body"] != preview {
		t.Fatal(items)
	}
	res = api.Execute(user, `mutation($id:ID!,$cursor:String!){reviewTask(runId:$id,cursor:$cursor,allow:true){runId}}`, "", row{"id": id, "cursor": items[0].(row)["cursor"]})
	if len(res.Errors) > 0 || res.Data.(row)["reviewTask"].(row)["runId"] != id {
		t.Fatal(res)
	}
	stop()
	api.Retire()
	check("draft", 0)
	api = host(ctx)
	ids, err := store().Ready(ctx, "", 10)
	if err != nil || len(ids) != 1 || ids[0] != id {
		t.Fatal(ids, err)
	}
	interrupted := errors.New("interrupted")
	apply := func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
		if p.Owner != owner || p.Label != label || p.Preview != preview {
			return "", unavailable
		}
		work := context.WithValue(actor.context(ctx), proposalOwner{}, p.Owner)
		result := api.ExecuteOn(work, tx, submit, "", nil)
		if len(result.Errors) > 0 {
			return "", result.Errors[0]
		}
		if result.Data.(row)["submitReview"] != true {
			return "", unavailable
		}
		return "submitted", nil
	}
	// A fresh instance must recheck the actor, not trust the stored label.
	actor.id = "other"
	if err := store().Apply(ctx, id, nil, apply); err == nil {
		t.Fatal("other tenant executed the task")
	}
	check("draft", 0)
	actor.id = "editor"
	err = store().Apply(ctx, id, nil, func(ctx context.Context, tx *sql.Tx, p runs.Proposal) (string, error) {
		if _, err := apply(ctx, tx, p); err != nil {
			return "", err
		}
		return "", interrupted
	})
	if !errors.Is(err, interrupted) {
		t.Fatal(err)
	}
	check("draft", 0)
	if err := store().Apply(ctx, id, nil, apply); err != nil {
		t.Fatal(err)
	}
	if err := store().Apply(ctx, id, nil, apply); !errors.Is(err, runs.ErrInactive) {
		t.Fatal(err)
	}
	check("review", 1)
}

func TestReviewInbox(t *testing.T) {
	db, d := storageDB(t)
	ctx := t.Context()
	driver := cmp.Or(os.Getenv("CMS_QUOTA_TEST_DRIVER"), "sqlite3")
	if driver == "pgx" {
		t.Cleanup(func() {
			if _, err := db.Exec("DROP FUNCTION log_settle_review()"); err != nil {
				t.Error(err)
			}
		})
	}
	setupTasks(t, db)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := installTrigger(tx, driver, "settle_review", "__gql2sql_task_runs", "AFTER", "UPDATE", "OLD.state IN ('asking','held') AND NEW.state<>OLD.state", "UPDATE app_notifications SET state='read' WHERE review_run=OLD.id AND state='unread'"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO app_accounts(id,tenant_id,name,role,email,password_hash,email_notifications,ui_language) VALUES('reviewer','A','Reviewer','editor','reviewer@example.invalid','unused',TRUE,'en-US')`); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DELETE FROM app_accounts WHERE id='reviewer'")
	user := session{id: "reviewer", tenant: "A", read: true}.context(ctx)
	owner, err := taskOwner(user)
	if err != nil {
		t.Fatal(err)
	}
	producer, peer := reviewStore(db, d), reviewStore(db, d)
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	propose := func(ctx context.Context, slot string) (string, error) {
		return producer.Propose(ctx, owner, slot, "submitReview", "private preview", time.Minute, nil)
	}
	if id, err := propose(session{id: "publisher", tenant: "A", read: true}.context(ctx), "reject"); err == nil || id != "" {
		t.Fatal(id, err)
	}
	for _, action := range []string{"reject", "approve", "cancel", "expire"} {
		id, err := propose(user, action)
		if err != nil {
			t.Fatal(err)
		}
		check := func(actor string, want []any) {
			t.Helper()
			result := api.Execute(session{id: actor}.context(ctx), `query($id:String!){notifications(where:{reviewRun:{eq:$id}}){reviewRun subject state message}}`, "", row{"id": id})
			if len(result.Errors) != 0 || !reflect.DeepEqual(result.Data, row{"notifications": want}) {
				t.Fatal(action, actor, result.Errors, result.Data)
			}
		}
		note := row{"reviewRun": id, "subject": "Approval requested", "state": "unread", "message": nil}
		check("reviewer", []any{note})
		check("publisher", []any{})
		check("other", []any{})
		if err := peer.Decide(ctx, owner, id, 1, false); !errors.Is(err, runs.ErrInactive) {
			t.Fatal(err)
		}
		check("reviewer", []any{note})
		switch action {
		case "reject", "approve":
			err = peer.Decide(ctx, owner, id, 2, action == "approve")
		case "cancel":
			err = peer.Cancel(ctx, owner, id)
		case "expire":
			if _, err = db.Exec("UPDATE __gql2sql_task_runs SET lease_until=0 WHERE id="+d.Bind(1), id); err != nil {
				t.Fatal(err)
			}
			var n int
			if n, err = peer.Sweep(ctx); n != 1 {
				t.Fatal(n, err)
			}
		}
		if err != nil {
			t.Fatal(err)
		}
		note["state"] = "read"
		check("reviewer", []any{note})
		var count, queued int
		if err := db.QueryRow("SELECT count(*),count(m.notification_id) FROM app_notifications n LEFT JOIN app_notification_mail m ON m.notification_id=n.id WHERE n.review_run="+d.Bind(1)+" AND tenant_id='A' AND recipient='reviewer' AND state='read' AND message IS NULL AND sender IS NULL", id).Scan(&count, &queued); err != nil || count != 1 || queued != 0 {
			t.Fatal(action, count, queued, err)
		}
		if _, err := db.Exec("DELETE FROM app_notifications WHERE review_run="+d.Bind(1), id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec("DELETE FROM __gql2sql_task_runs WHERE id="+d.Bind(1), id); err != nil {
			t.Fatal(err)
		}
	}
}
