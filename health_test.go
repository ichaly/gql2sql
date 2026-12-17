package gql2sql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/health"
)

func TestHealth(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		exec(t, db, "CREATE TABLE health_items(id INTEGER PRIMARY KEY)")
		defer db.Exec("DROP TABLE health_items")
		cfg := engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "health_items", Fields: []string{"id"}}}}
		ctx := t.Context()
		if r := setup(t, db, d, &cfg).Execute(ctx, "{ping}", "", nil); len(r.Errors) == 0 {
			t.Fatal(r)
		}
		exec(t, db, "INSERT INTO health_items VALUES(1),(2),(3)")
		type admin struct{}
		source := health.Source{Timeout: time.Second, ServiceID: "fixture", ReleaseID: "test", Details: func(ctx context.Context) bool { return ctx.Value(admin{}) != nil },
			Checks: []health.Check{{Name: "db", Component: "datastore", Run: health.Database}}}
		cfg.Extensions = []engine.Extension{source.Register}
		cfg.MaxLimit = 2
		api := setup(t, db, d, &cfg)
		counter := &counting{Runner: db}
		const fields = `{ping serverHealth{status serviceId releaseId checks{name componentType status thresholdMs}}}`
		check := func(ctx context.Context, q, want string, n int32) {
			t.Helper()
			before := counter.queries.Load()
			data := success(t, api.ExecuteOn(ctx, counter, q, "", nil))
			if got, _ := json.Marshal(data); string(got) != want || counter.queries.Load()-before != n {
				t.Fatal(string(got), counter.queries.Load()-before)
			}
		}
		privileged := context.WithValue(context.WithValue(ctx, identity{}, "A"), admin{}, true)
		const info = `{serverInfo{version readOnly queryLimit{default max}}}`
		check(privileged, info, `{"serverInfo":null}`, 0)
		source.Info = source.Details
		cfg.Extensions = []engine.Extension{source.Register}
		api = setup(t, db, d, &cfg)
		check(ctx, info, `{"serverInfo":null}`, 0)
		check(privileged, info, `{"serverInfo":{"queryLimit":{"default":2,"max":2},"readOnly":false,"version":"test"}}`, 0)
		const page = `{healthItems(orderBy:[{id:asc}]){id}}`
		const two = `{"healthItems":[{"id":"1"},{"id":"2"}]}`
		check(privileged, page, two, 1)
		check(privileged, `{healthItems(limit:200,orderBy:[{id:asc}]){id}}`, two, 1)
		check(ctx, `{ping serverHealth{serviceId checks{name}}}`, `{"ping":"pong","serverHealth":{"checks":null,"serviceId":null}}`, 0)
		check(privileged, `{serverHealth{...F}} fragment F on ServerHealth {releaseId status @skip(if:true)}`, `{"serverHealth":{"releaseId":"test"}}`, 0)
		check(ctx, fields, `{"ping":"pong","serverHealth":{"checks":null,"releaseId":null,"serviceId":null,"status":"ok"}}`, 1)
		check(privileged, fields, `{"ping":"pong","serverHealth":{"checks":[{"componentType":"datastore","name":"db","status":"ok","thresholdMs":null}],"releaseId":"test","serviceId":"fixture","status":"ok"}}`, 1)
		source.Checks[0].WarnAfter = time.Nanosecond
		cfg.Extensions = []engine.Extension{source.Register}
		api = setup(t, db, d, &cfg)
		check(ctx, `{serverHealth{status}}`, `{"serverHealth":{"status":"warn"}}`, 1)
		source.Checks = append(source.Checks, health.Check{Name: "objects", Component: "objectstore", Run: func(context.Context, engine.Runner) error { return errors.New("private detail") }})
		cfg.Extensions = []engine.Extension{source.Register}
		api = setup(t, db, d, &cfg)
		check(privileged, `{serverHealth{status ...F}} fragment F on ServerHealth{items:checks{status}}`, `{"serverHealth":{"items":[{"status":"warn"},{"status":"error"}],"status":"error"}}`, 1)
		source.Timeout = time.Millisecond
		source.Checks = []health.Check{{Name: "wait", Component: "system", Run: func(ctx context.Context, _ engine.Runner) error { <-ctx.Done(); return ctx.Err() }}}
		cfg.Extensions = []engine.Extension{source.Register}
		api = setup(t, db, d, &cfg)
		check(ctx, `{serverHealth{status}}`, `{"serverHealth":{"status":"error"}}`, 0)
		cfg.Analytics, cfg.ReadOnly, cfg.MaxLimit = true, true, 0
		api = setup(t, db, d, &cfg)
		check(privileged, info, `{"serverInfo":{"queryLimit":{"default":null,"max":200},"readOnly":true,"version":"test"}}`, 0)
		check(privileged, page, `{"healthItems":[{"id":"1"},{"id":"2"},{"id":"3"}]}`, 1)
	})
}
