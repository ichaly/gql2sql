package gql2sql_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
)

func TestMany(t *testing.T) {
	for _, d := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
		t.Run(d.driver, func(t *testing.T) {
			dsn := os.Getenv(d.env)
			if d.env != "" && dsn == "" {
				t.Skip(d.env)
			}
			if d.env == "" {
				dsn = ":memory:"
			}
			db := database(t, d.driver, dsn)
			db.SetMaxOpenConns(1)
			table := func(name, ddl string) {
				exec(t, db, "CREATE TABLE "+name+"("+ddl+")")
				t.Cleanup(func() { exec(t, db, "DROP TABLE "+name) })
			}
			table("members", "id INTEGER PRIMARY KEY")
			table("badges", "id INTEGER PRIMARY KEY, tenant_id VARCHAR(20), label VARCHAR(20)")
			table("member_badges", "tenant_id VARCHAR(20) NOT NULL, member_id INTEGER NOT NULL, badge_id INTEGER NOT NULL, active INTEGER NOT NULL, PRIMARY KEY(tenant_id,member_id,badge_id), FOREIGN KEY(member_id) REFERENCES members(id), FOREIGN KEY(badge_id) REFERENCES badges(id)")
			exec(t, db, "INSERT INTO members VALUES(1),(2),(3)")
			exec(t, db, "INSERT INTO badges VALUES(1,'A','one'),(2,'A','two'),(3,'B','private')")
			exec(t, db, "INSERT INTO member_badges VALUES('A',1,1,1),('A',1,2,1),('A',1,3,1),('A',2,1,0),('B',2,1,1),('A',2,2,1)")
			var deny string
			cfg := engine.Config{Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
				if a.Resource == deny || slices.Contains(a.Fields(), "forbidden") {
					return engine.Grant{}, errors.New("denied")
				}
				g := engine.Grant{Tenant: "A"}
				if a.Resource == "MemberBadges" {
					g.Match = map[string]any{"active": 1}
				}
				return g, nil
			}}
			var members *engine.Table
			cfg.Extensions = []engine.Extension{func(s *engine.Schema) error { members = s.Table("members"); return nil }}
			e := setup(t, db, d.dialect, &cfg)
			cfg.Extensions = nil
			counter := &counting{Runner: db}
			const group = `{members(where:{badges:{and:[{label:{eq:"one"}},{id:{eq:2}}]}}){id}}`
			for _, deny = range []string{"Members", "MemberBadges", "Badges"} {
				if members.CanFilter(t.Context(), "badges") || len(e.ExecuteOn(t.Context(), counter, group, "", nil).Errors) == 0 || counter.queries.Load() != 0 {
					t.Fatal("forbidden filter", deny)
				}
			}
			deny = ""
			if !members.CanFilter(t.Context(), "badges") || members.CanFilter(t.Context(), "missing") || !slices.ContainsFunc(members.FilterLinks(), func(link engine.LinkInfo) bool { return link.Name == "badges" && link.Target == "badges" }) {
				t.Fatal(members.FilterLinks())
			}
			const separate = `{members(where:{and:[{badges:{label:{eq:"one"}}},{badges:{id:{eq:2}}}]}){id}}`
			const none = `{members(where:{not:{badges:{label:{eq:"one"}}}}){id}}`
			const visible = `SELECT mb.member_id FROM member_badges mb JOIN badges b ON b.id=mb.badge_id WHERE mb.active=1 AND mb.tenant_id='A' AND b.tenant_id='A' AND `
			for _, tc := range []struct{ doc, where string }{
				{group, "id IN (" + visible + "b.label='one' AND b.id=2)"},
				{separate, "id IN (" + visible + "b.label='one') AND id IN (" + visible + "b.id=2)"},
				{none, "id NOT IN (" + visible + "b.label='one')"},
			} {
				rows, err := db.Query("SELECT id FROM members WHERE " + tc.where + " ORDER BY id")
				if err != nil {
					t.Fatal(err)
				}
				var want []string
				for rows.Next() {
					var id string
					if err = rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					want = append(want, id)
				}
				if err = rows.Err(); err != nil {
					t.Fatal(err)
				}
				result := success(t, e.ExecuteOn(t.Context(), counter, tc.doc, "", nil))["members"].([]any)
				var got []string
				for _, v := range result {
					got = append(got, v.(map[string]any)["id"].(string))
				}
				if !slices.Equal(got, want) || counter.queries.Swap(0) != 1 {
					t.Fatal(tc.doc, got, want)
				}
			}
			t.Run("membershipPages", func(t *testing.T) {
				counter := &counting{Runner: db}
				const doc = `query Members($ids:[ID!]!, $offset:Int!, $first:Boolean!){
				  parents:members(where:{id:{in:$ids}}){id items:badges(limit:1,offset:$offset){id label}}
				  list:badges @include(if:$first){id label}
				}`
				const oracle = `SELECT mb.member_id,b.id,b.label FROM member_badges mb JOIN badges b ON b.id=mb.badge_id
				 WHERE mb.active=1 AND mb.tenant_id='A' AND b.tenant_id='A' ORDER BY mb.member_id,b.id`
				rows, err := db.Query(oracle)
				if err != nil {
					t.Fatal(err)
				}
				expected := map[string][]any{}
				for rows.Next() {
					var member, id, label string
					if err := rows.Scan(&member, &id, &label); err != nil {
						t.Fatal(err)
					}
					expected[member] = append(expected[member], map[string]any{"id": id, "label": label})
				}
				if err := rows.Err(); err != nil {
					t.Fatal(err)
				}
				ids := []any{"1", "2", "3"}
				for offset := 0; len(ids) > 0; offset++ {
					data := success(t, e.ExecuteOn(t.Context(), counter, doc, "Members", map[string]any{"ids": ids, "first": offset == 0, "offset": offset}))
					parents := data["parents"].([]any)
					_, listed := data["list"]
					if n := counter.queries.Swap(0); n != 1 || len(parents) != len(ids) || listed != (offset == 0) {
						t.Fatal(offset, n, data)
					}
					// The first member owns every visible badge in this fixture.
					if listed && !reflect.DeepEqual(data["list"], expected["1"]) {
						t.Fatal(data["list"])
					}
					next := ids[:0]
					for i, raw := range parents {
						row := raw.(map[string]any)
						id := row["id"].(string)
						if id != ids[i] {
							t.Fatal(id, ids[i])
						}
						want := expected[id]
						items := row["items"].([]any)
						if len(items) == 0 && offset == len(want) {
							continue
						}
						if offset >= len(want) || !reflect.DeepEqual(items, want[offset:offset+1]) {
							t.Fatal(offset, row, want)
						}
						next = append(next, id)
					}
					ids = next
				}
			})
			data := success(t, e.ExecuteOn(t.Context(), counter, `query Page($n:Int!){members{badges(limit:$n){label}}}`, "Page", map[string]any{"n": 1}))
			rows := data["members"].([]any)
			if fmt.Sprint(rows) != "[map[badges:[map[label:one]]] map[badges:[map[label:two]]] map[badges:[]]]" || counter.queries.Load() != 1 {
				t.Fatalf("SQL=%d rows=%v", counter.queries.Load(), rows)
			}
			counter.queries.Store(0)
			data = success(t, e.ExecuteOn(t.Context(), counter, `{members(id:1){a:badges(limit:1){label} b:badges(after:1){id members{id}}}}`, "", nil))
			if fmt.Sprint(data["members"]) != "[map[a:[map[label:one]] b:[map[id:2 members:[map[id:1] map[id:2]]]]]]" || counter.queries.Load() != 1 {
				t.Fatal(data)
			}
			counter.queries.Store(0)
			data = success(t, e.ExecuteOn(t.Context(), counter, `{members(orderBy:{id:desc}, limit:1, offset:1){badges(limit:1){members(limit:1){badges(limit:1){label}}}}}`, "", nil))
			if fmt.Sprint(data["members"]) != "[map[badges:[map[members:[map[badges:[map[label:one]]]]]]]]" || counter.queries.Load() != 1 {
				t.Fatalf("nested collections: SQL=%d data=%v", counter.queries.Load(), data)
			}
			for _, deny = range []string{"Members", "MemberBadges", "Badges"} {
				if len(e.Execute(t.Context(), "{members{badges{id}}}", "", nil).Errors) == 0 {
					t.Fatal(deny)
				}
			}
			deny = ""
			t.Run("relatedCursor", func(t *testing.T) { relatedCursor(t, db, d.dialect, cfg.Policy) })
			cfg.Discovery = &engine.Discovery{Exclude: []string{"member_badges.badge_id"}}
			masked := setup(t, db, d.dialect, &cfg)
			if len(masked.Execute(t.Context(), "{members{badges{id}}}", "", nil).Errors) == 0 {
				t.Fatal("excluded junction exposed")
			}
			exec(t, db, "DROP TABLE member_badges")
			// Same application mapping after removing both foreign keys and the pair uniqueness.
			exec(t, db, "CREATE TABLE member_badges(tenant_id VARCHAR(20),member_id INTEGER,badge_id INTEGER,active INTEGER)")
			exec(t, db, "INSERT INTO member_badges VALUES('A',1,1,1),('A',1,1,1)")
			cfg.Discovery = nil
			cfg.Many = []engine.Many{{Table: "member_badges", From: engine.End{Table: "members", Column: "member_id"}, To: engine.End{Table: "badges", Column: "badge_id"}}}
			manual := setup(t, db, d.dialect, &cfg)
			counter.queries.Store(0)
			data = success(t, manual.ExecuteOn(t.Context(), counter, "{members(id:1){badges{id}}}", "", nil))
			if fmt.Sprint(data["members"]) != "[map[badges:[map[id:1]]]]" || counter.queries.Load() != 1 {
				t.Fatal(data, counter.queries.Load())
			}
			cfg.Many = nil
			if r := setup(t, db, d.dialect, &cfg).Execute(t.Context(), "{members{badges{id}}}", "", nil); len(r.Errors) == 0 {
				t.Fatal("inferred unconstrained pair")
			}
			// Surrogate PK and a separate unique index also identify a junction.
			exec(t, db, "DROP TABLE member_badges")
			exec(t, db, "CREATE TABLE member_badges(id INTEGER PRIMARY KEY,member_id INTEGER NOT NULL,badge_id INTEGER NOT NULL,UNIQUE(badge_id,member_id), FOREIGN KEY(member_id) REFERENCES members(id), FOREIGN KEY(badge_id) REFERENCES badges(id))")
			exec(t, db, "INSERT INTO member_badges VALUES(1,1,2)")
			cfg.Policy = func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil }
			live := setup(t, db, d.dialect, &cfg)
			cached := restoredEngine(t, db, d.dialect, cfg, live)
			data = success(t, cached.Execute(t.Context(), "{memberBadges{id} members(id:1){badges{id}}}", "", nil))
			if !strings.Contains(fmt.Sprint(data), "badges:[map[id:2]]") {
				t.Fatal(data)
			}
		})
	}
}

func TestManualFollowers(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE users(id TEXT COLLATE NOCASE PRIMARY KEY)")
	exec(t, db, "CREATE TABLE follows(follower TEXT NOT NULL, followed TEXT NOT NULL)")
	exec(t, db, "INSERT INTO users VALUES('Alice'),('Bob')")
	exec(t, db, "INSERT INTO follows VALUES('alice','Bob'),('Alice','bob')")
	cfg := engine.Config{Policy: policy, Many: []engine.Many{{Table: "follows", From: engine.End{Table: "users", Column: "follower", Field: "following"}, To: engine.End{Table: "users", Column: "followed", Field: "followers"}}}}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	data := success(t, e.Execute(context.WithValue(t.Context(), identity{}, "A"), `{users(id:"Alice"){following{id followers{id}}}}`, "", nil))
	if fmt.Sprint(data["users"]) != "[map[following:[map[followers:[map[id:Alice]] id:Bob]]]]" {
		t.Fatal(data)
	}
}
func manyFixture(t testing.TB) (*engine.Engine, *counting, context.Context) {
	t.Helper()
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE users(id INTEGER PRIMARY KEY)")
	exec(t, db, "CREATE TABLE roles(id INTEGER PRIMARY KEY)")
	exec(t, db, "CREATE TABLE user_roles(user_id INTEGER NOT NULL REFERENCES users(id),role_id INTEGER NOT NULL REFERENCES roles(id),PRIMARY KEY(user_id,role_id))")
	exec(t, db, "WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100) INSERT INTO users SELECT i FROM n")
	exec(t, db, "INSERT INTO roles VALUES(1),(2)")
	exec(t, db, "INSERT INTO user_roles SELECT users.id,roles.id FROM users CROSS JOIN roles")
	return setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: policy}), &counting{Runner: db}, context.WithValue(t.Context(), identity{}, "A")
}
func TestManyQueryCount(t *testing.T) {
	e, c, ctx := manyFixture(t)
	for _, n := range []int{1, 50, 100} {
		c.queries.Store(0)
		data := success(t, e.ExecuteOn(ctx, c, `query($n:Int!){users(limit:$n){roles{id}}}`, "", map[string]any{"n": n}))
		if len(data["users"].([]any)) != n || c.queries.Load() != 1 {
			t.Fatal(n, c.queries.Load())
		}
	}
}
func BenchmarkMany(b *testing.B) {
	e, c, ctx := manyFixture(b)
	b.ReportAllocs()
	for b.Loop() {
		success(b, e.ExecuteOn(ctx, c, "{users(limit:100){roles{id}}}", "", nil))
	}
}

// Re-saving mixed assignments often leaves some parents unchanged.
// They still need all three authorization and conflict reads.
func BenchmarkMembership(b *testing.B) {
	for _, n := range []int{1, 200} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			db := sqliteDB(b)
			exec(b, db, "CREATE TABLE users(id INTEGER PRIMARY KEY)")
			exec(b, db, "CREATE TABLE roles(id INTEGER PRIMARY KEY)")
			exec(b, db, "CREATE TABLE user_roles(user_id INTEGER NOT NULL,role_id INTEGER NOT NULL,PRIMARY KEY(user_id,role_id))")
			exec(b, db, "INSERT INTO users VALUES(1)")
			exec(b, db, fmt.Sprintf("WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<%d) INSERT INTO roles SELECT i FROM n", n))
			exec(b, db, "INSERT INTO user_roles SELECT 1,id FROM roles")
			cfg := engine.Config{Policy: policy, Many: []engine.Many{{Table: "user_roles", Set: "setRoles", From: engine.End{Table: "users", Column: "user_id"}, To: engine.End{Table: "roles", Column: "role_id"}}}}
			e := setup(b, db, sqlite.Dialect{}, &cfg)
			ctx := context.WithValue(b.Context(), identity{}, "A")
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				b.Fatal(err)
			}
			defer tx.Rollback()
			counter := &counting{Runner: tx}
			ids := make([]any, n)
			for i := range ids {
				ids[i] = fmt.Sprint(i + 1)
			}
			const doc = `mutation($ids:[ID!]!){setRoles(changes:[{id:1,ids:$ids,expectedIds:$ids}])}`
			vars := map[string]any{"ids": ids}
			b.ReportAllocs()
			for b.Loop() {
				success(b, e.ExecuteOn(ctx, counter, doc, "", vars))
			}
			if counter.execs.Load() != 0 || int(counter.queries.Load()) != 3*b.N {
				b.Fatal("unexpected SQL count")
			}
		})
	}
}

func TestPartialUniqueDoesNotDeclareMembership(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE users(id INTEGER PRIMARY KEY)")
	exec(t, db, "CREATE TABLE roles(id INTEGER PRIMARY KEY)")
	exec(t, db, "CREATE TABLE history(user_id INTEGER NOT NULL REFERENCES users(id),role_id INTEGER NOT NULL REFERENCES roles(id),active INTEGER)")
	exec(t, db, "CREATE UNIQUE INDEX active_roles ON history(user_id,role_id) WHERE active=1")
	ctx := context.WithValue(t.Context(), identity{}, "A")
	cfg := engine.Config{Policy: policy}
	if r := setup(t, db, sqlite.Dialect{}, &cfg).Execute(ctx, "{users{roles{id}}}", "", nil); len(r.Errors) == 0 {
		t.Fatal("partial unique index exposed a collection")
	}
}

// Compare the nested wire representation with the same driver's direct scalar
// reads, including values which cannot round-trip through a float64.
func TestNestedScalarProjection(t *testing.T) {
	for _, d := range []struct {
		driver, env, options string
		dialect              catalog.Dialect
	}{
		{"sqlite", "", "", sqlite.Dialect{}},
		{"sqlite", "", "_timezone=America%2FNew_York&_inttotime=1", sqlite.Dialect{}},
		{"mysql", "GQL2SQL_TEST_MYSQL", "", mysql.Dialect{}},
		{"mysql", "GQL2SQL_TEST_MYSQL", "parseTime=true&loc=America%2FNew_York", mysql.Dialect{}},
		{"pgx", "GQL2SQL_TEST_POSTGRES", "", postgres.Dialect{}},
	} {
		t.Run(d.driver, func(t *testing.T) {
			dsn := os.Getenv(d.env)
			if d.env != "" && dsn == "" {
				t.Skip(d.env)
			}
			if d.env == "" {
				dsn = ":memory:"
			}
			if d.options != "" {
				sep := "?"
				if strings.Contains(dsn, "?") {
					sep = "&"
				}
				dsn += sep + d.options
			}
			db := database(t, d.driver, dsn)
			db.SetMaxOpenConns(1)
			exec(t, db, "CREATE TABLE samples(id BIGINT PRIMARY KEY, quantity SMALLINT, amount DECIMAL(20,4), active BOOLEAN, day DATE, moment TIMESTAMP, label VARCHAR(20))")
			t.Cleanup(func() { exec(t, db, "DROP TABLE samples") })
			exec(t, db, "CREATE TABLE entries(id INTEGER PRIMARY KEY,sample_id BIGINT, FOREIGN KEY(sample_id) REFERENCES samples(id))")
			t.Cleanup(func() { exec(t, db, "DROP TABLE entries") })
			exec(t, db, "INSERT INTO samples VALUES(9007199254740993,7,100.1200,TRUE,'2020-02-03','2020-02-03 04:05:06',NULL)")
			exec(t, db, "INSERT INTO entries VALUES(1,9007199254740993),(2,NULL)")
			ctx := context.WithValue(t.Context(), identity{}, "A")
			e := setup(t, db, d.dialect, &engine.Config{Policy: policy})
			const fields = "id quantity amount active day moment label"
			want := success(t, e.Execute(ctx, "{samples{"+fields+"}}", "", nil))["samples"].([]any)[0]
			if want.(map[string]any)["active"] != true {
				t.Fatal(want)
			}
			counter := &counting{Runner: db}
			got := success(t, e.ExecuteOn(ctx, counter, "{entries{sample{"+fields+"}}}", "", nil))["entries"].([]any)
			if !reflect.DeepEqual(want, got[0].(map[string]any)["sample"]) || got[1].(map[string]any)["sample"] != nil || counter.queries.Load() != 1 {
				t.Fatalf("direct=%v nested=%v queries=%d", want, got, counter.queries.Load())
			}
		})
	}
}

func TestSQLiteDates(t *testing.T) {
	const zone = "_timezone=America%2FNew_York"
	for _, tc := range []struct{ dsn, plain, utc, integer string }{
		{"", "2020-02-03T04:05:06Z", "2020-02-03T04:05:06Z", "1580702706123"},
		{zone, "2020-02-03T04:05:06-05:00", "2020-02-02T23:05:06-05:00", "1580702706123"},
		{zone + "&_inttotime=1", "2020-02-03T04:05:06-05:00", "2020-02-02T23:05:06-05:00", "2020-02-02T23:05:06.123-05:00"},
		{"_inttotime=1&_time_integer_format=unix_micro", "2020-02-03T04:05:06Z", "2020-02-03T04:05:06Z", "1970-01-19T07:05:02.706123Z"},
		{"_inttotime=1&_time_integer_format=unix_nano", "2020-02-03T04:05:06Z", "2020-02-03T04:05:06Z", "1970-01-01T00:26:20.702706123Z"},
	} {
		t.Run(tc.dsn, func(t *testing.T) {
			db := database(t, "sqlite", "file::memory:?"+tc.dsn)
			db.SetMaxOpenConns(1)
			exec(t, db, `CREATE TABLE samples(id INTEGER PRIMARY KEY, moment TIMESTAMP);
    CREATE TABLE entries(id INTEGER PRIMARY KEY,sample_id INTEGER REFERENCES samples(id));
    INSERT INTO samples VALUES(1,'2020-02-03 04:05:06'),(2,'2020-02-03T04:05:06Z'),(3,1580702706123),(4,'invalid'),(5,NULL),(6,'2020-02-03 04:05:06 +0000 UTC m=+0.001');
    INSERT INTO entries SELECT id,id FROM samples`)
			e := setup(t, db, sqlite.Dialect{}, &engine.Config{Policy: policy})
			ctx := context.WithValue(t.Context(), identity{}, "A")
			const list = "samples(orderBy:{id:asc}){moment}"
			direct := success(t, e.Execute(ctx, "{"+list+"}", "", nil))["samples"].([]any)
			c := &counting{Runner: db}
			page := success(t, e.ExecuteOn(ctx, c, "{"+list+" entries(orderBy:{id:asc}){sample{moment}}}", "", nil))
			nested := page["entries"].([]any)
			if c.queries.Load() != 1 || len(direct) != 6 || len(nested) != 6 || !reflect.DeepEqual(direct, page["samples"]) {
				t.Fatal(direct, page, c.queries.Load())
			}
			for i, want := range []any{tc.plain, tc.utc, tc.integer, "invalid", nil, tc.utc} {
				if direct[i].(map[string]any)["moment"] != want || !reflect.DeepEqual(direct[i], nested[i].(map[string]any)["sample"]) {
					t.Fatal(i, want, direct, nested)
				}
			}
		})
	}
}

func TestMySQLBoolean(t *testing.T) {
	dsn := os.Getenv("GQL2SQL_TEST_MYSQL")
	if dsn == "" {
		t.Skip("GQL2SQL_TEST_MYSQL")
	}
	db := database(t, "mysql", dsn)
	exec(t, db, "CREATE TABLE flags(id INT PRIMARY KEY, active BOOL, verified TINYINT(1), score TINYINT, level TINYINT UNSIGNED)")
	t.Cleanup(func() { exec(t, db, "DROP TABLE flags") })
	exec(t, db, "INSERT INTO flags VALUES (1,TRUE,FALSE,-7,200),(2,FALSE,NULL,3,10)")
	ctx := context.WithValue(t.Context(), identity{}, "A")
	api := setup(t, db, mysql.Dialect{}, &engine.Config{Policy: policy})
	runner := &counting{Runner: db}
	const doc = `query($active:Boolean!){flags(where:{active:{eq:$active}}){active verified score level}}`
	row := success(t, api.ExecuteOn(ctx, runner, doc, "", map[string]any{"active": true}))["flags"].([]any)
	if !reflect.DeepEqual(row, []any{map[string]any{"active": true, "verified": false, "score": -7, "level": 200}}) || runner.queries.Load() != 1 {
		t.Fatal(row)
	}
	for _, invalid := range []string{`{flags{sumActive}}`, `{flags(where:{active:{eq:1}}){id}}`, `mutation{flags(id:1,update:{active:0}){id}}`} {
		if len(api.ExecuteOn(ctx, runner, invalid, "", nil).Errors) == 0 || runner.queries.Load() != 1 {
			t.Fatal(invalid)
		}
	}
	changed := success(t, api.Execute(ctx, `mutation{flags(id:1,update:{active:false}){active}}`, "", nil))["flags"].([]any)
	var n int
	if err := db.QueryRow("SELECT count(*) FROM flags WHERE active=false").Scan(&n); err != nil || n != 2 || len(changed) != 1 || changed[0].(map[string]any)["active"] != false {
		t.Fatal(err, n, changed)
	}
}

// The SQL fixture has two eligible members. Both the target and the bridge
// affect membership, even when no related field is selected.
func relatedCursor(t *testing.T, db *sql.DB, d catalog.Dialect, base engine.Policy) {
	var target, bridge atomic.Bool
	e := setup(t, db, d, &engine.Config{Refresh: 10 * time.Millisecond, Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		g, err := base(ctx, a)
		switch a.Resource {
		case "Badges":
			if target.Load() {
				g.Match = map[string]any{"label": "two"}
			}
		case "MemberBadges":
			if bridge.Load() {
				g.Match = nil
			}
		}
		return g, err
	}})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	const query = `query($after:ID){members(where:{and:[{badges:{label:{eq:"two"}}}]},after:$after,limit:1){id cursor}}`
	const nested = `query($after:ID){members(id:1){badges(after:$after,limit:1){id cursor}}}`
	c := &counting{Runner: db}
	for _, doc := range []string{query, nested} {
		page := func(vars map[string]any) map[string]any {
			t.Helper()
			result := success(t, e.ExecuteOn(ctx, c, doc, "", vars))["members"].([]any)[0].(map[string]any)
			if doc == nested {
				return result["badges"].([]any)[0].(map[string]any)
			}
			return result
		}
		first := page(nil)
		vars := map[string]any{"after": first["cursor"]}
		if first["id"] != "1" || page(vars)["id"] != "2" {
			t.Fatal(first)
		}
		for _, policy := range []*atomic.Bool{&target, &bridge} {
			policy.Store(true)
			n := c.queries.Load()
			if len(e.ExecuteOn(ctx, c, doc, "", vars).Errors) == 0 || c.queries.Load() != n {
				t.Errorf("accepted cursor after grant change (target=%v) %s", target.Load(), doc)
			}
			policy.Store(false)
		}
	}
	// A projected relation does not filter the parent list.
	const projection = `query($after:ID){members(after:$after,limit:1){id cursor badges(where:{label:{eq:"two"}}){id cursor}}}`
	first := success(t, e.ExecuteOn(ctx, c, projection, "", nil))["members"].([]any)[0].(map[string]any)
	bridge.Store(true)
	next := success(t, e.ExecuteOn(ctx, c, projection, "", map[string]any{"after": first["cursor"]}))["members"].([]any)
	bridge.Store(false)
	if len(next) != 1 || next[0].(map[string]any)["id"] != "2" {
		t.Fatal(next)
	}

	const watch = `subscription($filter:MembersWhere!){members(where:$filter){id badges(where:{label:{eq:"two"}}){id}}}`
	match := map[string]any{"eq": "two"}
	stream, err := e.Subscribe(ctx, watch, "", map[string]any{"filter": map[string]any{"badges": map[string]any{"label": match}}})
	if err != nil {
		t.Fatal(err)
	}
	match["eq"] = "one"
	snapshot := func() {
		t.Helper()
		rows, err := db.Query(`SELECT m.id,b.id FROM members m
 JOIN member_badges mb ON mb.member_id=m.id JOIN badges b ON b.id=mb.badge_id
 WHERE mb.tenant_id='A' AND mb.active=1 AND b.tenant_id='A' AND b.label='two' ORDER BY m.id`)
		if err != nil {
			t.Fatal(err)
		}
		var members []string
		for rows.Next() {
			var member, badge int
			if err := rows.Scan(&member, &badge); err != nil {
				t.Fatal(err)
			}
			members = append(members, fmt.Sprintf(`{"badges":[{"id":"%d"}],"id":"%d"}`, badge, member))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"members":[`+strings.Join(members, ",")+`]}`)
	}
	snapshot()
	exec(t, db, "UPDATE badges SET label='gone' WHERE id=2")
	snapshot()
	exec(t, db, "UPDATE badges SET label='two' WHERE id=2")
	snapshot()
	cancel()
	frame(t, stream, "")
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	tail, err := e.Subscribe(ctx, `subscription{members(where:{badges:{label:{eq:"two"}}},follow:true,limit:1,after:1){id}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	frame(t, tail, `{"members":[{"id":"2"}]}`)
	bridge.Store(true)
	select {
	case result := <-tail:
		if result == nil || len(result.Errors) == 0 {
			t.Fatal("expected terminal cursor error", result)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	frame(t, tail, "")
}

// A set operation changes only the difference. The independent key lets
// clients keep references to the same membership across replacements.
func TestMembershipIdentity(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		key := "INTEGER PRIMARY KEY AUTOINCREMENT"
		switch d.(type) {
		case postgres.Dialect:
			key = "INTEGER GENERATED ALWAYS AS IDENTITY PRIMARY KEY"
		case mysql.Dialect:
			key = "INTEGER AUTO_INCREMENT PRIMARY KEY"
		}
		for _, table := range []string{"owners", "groupset"} {
			exec(t, db, "CREATE TABLE "+table+"(id INTEGER PRIMARY KEY,tenant_id VARCHAR(8) NOT NULL)")
			t.Cleanup(func() { exec(t, db, "DROP TABLE "+table) })
			exec(t, db, "INSERT INTO "+table+" VALUES(1,'A'),(2,'A'),(3,'B')")
		}
		exec(t, db, "CREATE TABLE bindings(rule_id "+key+",owner_id INTEGER NOT NULL,group_id INTEGER NOT NULL,tenant_id VARCHAR(8) NOT NULL,UNIQUE(owner_id,group_id,tenant_id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE bindings") })
		exec(t, db, "INSERT INTO bindings(owner_id,group_id,tenant_id) VALUES(1,1,'A'),(1,1,'B')")
		cfg := engine.Config{Policy: policy, Many: []engine.Many{{Table: "bindings", Set: "setGroups", From: engine.End{Table: "owners", Column: "owner_id"}, To: engine.End{Table: "groupset", Column: "group_id"}}}}
		e := setup(t, db, d, &cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		id := func(tenant string, group int) int {
			t.Helper()
			var v int
			if err := db.QueryRow("SELECT rule_id FROM bindings WHERE tenant_id="+d.Bind(1)+" AND owner_id=1 AND group_id="+d.Bind(2), tenant, group).Scan(&v); err != nil {
				t.Fatal(err)
			}
			return v
		}
		a, b := id("A", 1), id("B", 1)
		change := func(before, after string) {
			t.Helper()
			success(t, e.Execute(ctx, "mutation{setGroups(changes:[{id:1,expectedIds:["+before+"],ids:["+after+"]}])}", "", nil))
		}
		change("1", "2,1,1")
		second := id("A", 2)
		change("1,2", "1,2")
		if id("A", 1) != a || id("A", 2) != second {
			t.Fatal("retained membership changed identity")
		}
		result := e.Execute(ctx, `mutation{a:setGroups(changes:[{id:1,expectedIds:[1,2],ids:[2]}]) b:setGroups(changes:[{id:2,expectedIds:[],ids:[3]}])}`, "", nil)
		if len(result.Errors) == 0 || id("A", 1) != a {
			t.Fatal("failed mutation changed membership")
		}
		change("1,2", "2")
		change("2", "1,2")
		if id("A", 1) == a || id("A", 2) != second || id("B", 1) != b {
			t.Fatal("unexpected membership identity")
		}
		rows := success(t, e.Execute(ctx, `{bindings(orderBy:{groupId:asc}){ruleId groupId}}`, "", nil))["bindings"].([]any)
		if len(rows) != 2 || rows[0].(map[string]any)["ruleId"] != fmt.Sprint(id("A", 1)) || rows[1].(map[string]any)["ruleId"] != fmt.Sprint(second) {
			t.Fatal(rows)
		}

		exec(t, db, "ALTER TABLE bindings ADD COLUMN priority SMALLINT")
		cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{{
			Table: "bindings", Operations: []string{"list", "get", "update"}, Writable: []string{"priority"},
		}}}
		e = setup(t, db, d, &cfg)
		const update = `mutation($id:ID!){bindings(changes:[{id:$id,expected:{priority:{isNull:true}},patch:{priority:7}}]){ruleId priority}}`
		if r := e.Execute(ctx, update, "", map[string]any{"id": b}); len(r.Errors) == 0 {
			t.Fatal("updated another tenant")
		}
		success(t, e.Execute(ctx, update, "", map[string]any{"id": second}))
		change("1,2", "2")
		change("2", "1,2")
		var stored int
		if err := db.QueryRow("SELECT priority FROM bindings WHERE rule_id="+d.Bind(1), second).Scan(&stored); err != nil || stored != 7 {
			t.Fatal(stored, err)
		}
		if err := db.QueryRow("SELECT count(priority) FROM bindings").Scan(&stored); err != nil || stored != 1 {
			t.Fatal(stored, err)
		}
		if r := e.Execute(ctx, update, "", map[string]any{"id": second}); len(r.Errors) == 0 {
			t.Fatal("stale attribute edit accepted")
		}

	})
}

func TestInvalidMembershipIdentity(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE owners(id INTEGER PRIMARY KEY)")
	exec(t, db, "CREATE TABLE groupset(id INTEGER PRIMARY KEY)")
	cfg := engine.Config{Policy: policy, Many: []engine.Many{{Table: "bindings", Set: "setGroups", From: engine.End{Table: "owners", Column: "owner_id"}, To: engine.End{Table: "groupset", Column: "group_id"}}}}
	t.Run("attributes", func(t *testing.T) {
		exec(t, db, "CREATE TABLE bindings(rule_id INTEGER PRIMARY KEY,owner_id INTEGER NOT NULL,group_id INTEGER NOT NULL,priority SMALLINT,UNIQUE(owner_id,group_id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE bindings") })
		for _, r := range []engine.Resource{
			{Table: "bindings", Writable: []string{"priority"}},
			{Table: "bindings", Operations: []string{"list", "update"}},
			{Table: "bindings", Operations: []string{"list", "update"}, Writable: []string{"priority", "owner_id"}},
			{Table: "bindings", Operations: []string{"list", "update", "delete"}, Writable: []string{"priority"}},
		} {
			invalid := cfg
			invalid.Discovery = &engine.Discovery{Overrides: []engine.Resource{r}}
			if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, invalid); err == nil || !strings.Contains(err.Error(), "unexpected editable junction column priority") {
				t.Fatal(r.Operations, r.Writable, err)
			}
		}
	})
	for name, columns := range map[string]string{
		"no default":     "rule_id TEXT NOT NULL PRIMARY KEY,UNIQUE(owner_id,group_id))",
		"no unique pair": "rule_id INTEGER PRIMARY KEY)",
		"business data":  "rule_id INTEGER PRIMARY KEY,active INTEGER NOT NULL DEFAULT 1,UNIQUE(owner_id,group_id))",
		"composite":      "rule_id INTEGER NOT NULL DEFAULT 1,PRIMARY KEY(rule_id,owner_id),UNIQUE(owner_id,group_id))",
		"without rowid":  "rule_id INTEGER PRIMARY KEY,UNIQUE(owner_id,group_id)) WITHOUT ROWID",
		"descending":     "rule_id INTEGER PRIMARY KEY DESC,UNIQUE(owner_id,group_id))",
	} {
		t.Run(name, func(t *testing.T) {
			exec(t, db, "CREATE TABLE bindings(owner_id INTEGER NOT NULL,group_id INTEGER NOT NULL,"+columns)
			t.Cleanup(func() { exec(t, db, "DROP TABLE bindings") })
			if _, err := engine.New(t.Context(), db, sqlite.Dialect{}, cfg); err == nil || !strings.Contains(err.Error(), "editable junction") && !strings.Contains(err.Error(), "unique endpoint pair") {
				t.Fatal(err)
			}
		})
	}
}
