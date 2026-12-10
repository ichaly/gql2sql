package gql2sql_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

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
	}{{"sqlite3", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}}} {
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
				if a.Resource == deny || slices.Contains(a.Fields, "forbidden") {
					return engine.Grant{}, errors.New("denied")
				}
				g := engine.Grant{Tenant: "A"}
				if a.Resource == "MemberBadge" {
					g.Match = map[string]any{"active": 1}
				}
				return g, nil
			}}
			e := setup(t, db, d.dialect, &cfg)
			counter := &counting{Runner: db}
			data := success(t, e.ExecuteOn(t.Context(), counter, `query Page($n:Int!){listMember{badges(first:$n){label}}}`, "Page", map[string]any{"n": 1}))
			rows := data["listMember"].([]any)
			if fmt.Sprint(rows) != "[map[badges:[map[label:one]]] map[badges:[map[label:two]]] map[badges:[]]]" || counter.queries.Load() != 1 {
				t.Fatalf("SQL=%d rows=%v", counter.queries.Load(), rows)
			}
			counter.queries.Store(0)
			data = success(t, e.ExecuteOn(t.Context(), counter, `{getMember(id:1){a:badges(first:1){label} b:badges(after:1){id members{id}}}}`, "", nil))
			if fmt.Sprint(data["getMember"]) != "map[a:[map[label:one]] b:[map[id:2 members:[map[id:1] map[id:2]]]]]" || counter.queries.Load() != 1 {
				t.Fatal(data)
			}
			counter.queries.Store(0)
			data = success(t, e.ExecuteOn(t.Context(), counter, `{listMember(order:DESC_id, first:1, offset:1){badges(first:1){members(first:1){badges(first:1){label}}}}}`, "", nil))
			if fmt.Sprint(data["listMember"]) != "[map[badges:[map[members:[map[badges:[map[label:one]]]]]]]]" || counter.queries.Load() != 1 {
				t.Fatalf("nested collections: SQL=%d data=%v", counter.queries.Load(), data)
			}
			for _, deny = range []string{"Member", "MemberBadge", "Badge"} {
				if len(e.Execute(t.Context(), "{listMember{badges{id}}}", "", nil).Errors) == 0 {
					t.Fatal(deny)
				}
			}
			deny = ""
			cfg.Discovery = &engine.Discovery{Exclude: []string{"member_badges.badge_id"}}
			masked := setup(t, db, d.dialect, &cfg)
			if len(masked.Execute(t.Context(), "{listMember{badges{id}}}", "", nil).Errors) == 0 {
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
			data = success(t, manual.ExecuteOn(t.Context(), counter, "{getMember(id:1){badges{id}}}", "", nil))
			if fmt.Sprint(data["getMember"]) != "map[badges:[map[id:1]]]" || counter.queries.Load() != 1 {
				t.Fatal(data, counter.queries.Load())
			}
			cfg.Many = nil
			if r := setup(t, db, d.dialect, &cfg).Execute(t.Context(), "{listMember{badges{id}}}", "", nil); len(r.Errors) == 0 {
				t.Fatal("inferred unconstrained pair")
			}
			// Surrogate PK and a separate unique index also identify a junction.
			exec(t, db, "DROP TABLE member_badges")
			exec(t, db, "CREATE TABLE member_badges(id INTEGER PRIMARY KEY,member_id INTEGER NOT NULL,badge_id INTEGER NOT NULL,UNIQUE(badge_id,member_id), FOREIGN KEY(member_id) REFERENCES members(id), FOREIGN KEY(badge_id) REFERENCES badges(id))")
			exec(t, db, "INSERT INTO member_badges VALUES(1,1,2)")
			cfg.Policy = func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{Tenant: "A"}, nil }
			data = success(t, setup(t, db, d.dialect, &cfg).Execute(t.Context(), "{listMemberBadge{id} getMember(id:1){badges{id}}}", "", nil))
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
	data := success(t, e.Execute(context.WithValue(t.Context(), identity{}, "A"), `{getUser(id:"Alice"){following{id followers{id}}}}`, "", nil))
	if fmt.Sprint(data["getUser"]) != "map[following:[map[followers:[map[id:Alice]] id:Bob]]]" {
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
		data := success(t, e.ExecuteOn(ctx, c, `query($n:Int!){listUser(first:$n){roles{id}}}`, "", map[string]any{"n": n}))
		if len(data["listUser"].([]any)) != n || c.queries.Load() != 1 {
			t.Fatal(n, c.queries.Load())
		}
	}
}
func BenchmarkMany(b *testing.B) {
	e, c, ctx := manyFixture(b)
	b.ReportAllocs()
	for b.Loop() {
		success(b, e.ExecuteOn(ctx, c, "{listUser(first:100){roles{id}}}", "", nil))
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
	if r := setup(t, db, sqlite.Dialect{}, &cfg).Execute(ctx, "{listUser{roles{id}}}", "", nil); len(r.Errors) == 0 {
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
		{"sqlite3", "", "", sqlite.Dialect{}},
		{"sqlite3", "", "_loc=America%2FNew_York", sqlite.Dialect{}},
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
			want := success(t, e.Execute(ctx, "{listSample{"+fields+"}}", "", nil))["listSample"].([]any)[0]
			counter := &counting{Runner: db}
			got := success(t, e.ExecuteOn(ctx, counter, "{listEntry{sample{"+fields+"}}}", "", nil))["listEntry"].([]any)
			if !reflect.DeepEqual(want, got[0].(map[string]any)["sample"]) || got[1].(map[string]any)["sample"] != nil || counter.queries.Load() != 1 {
				t.Fatalf("direct=%v nested=%v queries=%d", want, got, counter.queries.Load())
			}
		})
	}
}
