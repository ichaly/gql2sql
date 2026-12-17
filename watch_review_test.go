package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/watch"
	gql "github.com/gql-go/graphql"
)

// GraphJin serv/watch_review_test.go:169,260,338. Test the action decision
// separately from the upstream enrichment flow and its preview.
func TestWatchActionReview(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		box := inboxFixture(t, db, d)
		type row = map[string]any
		def := watch.Definition{Document: "subscription Watch { orders { id } }"}
		hash, err := def.ActionHash("notify", nil)
		if err != nil {
			t.Fatal(err)
		}
		exec(t, db, "INSERT INTO watch_rules(id,owner_ref,fence,cursor_value) VALUES ('stock','A','v3','')")
		exec(t, db, "UPDATE watch_rules SET action_hash='"+hash+"'")
		live := hash
		resolve := func(ctx context.Context, r engine.Runner, owner, id string) (string, error) {
			if id != "orders" || owner != "A" {
				return "", errors.New("unexpected target")
			}
			return live, nil
		}
		var reported error
		api := setup(t, db, d, &engine.Config{Resources: []engine.Resource{{Name: "WatchRule", Table: "watch_rules", Tenant: "owner_ref", Fields: []string{"id", "action_hash", "approved_hash", "rejected_hash"}, Operations: []string{"list", "get"}}},
			Actions: map[string]engine.Action{
				"reviewWatchAction": box.ReviewAction("WatchRule", resolve),
				"editRule": {Resource: "WatchRule", Type: gql.Boolean, Run: func(context.Context, engine.Runner, engine.Grant, map[string]any) (any, error) {
					t.Fatal("unexpected edit")
					return nil, nil
				}},
			},
			Policy: policy, OnError: func(_ context.Context, e error) { reported = e },
		})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const doc = `mutation Review($ids:[ID!]!,$decision:WatchActionDecision!,$hash:String!){reviewWatchAction(keys:$ids,decision:$decision,expectedActionHash:$hash){id actionHash approvedHash rejectedHash}}`
		vars := func(decision, expected string, ids ...any) row {
			return row{"ids": ids, "decision": decision, "hash": expected}
		}
		check := func(approved, rejected any) {
			t.Helper()
			var a, b sql.NullString
			var n int
			err := db.QueryRow("SELECT approved_hash,rejected_hash,(SELECT count(*) FROM watch_rules WHERE id<>'orders' AND (approved_hash IS NOT NULL OR rejected_hash IS NOT NULL)) FROM watch_rules WHERE id='orders'").Scan(&a, &b, &n)
			wantA, _ := a.Value()
			wantB, _ := b.Value()
			if err != nil || n != 0 || wantA != approved || wantB != rejected {
				t.Fatal(err, n, a, b)
			}
		}
		if r := api.Execute(engine.WithWritesHeld(ctx), doc, "", vars("approve", hash, "orders")); r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "mutation requires approval" {
			t.Fatal(r)
		}
		check(nil, nil)
		counter := &counting{Runner: db}
		for _, mixed := range []string{
			`mutation($hash:String!){editRule ...Approve} fragment Approve on Mutation{ok:reviewWatchAction(keys:["orders"],decision:approve,expectedActionHash:$hash){id}}`,
			`mutation($hash:String!){reviewWatchAction(keys:["orders"],decision:approve,expectedActionHash:$hash){id} ... on Mutation{alias:editRule @skip(if:true)}}`,
		} {
			r := api.ExecuteOn(ctx, counter, mixed, "", row{"hash": hash})
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "exclusive action cannot be combined with other mutations" || counter.queries.Load() != 0 || counter.execs.Load() != 0 {
				t.Fatal(r.Errors, r.Data, counter.queries.Load(), counter.execs.Load())
			}
			check(nil, nil)
		}
		for _, tc := range []struct {
			args row
			msg  string
		}{
			{vars("approve", hash, "other"), "action targets unavailable"},
			{vars("approve", hash, "stock", "orders"), "operation failed"},
			{vars("approve", "old", "orders"), "operation failed"},
			{vars("reject", "old", "orders"), "operation failed"},
		} {
			reported = nil
			result := api.Execute(ctx, doc, "", tc.args)
			if len(result.Errors) != 1 || result.Errors[0].Message != tc.msg {
				t.Fatal(result.Errors)
			}
			if tc.args["hash"] == "old" && !errors.Is(reported, watch.ErrStale) {
				t.Fatal(reported)
			}
			check(nil, nil)
		}
		for _, bad := range []string{
			`mutation{reviewWatchAction(keys:["orders"],decision:reject){id}}`,
			`mutation{reviewWatchAction(keys:["orders"],decision:approve,expectedActionHash:"x",update:{actionHash:"x"}){id}}`,
			`mutation{watchRules(id:"orders",update:{approvedHash:"x"}){id}}`,
		} {
			if r := api.Execute(ctx, bad, "", nil); len(r.Errors) == 0 {
				t.Fatal(bad)
			}
			check(nil, nil)
		}
		apply := func(decision string, approved, rejected any) {
			t.Helper()
			got := success(t, api.Execute(ctx, doc, "", vars(decision, hash, "orders")))
			if !reflect.DeepEqual(got["reviewWatchAction"], []any{row{"id": "orders", "actionHash": hash, "approvedHash": approved, "rejectedHash": rejected}}) {
				t.Fatal(got)
			}
			check(approved, rejected)
		}
		reported = nil
		live = "changed"
		if r := api.Execute(ctx, doc, "", vars("approve", hash, "orders")); len(r.Errors) != 1 || !errors.Is(reported, watch.ErrStale) {
			t.Fatal(r.Errors, reported)
		}
		check(nil, nil)
		live = hash
		apply("approve", hash, nil)
		apply("approve", hash, nil)
		checkWatchGuide(t, api, "Review", hash)
		p, err := box.Load(ctx, "A", "orders", "v1")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok, err := p.Record(ctx, &gql.Result{Data: row{"orders": []any{}}}, watch.Frame{}); err != nil || !ok {
			t.Fatal(err, ok)
		}
		apply("reject", nil, hash)
		if item, _, err := box.Take(ctx, time.Minute, resolve); err != watch.ErrApproval || item.Data != nil {
			t.Fatal(err, item.ID)
		}
		reported = nil
		const rollback = `mutation($hash:String!){a:reviewWatchAction(keys:["orders"],decision:approve,expectedActionHash:$hash){id} b:reviewWatchAction(keys:["orders"],decision:reject,expectedActionHash:"stale"){id}}`
		if r := api.Execute(ctx, rollback, "", row{"hash": hash}); len(r.Errors) != 1 || !errors.Is(reported, watch.ErrStale) {
			t.Fatal(r.Errors, reported)
		}
		check(nil, hash)
	})
}
