//go:build graphql_client

package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/extensions/health"
	"gitee.com/ichaly/gql2sql/extensions/runs"
)

func TestServicesClient(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		runTables(t, db)
		exec(t, db, "CREATE TABLE items(id INTEGER PRIMARY KEY)")
		defer exec(t, db, "DROP TABLE items")
		exec(t, db, `INSERT INTO tasks VALUES
 ('r1','A','a',4000000000000,'held',2),
 ('r2','B','b',4000000000000,'held',2),
 ('r3','A',NULL,NULL,'result',4)`)
		exec(t, db, `INSERT INTO task_events VALUES
 ('r1',1,'origin','{"Label":"change","ThreadID":"thread","Origin":{"Kind":"watch","ID":"w","EventID":"e","Revision":7}}'),
 ('r1',2,'asking','confirm'),('r2',1,'run','other'),('r2',2,'asking','cancel'),
 ('r3',1,'run','start'),('r3',2,'action','same'),('r3',3,'action','same'),('r3',4,'result','done')`)
		var probes atomic.Int32
		source := health.Source{ReleaseID: "v1", ServiceID: "sample", Timeout: 5 * time.Second,
			Info:    func(ctx context.Context) bool { return ctx.Value(identity{}) == "A" },
			Details: func(ctx context.Context) bool { return ctx.Value(identity{}) == "B" },
			Checks: []health.Check{
				{Name: "db", Component: "database", Run: health.Database},
				{Name: "files", Component: "storage", Run: func(context.Context, engine.Runner) error { probes.Add(1); return errors.New("private detail") }},
			}}
		cfg := engine.Config{Policy: policy, Resources: []engine.Resource{{Table: "items", Fields: []string{"id"}}}, DefaultLimit: 1, MaxLimit: 4}
		off := setup(t, db, d, &cfg)
		defer off.Retire()
		store := runs.New(db, d, "tasks", "task_events")
		owner := func(ctx context.Context) (string, error) { return ctx.Value(identity{}).(string), nil }
		cfg.Extensions = []engine.Extension{source.Register, store.Events("taskEvents", owner), store.Review("review", "pending", "taskEvents", owner)}
		cfg.ReadOnly = true
		read := setup(t, db, d, &cfg)
		defer read.Retire()
		cfg.ReadOnly = false
		cfg.Refresh = 15 * time.Millisecond
		api := setup(t, db, d, &cfg)
		defer api.Retire()
		runClient(t, map[string]*engine.Engine{"/graphql": api, "/off": off, "/read": read}, "services")
		if probes.Load() != 2 {
			t.Fatal("unexpected health probes", probes.Load())
		}
		var matched, total int
		err := db.QueryRow(`SELECT COUNT(*),COUNT(CASE WHEN
 (t.id='r1' AND t.owner_ref='A' AND t.state='ready' AND t.revision=3 AND e.kind='approved' AND e.body='') OR
 (t.id='r2' AND t.owner_ref='B' AND t.state='refused' AND t.revision=3 AND e.kind='denied' AND e.body='') OR
 (t.id='r3' AND t.owner_ref='A' AND t.state='result' AND t.revision=4 AND e.kind='result' AND e.body='done')
 THEN 1 END) FROM tasks t LEFT JOIN task_events e ON t.id=e.run_id AND t.revision=e.revision`).Scan(&total, &matched)
		if err != nil || total != 3 || matched != 3 {
			t.Fatal(total, matched, err)
		}
	})
}
