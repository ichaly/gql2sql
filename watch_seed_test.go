package gql2sql_test

import (
	"context"
	"database/sql"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

// GraphJin serv/watch_seed_test.go:43-189. The host validates each document
// independently. Replaying an install never overrides an operator's edits.
func TestWatchSeed(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE watch_seeds(id "+generatedKeyType(d)+",owner_ref VARCHAR(20) NOT NULL,label VARCHAR(40) NOT NULL,doc TEXT NOT NULL,paused BOOLEAN DEFAULT FALSE NOT NULL,UNIQUE(owner_ref,label))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE watch_seeds") })
		type restricted struct{}
		authorize := func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if slices.Contains(a.Filters, "owner_ref") || ctx.Value(restricted{}) != nil && slices.Contains(a.Filters, "label") {
				return engine.Grant{}, engine.ErrFieldDenied
			}
			return policy(ctx, a)
		}
		api := setup(t, db, d, &engine.Config{Policy: authorize, Refresh: time.Second, Resources: []engine.Resource{{Table: "watch_seeds", Tenant: "owner_ref", Fields: []string{"id", "label", "doc", "paused"}, Writable: []string{"label", "doc", "paused"}}}})
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const insert = `mutation Seed($doc:String!){watchSeeds(insert:{label:"events",doc:$doc},onConflict:get){label doc paused}}`
		const doc = `subscription{watchSeeds(where:{paused:{eq:false}}){label}}`
		type row = map[string]any
		vars := row{"doc": doc}
		deny := func(ctx context.Context) {
			t.Helper()
			if r := api.Execute(ctx, insert, "", vars); len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
				t.Fatal(r)
			}
		}
		deny(t.Context())
		deny(context.WithValue(context.WithValue(ctx, identity{}, "C"), restricted{}, true))
		seed := func(ctx context.Context, input, want string, paused bool) {
			t.Helper()
			c := &counting{Runner: db}
			got := success(t, api.ExecuteOn(ctx, c, insert, "", row{"doc": input}))
			if c.queries.Load()+c.execs.Load() != 2 {
				t.Fatal(c.queries.Load(), c.execs.Load())
			}
			if !reflect.DeepEqual(got, row{"watchSeeds": []any{row{"label": "events", "doc": want, "paused": paused}}}) {
				t.Fatal(got)
			}
		}
		for i, q := range []string{"subscription{missing}", doc} {
			plan, err := api.PrepareSubscription(ctx, q, "", nil)
			if i == 0 {
				if err == nil || plan != nil {
					t.Fatal(plan, err)
				}
				continue
			}
			if err != nil {
				t.Fatal(err)
			}
			seed(ctx, q, q, false)
			seed(ctx, q, q, false)
			live, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			stream, err := plan.Start(live)
			if err != nil {
				t.Fatal(err)
			}
			frame(t, stream, `{"watchSeeds":[{"label":"events"}]}`)
			cancel()
		}
		success(t, api.Execute(ctx, `mutation{watchSeeds(where:{label:{eq:"events"}},expectedCount:1,update:{paused:true,doc:"edited"}){label}}`, "", nil))
		seed(ctx, doc, "edited", true)
		deny(context.WithValue(ctx, restricted{}, true))
		seed(context.WithValue(ctx, identity{}, "B"), doc, doc, false)
		var n, a, b int
		if err := db.QueryRow("SELECT count(*),sum(CASE WHEN owner_ref='A' AND paused=TRUE AND doc='edited' THEN 1 ELSE 0 END),sum(CASE WHEN owner_ref='B' AND paused=FALSE AND doc="+d.Bind(1)+" THEN 1 ELSE 0 END) FROM watch_seeds", doc).Scan(&n, &a, &b); err != nil || n != 2 || a != 1 || b != 1 {
			t.Fatal(err, n, a, b)
		}
		schema, err := api.Introspect(ctx)
		if err != nil || strings.Contains(string(schema), "ownerRef") || strings.Contains(string(schema), "owner_ref") || !strings.Contains(string(schema), "唯一键：label + 租户（服务端）") {
			t.Fatal("unexpected conflict schema", err)
		}
	})
}
