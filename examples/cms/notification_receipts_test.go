package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
)

func TestNotificationStream(t *testing.T) {
	db, d := storageDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	api, err := engine.New(ctx, db, d, config(db, d, security{}, nil))
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	const filter = `notifications(where:{subject:{eq:"Review receipt"},state:{eq:"unread"}}`
	const unread = filter + ")"
	subscribe := func(fields string) func(...any) {
		t.Helper()
		stream, err := api.Subscribe(session{id: "publisher"}.context(ctx), "subscription{"+unread+"{"+fields+"}}", "", nil)
		if err != nil {
			t.Fatal(err)
		}
		return func(items ...any) {
			t.Helper()
			want := row{"notifications": append([]any{}, items...)}
			select {
			case res := <-stream:
				if res == nil || len(res.Errors) != 0 || !reflect.DeepEqual(res.Data, want) {
					t.Fatalf("want %v, got %+v", want, res)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	count := subscribe("countRows")
	records := subscribe("subject sender")
	run := func(actor, doc string, want row) {
		t.Helper()
		res := api.Execute(session{id: actor}.context(ctx), doc, "", nil)
		if len(res.Errors) != 0 || !reflect.DeepEqual(res.Data, want) {
			t.Fatal(doc, res.Errors, res.Data)
		}
	}
	count(row{"countRows": "0"})
	records()
	const send = `mutation{sendNotification(requestId:"shared",recipients:["reader","publisher"],subject:"Review receipt")}`
	sent := row{"sendNotification": true}
	run("editor", send, sent)
	count(row{"countRows": "1"})
	records(row{"subject": "Review receipt", "sender": "editor"})
	for doc, reason := range map[string]string{
		`mutation{notifications(insert:{subject:"Review receipt"}){id}}`: `Unknown argument "insert" on field "notifications" of type "Mutation".`,
		"mutation{" + filter + `,update:{subject:"Rewritten"}){id}}`: `Argument "update" has invalid value {subject: "Rewritten"}.
In field "subject": Unknown field.`,
	} {
		res := api.Execute(session{id: "publisher"}.context(ctx), doc, "", nil)
		if len(res.Errors) != 1 || res.Data != nil || res.Errors[0].Message != reason {
			t.Fatal(doc, res.Errors, res.Data)
		}
	}
	run("editor", "{"+unread+"{subject}}", row{"notifications": []any{}})
	run("reader", "{"+unread+"{subject}}", row{"notifications": []any{row{"subject": "Review receipt"}}})
	run("publisher", "mutation{"+filter+`,expectedCount:1,update:{state:"read"}){state}}`, row{"notifications": []any{row{"state": "read"}}})
	count(row{"countRows": "0"})
	records()
	run("editor", send, sent)
	run("publisher", send, sent)
	count(row{"countRows": "1"})
	records(row{"subject": "Review receipt", "sender": "publisher"})
	var total, seen, senders int
	if err := db.QueryRow("SELECT COUNT(*),COUNT(CASE WHEN state='read' THEN 1 END),COUNT(DISTINCT sender) FROM app_notifications WHERE subject='Review receipt'").Scan(&total, &seen, &senders); err != nil || total != 4 || seen != 1 || senders != 2 {
		t.Fatal(total, seen, senders, err)
	}
}
