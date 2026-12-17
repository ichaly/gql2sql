package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

// Exercise a host-selected operation, never a model-supplied document.
func TestHeldFlow(t *testing.T) {
	db, d := storageDB(t)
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
		cfg := config(d, security{}, nil)
		cfg.CursorKey = key
		var g generation
		if err := g.register(lifetime, &cfg, db, d); err != nil {
			t.Fatal(err)
		}
		api, err := engine.New(lifetime, db, d, cfg)
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	store := func() *runs.Store { return runs.New(db, d, "__gql2sql_ai_runs", "__gql2sql_ai_events") }
	actor := session{id: "editor"}
	user := actor.context(ctx)
	owner, err := aiOwner(session{id: "editor", tenant: "A", read: true}.context(ctx))
	if err != nil {
		t.Fatal(err)
	}
	const label = "submitReview"
	const preview = `{"id":"981009","from":"draft","to":"review"}`
	id, err := store().Propose(ctx, owner, "submit:981009", label, preview, time.Minute, nil)
	if err != nil {
		t.Fatal(err)
	}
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
	res := api.Execute(user, `{aiPendingTools{runId body cursor}}`, "", nil)
	if len(res.Errors) > 0 {
		t.Fatal(res.Errors)
	}
	items := res.Data.(row)["aiPendingTools"].([]any)
	if len(items) != 1 || items[0].(row)["runId"] != id || items[0].(row)["body"] != preview {
		t.Fatal(items)
	}
	res = api.Execute(user, `mutation($id:ID!,$cursor:String!){reviewAiTool(runId:$id,cursor:$cursor,allow:true){runId}}`, "", row{"id": id, "cursor": items[0].(row)["cursor"]})
	if len(res.Errors) > 0 || res.Data.(row)["reviewAiTool"].(row)["runId"] != id {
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
		work := context.WithValue(actor.context(ctx), toolOwner{}, p.Owner)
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
