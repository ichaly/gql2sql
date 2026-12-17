package gql2sql_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestPrepareSubscription(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE watch_events(id INTEGER PRIMARY KEY,watch_id TEXT,seen BOOLEAN)")
	const doc = `subscription Stream($ids:[String!]!, $seen:Boolean=false){
 ...Selection
 } fragment Selection on Subscription {
  alias:watchEvents(where:{and:[{watchId:{in:$ids}},{seen:{eq:$seen}}]}){id}
 }`
	cfg := engine.Config{Refresh: time.Second, Documents: []string{doc}, Policy: policy, Authenticate: func(ctx context.Context, r engine.Runner) (context.Context, error) {
		t.Error("inspection executed resolver")
		return ctx, nil
	}}
	api := setup(t, db, sqlite.Dialect{}, &cfg)
	type row = map[string]any
	vars := row{"ids": []any{"b", "a"}}
	root, err := api.PrepareSubscription(t.Context(), "", "Stream", vars)
	if err != nil {
		t.Fatal(err)
	}
	vars["ids"].([]any)[0] = "changed"
	if root.Field != "watchEvents" || !reflect.DeepEqual(root.Args["where"], row{"and": []any{row{"watchId": row{"in": []any{"b", "a"}}}, row{"seen": row{"eq": false}}}}) {
		t.Fatal(root)
	}
	for _, v := range []row{nil, {"ids": []any{nil}}, {"ids": []any{1}}} {
		if _, err := api.PrepareSubscription(t.Context(), doc, "", v); err == nil {
			t.Fatal(v)
		}
	}
	if _, err := api.PrepareSubscription(t.Context(), doc+" ", "", vars); err == nil || err.Error() != "unregistered document" {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := api.PrepareSubscription(ctx, doc, "", vars); err != context.Canceled {
		t.Fatal(err)
	}
	api.Retire()
	if stream, err := root.Start(t.Context()); err == nil || stream != nil {
		t.Fatal("started subscription on a retired engine")
	}
}
