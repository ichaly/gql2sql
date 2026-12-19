package trigger_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/trigger"
)

// Compare each layout in the same WAL file, rotating the order after every batch.
func BenchmarkSQLiteBatch(b *testing.B) {
	for _, mixed := range []bool{false, true} {
		b.Run(fmt.Sprintf("mixed=%t", mixed), func(b *testing.B) {
			db := sqliteDB(b)
			db.SetMaxOpenConns(1)
			run := func(q string) { exec(b, db, q) }
			run("PRAGMA cache_size=-128000")
			const series = "WITH RECURSIVE x(j) AS (SELECT 1 UNION ALL SELECT j+1 FROM x WHERE j<10000) "
			create := func(name string, fill bool) {
				run("CREATE TABLE " + name + "(id INTEGER PRIMARY KEY, tenant TEXT NOT NULL, val INTEGER NOT NULL)")
				if fill {
					run(series + "INSERT INTO " + name + " SELECT j,'tenant_00001',0 FROM x")
				}
			}
			var resources []engine.Resource
			for i := 1; i <= 100; i++ {
				r := engine.Resource{Table: fmt.Sprintf("table_%03d", i), Tenant: "tenant"}
				if i == 53 {
					r.Tenant = ""
				}
				create(r.Table, i == 53 || i == 1)
				resources = append(resources, r)
			}
			if err := trigger.Migrate(b.Context(), db, sqlite.Dialect{}, resources...); err != nil {
				b.Fatal(err)
			}
			create("direct", true)
			// 94677dc maintained one clock per table, bumping both OLD and NEW tenants.
			old := func(name, body string) {
				create(name, true)
				run("CREATE TABLE " + name + "_clock(slot VARCHAR(190) PRIMARY KEY,epoch VARCHAR(64) NOT NULL DEFAULT '',version BIGINT NOT NULL)")
				run("INSERT INTO " + name + "_clock VALUES('','abcdefghijklmnopqrstuvwxy1',0)")
				run("CREATE TRIGGER " + name + "_write AFTER UPDATE ON " + name + " BEGIN " + body + " END")
			}
			old("previous", "UPDATE previous_clock SET version=version+1 WHERE slot='';")
			tables := []string{"direct", "previous", "table_053"}
			if mixed {
				const bump = "INSERT INTO scoped_clock(slot,version) VALUES(%s.tenant,1) ON CONFLICT(slot) DO UPDATE SET version=version+1;"
				old("scoped", fmt.Sprintf(bump+bump, "OLD", "NEW"))
				run(series + "INSERT INTO scoped_clock(slot,version) SELECT printf('tenant_%05d',j),0 FROM x")
				run(`INSERT INTO __gql2sql_revisions(resource,scope,version)
SELECT r.resource,t.slot,0 FROM __gql2sql_revisions r CROSS JOIN scoped_clock t
WHERE r.scope='' AND r.resource!='table_053' AND t.slot!=''`)
				tables = append(tables, "scoped", "table_001")
			}
			samples := make([][]time.Duration, len(tables))
			batch := func(round int) {
				for j := range tables {
					i := (round + j) % len(tables)
					q := "UPDATE " + tables[i] + " SET val=val+1"
					start := time.Now()
					_, err := db.Exec(q)
					elapsed := time.Since(start)
					if err != nil {
						b.Fatal(err)
					}
					if round >= 4 {
						samples[i] = append(samples[i], elapsed)
					}
				}
			}
			for i := range 4 {
				batch(i)
			}
			for b.Loop() {
				batch(len(samples[0]) + 4)
			}
			for i, times := range samples {
				slices.Sort(times)
				b.ReportMetric(float64(times[len(times)/2])/1e6, "ms/"+tables[i])
			}
			check := func(q string, want int) {
				var n int
				if err := db.QueryRow(q).Scan(&n); err != nil || n != want {
					b.Fatalf("%s: got %d want %d: %v", q, n, want, err)
				}
			}
			writes := (b.N + 4) * 10000
			check("SELECT version FROM previous_clock", writes)
			check("SELECT version FROM __gql2sql_revisions WHERE resource='table_053' AND scope=''", writes)
			if mixed {
				check("SELECT count(*) FROM __gql2sql_revisions", 990100)
				check("SELECT version FROM scoped_clock WHERE slot='tenant_00001'", 2*writes)
				check("SELECT version FROM __gql2sql_revisions WHERE resource='table_001' AND scope='tenant_00001'", writes)
			}
		})
	}
}
