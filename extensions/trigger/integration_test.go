package trigger_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/trigger"
	_ "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

type identity struct{}

func policy(ctx context.Context, a engine.Access) (engine.Grant, error) {
	tenant, _ := ctx.Value(identity{}).(string)
	if tenant == "" {
		return engine.Grant{}, errors.New("denied")
	}
	return engine.Grant{Tenant: tenant}, nil
}
func configured() *engine.Config {
	return &engine.Config{Policy: policy, Resources: []engine.Resource{{Name: "Product", Table: "products", Tenant: "tenant", Fields: []string{"id", "name"}, Writable: []string{"name"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}}}}
}
func database(t testing.TB, driver, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open(driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
func sqliteDB(t testing.TB) *sql.DB {
	return database(t, "sqlite", filepath.Join(t.TempDir(), "test.db")+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)")
}
func exec(t testing.TB, db *sql.DB, s string) {
	t.Helper()
	if _, err := db.Exec(s); err != nil {
		t.Fatal(err)
	}
}
func success(t testing.TB, r *gql.Result) map[string]any {
	t.Helper()
	if len(r.Errors) > 0 {
		t.Fatal(r.Errors)
	}
	return r.Data.(map[string]any)
}
func setup(t testing.TB, db *sql.DB, d catalog.Dialect, c *engine.Config) *engine.Engine {
	t.Helper()
	e, err := engine.New(context.Background(), db, d, *c)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func testDatabases(t *testing.T, run func(*testing.T, *sql.DB, catalog.Dialect)) {
	for _, tc := range []struct {
		driver, env string
		dialect     catalog.Dialect
	}{
		{"sqlite", "", sqlite.Dialect{}}, {"pgx", "GQL2SQL_TEST_POSTGRES", postgres.Dialect{}}, {"mysql", "GQL2SQL_TEST_MYSQL", mysql.Dialect{}},
	} {
		t.Run(tc.driver, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip("requires disposable database")
			}
			if tc.env == "" {
				dsn = ":memory:"
			}
			db := database(t, tc.driver, dsn)
			if tc.env == "" {
				db.SetMaxOpenConns(1)
			}
			run(t, db, tc.dialect)
		})
	}
}

func frame(t *testing.T, stream <-chan *gql.Result, want string) {
	t.Helper()
	select {
	case r, ok := <-stream:
		if !ok && want == "" {
			return
		}
		if !ok {
			t.Fatal("closed early")
		}
		got, err := json.Marshal(success(t, r))
		if err != nil || string(got) != want {
			t.Fatalf("got %s want %s", got, want)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subscription timeout")
	}
}

func install(t *testing.T, db *sql.DB, d catalog.Dialect, resources ...engine.Resource) engine.Revision {
	t.Helper()
	if err := trigger.Migrate(t.Context(), db, d, resources...); err != nil {
		t.Fatal(err)
	}
	read, err := trigger.Open(t.Context(), db, d, resources...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec(t, db, "DROP TABLE __gql2sql_revisions") })
	return read
}
func TestDialects(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		idKey := "integer primary key"
		switch d.(type) {
		case mysql.Dialect:
			idKey += " auto_increment"
		case postgres.Dialect:
			idKey = "serial primary key"
		}
		// Refuse to take over any existing fixture.
		exec(t, db, "CREATE TABLE brands(id integer primary key,tenant varchar(40) NOT NULL,name varchar(80) NOT NULL)")
		t.Cleanup(func() { exec(t, db, "DROP TABLE brands") })
		exec(t, db, "INSERT INTO brands VALUES(1,'A','visible'),(2,'B','private')")
		exec(t, db, "CREATE TABLE products(id "+idKey+", tenant varchar(40) NOT NULL,name varchar(80) NOT NULL,brand integer,quantity integer NOT NULL DEFAULT 0, FOREIGN KEY (brand) REFERENCES brands(id))")
		t.Cleanup(func() { exec(t, db, "DROP TABLE products") })
		cfg := configured()
		cfg.Resources[0].Relations = map[string]string{"maker": "brand"}
		cfg.Resources[0].Fields = append(cfg.Resources[0].Fields, "quantity")
		cfg.Resources[0].Groups = []string{"name"}
		cfg.Resources[0].Sums = []string{"quantity"}
		cfg.Resources = append(cfg.Resources, engine.Resource{Name: "Brand", Table: "brands", Tenant: "tenant", Fields: []string{"id", "name"}})
		cfg.Revision = install(t, db, d, cfg.Resources...)
		var calls atomic.Int32
		cfg.Resources[0].Loaders = map[string]engine.Loader{"label": {Key: "name", Load: func(_ context.Context, _ engine.Runner, keys []string) (map[string]any, error) {
			calls.Add(1)
			out := map[string]any{}
			for _, k := range keys {
				out[k] = "item " + k
			}
			return out, nil
		}}}
		e := setup(t, db, d, cfg)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		b := context.WithValue(t.Context(), identity{}, "B")
		create := `mutation Add($name:String!){products(insert:{name:$name}){__typename}}`
		for _, name := range []string{"one", "two"} {
			success(t, e.Execute(ctx, create, "Add", map[string]any{"name": name}))
		}
		success(t, e.Execute(b, create, "Add", map[string]any{"name": "hidden"}))
		peer := setup(t, db, d, cfg)
		foreign := "{products{maker{name}}}"
		first := success(t, peer.Execute(ctx, foreign, "", nil))
		if first["products"].([]any)[0].(map[string]any)["maker"] != nil {
			t.Fatal(first)
		}
		exec(t, db, "UPDATE products SET brand=1 WHERE name='one'")
		exec(t, db, "UPDATE products SET brand=2 WHERE name='two'")
		before, err := cfg.Revision(ctx, db, engine.Dependency{Table: "products", Tenant: "B"})
		if err != nil {
			t.Fatal(err)
		}
		exec(t, db, "UPDATE products SET name='one' WHERE name='one' AND tenant='A'")
		after, err := cfg.Revision(ctx, db, engine.Dependency{Table: "products", Tenant: "B"})
		if err != nil || before != after {
			t.Fatal("unrelated tenant clock changed", err)
		}
		changed := success(t, peer.Execute(ctx, foreign, "", nil))["products"].([]any)
		if changed[0].(map[string]any)["maker"].(map[string]any)["name"] != "visible" || changed[1].(map[string]any)["maker"] != nil {
			t.Fatal(changed)
		}

		batch := success(t, e.Execute(ctx, `{brands(where:{id:{in:["1","2","1"]}}){id name}}`, "", nil))["brands"].([]any)
		if len(batch) != 1 || batch[0].(map[string]any)["name"] != "visible" {
			t.Fatal(batch)
		}
		if empty := success(t, e.Execute(ctx, "{brands(where:{id:{in:[]}}){id}}", "", nil))["brands"].([]any); len(empty) != 0 {
			t.Fatal(empty)
		}

		stats := success(t, e.Execute(ctx, "{summary:products(distinct:[name]){name count:countRows sumQuantity}}", "", nil))
		if groups := stats["summary"].([]any); len(groups) != 2 || groups[0].(map[string]any)["sumQuantity"] != "0" {
			t.Fatal(stats)
		}
		listing := `query {products{...Fields} totals:products{countRows}} fragment Fields on Products{id name label}`
		r := success(t, e.Execute(ctx, listing, "", nil))
		rows := r["products"].([]any)
		if len(rows) != 2 || r["totals"].([]any)[0].(map[string]any)["countRows"] != "2" || calls.Load() != 1 {
			t.Fatalf("result=%v batches=%d", r, calls.Load())
		}
		id := rows[0].(map[string]any)["id"]
		update := `mutation($id:ID!){products(update:{name:"changed"},where:{id:{eq:$id}}){__typename}}`
		if rows := success(t, e.Execute(b, update, "", map[string]any{"id": id}))["products"].([]any); len(rows) != 0 {
			t.Fatal("cross-tenant write")
		}
		if rows := success(t, e.Execute(ctx, update, "", map[string]any{"id": id}))["products"].([]any); len(rows) != 1 {
			t.Fatal("update")
		}
		del := `mutation($id:ID!){products(delete:true,where:{id:{eq:$id}}){__typename}}`
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		success(t, e.ExecuteOn(ctx, tx, del, "", map[string]any{"id": id}))
		if success(t, e.ExecuteOn(ctx, tx, "{totals:products{countRows}}", "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "1" {
			t.Fatal("read your writes")
		}
		if err := tx.Rollback(); err != nil {
			t.Fatal(err)
		}
		if success(t, e.Execute(ctx, "{totals:products{countRows}}", "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "2" {
			t.Fatal("rollback")
		}
		success(t, e.Execute(ctx, `{__schema{queryType{name} mutationType{name}}}`, "", nil))
		if len(e.Execute(t.Context(), listing, "", nil).Errors) == 0 {
			t.Fatal("missing identity allowed")
		}
		if len(e.Execute(ctx, "{products{tenant}}", "", nil).Errors) == 0 {
			t.Fatal("hidden field exposed")
		}
	})
}
func TestConcurrentCacheAndFragments(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	c := configured()
	c.Revision = install(t, db, sqlite.Dialect{}, c.Resources...)
	e := setup(t, db, sqlite.Dialect{}, c)
	const query = `query($show:Boolean!){products{...Names @include(if:$show) id}} fragment Names on Products{label:name second:name}`
	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.WithValue(t.Context(), identity{}, "A")
			for j := range 10 {
				result := e.Execute(ctx, query, "", map[string]any{"show": (i+j)%2 == 0})
				if len(result.Errors) > 0 {
					t.Error(result.Errors)
					return
				}
			}
		}()
	}
	exec(t, db, "INSERT INTO products VALUES(1,'A','fresh')")
	wg.Wait()
}
func TestClockMoveRollbackAndRecovery(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text not null,name text not null)")
	c := configured()
	c.Revision = install(t, db, sqlite.Dialect{}, c.Resources...)
	a, b := setup(t, db, sqlite.Dialect{}, c), setup(t, db, sqlite.Dialect{}, c)
	ctxA := context.WithValue(t.Context(), identity{}, "A")
	ctxB := context.WithValue(t.Context(), identity{}, "B")
	count := func(e *engine.Engine, ctx context.Context, want string) {
		t.Helper()
		r := success(t, e.Execute(ctx, "{totals:products{countRows} products{id}}", "", nil))
		if r["totals"].([]any)[0].(map[string]any)["countRows"] != want {
			t.Fatal(r, want)
		}
	}
	count(a, ctxA, "0")
	count(b, ctxA, "0")
	count(b, ctxB, "0")
	exec(t, db, "INSERT INTO products VALUES(1,'A','seed')")
	count(a, ctxA, "1")
	count(b, ctxA, "1")
	count(b, ctxB, "0")
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("UPDATE products SET tenant='B'"); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	count(a, ctxA, "1")
	count(b, ctxB, "0")
	exec(t, db, "UPDATE products SET tenant='B'")
	count(a, ctxA, "0")
	count(b, ctxB, "1")
}

const unusedSubscription = `managed:{eq:true},kind:{eq:"subscription"},not:{observers:{id:{isNull:false}}}`

func observerFixture(t *testing.T, db *sql.DB, d catalog.Dialect) *engine.Engine {
	t.Helper()
	if _, ok := d.(sqlite.Dialect); ok {
		exec(t, db, "PRAGMA foreign_keys=ON")
	}
	exec(t, db, `CREATE TABLE saved_docs(id INTEGER PRIMARY KEY, owner_ref VARCHAR(10) NOT NULL,name VARCHAR(50) NOT NULL,kind VARCHAR(20) NOT NULL,managed BOOLEAN NOT NULL)`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE saved_docs") })
	exec(t, db, `CREATE TABLE observers(id INTEGER PRIMARY KEY,owner_ref VARCHAR(10) NOT NULL,doc_id INTEGER NOT NULL, UNIQUE(id,owner_ref), FOREIGN KEY(doc_id) REFERENCES saved_docs(id))`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE observers") })
	exec(t, db, `CREATE TABLE observer_events(id INTEGER PRIMARY KEY, observer_id INTEGER NOT NULL,owner_ref VARCHAR(10) NOT NULL,FOREIGN KEY(observer_id,owner_ref) REFERENCES observers(id,owner_ref) ON DELETE CASCADE)`)
	t.Cleanup(func() { exec(t, db, "DROP TABLE observer_events") })
	exec(t, db, `INSERT INTO saved_docs VALUES(1,'A','live_routes','subscription',true),(2,'A','stale_routes','subscription',true),(3,'A','user_subscription','subscription',false),(4,'A','plain_query','query',false),(5,'B','stale_routes','subscription',true),(6,'A','generated_query','query',true)`)
	exec(t, db, "INSERT INTO observers VALUES(1,'A',1)")
	return setup(t, db, d, &engine.Config{Policy: policy, Resources: []engine.Resource{
		{Table: "saved_docs", Tenant: "owner_ref", Fields: []string{"id", "name", "kind", "managed"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}},
		{Table: "observers", Relations: map[string]string{"doc": "doc_id"}, Tenant: "owner_ref", Fields: []string{"id", "doc_id"}, Operations: []string{"get", "list", "count", "stats", "create", "update", "delete"}},
	}})
}

// GraphJin serv/watches_test.go:1070-1138. Keep the original user documents.
func TestWatchArtifacts(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		api := observerFixture(t, db, d)
		ctx := context.WithValue(t.Context(), identity{}, "A")
		const preview = `{savedDocs(where:{` + unusedSubscription + `}){id name}}`
		const remove = `mutation{savedDocs(where:{id:{eq:2},` + unusedSubscription + `},delete:true,expectedCount:1){id name}}`
		check := func(doc string, want []any) {
			t.Helper()
			got := success(t, api.Execute(ctx, doc, "", nil))
			if !reflect.DeepEqual(got["savedDocs"], want) {
				t.Fatal(got, want)
			}
		}
		target := []any{map[string]any{"id": "2", "name": "stale_routes"}}
		check(preview, target)
		exec(t, db, "INSERT INTO observers VALUES(2,'A',2)")
		if r := api.Execute(ctx, remove, "", nil); r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" {
			t.Fatal(r)
		}
		exec(t, db, "DELETE FROM observers WHERE id=2")
		check(preview, target)
		check(remove, target)
		check(preview, []any{})
		rows, err := db.Query("SELECT id,owner_ref,name FROM saved_docs ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var id int
			var owner, name string
			if err := rows.Scan(&id, &owner, &name); err != nil {
				t.Fatal(err)
			}
			got = append(got, fmt.Sprint(id, owner, "/", name))
		}
		if rows.Err() != nil || !reflect.DeepEqual(got, []string{"1A/live_routes", "3A/user_subscription", "4A/plain_query", "5B/stale_routes", "6A/generated_query"}) {
			t.Fatal(rows.Err(), got)
		}
	})
}

// GraphJin serv/watches_test.go:906-1069. Bind cleanup to the deleted row's
// document, including when two rules shared one generated subscription.
func TestWatchCascade(t *testing.T) {
	testDatabases(t, func(t *testing.T, db *sql.DB, d catalog.Dialect) {
		api := observerFixture(t, db, d)
		exec(t, db, "INSERT INTO observers VALUES(2,'A',1),(3,'A',3),(4,'B',5)")
		exec(t, db, "INSERT INTO observer_events VALUES(11,1,'A'),(12,1,'A'),(21,2,'A'),(31,3,'A'),(41,4,'B')")
		eventsResource := engine.Resource{Name: "ObserverEvent", Table: "observer_events", Tenant: "owner_ref", Fields: []string{"id"}}
		source := engine.Resource{Name: "Observer", Table: "observers", Tenant: "owner_ref"}
		for _, bad := range []engine.Resource{eventsResource, {Table: "missing"}} {
			if err := trigger.Migrate(t.Context(), db, d, eventsResource, bad); err == nil {
				t.Fatal("invalid source accepted", bad)
			}
		}
		read := install(t, db, d, eventsResource, source)
		peer := setup(t, db, d, &engine.Config{Resources: []engine.Resource{eventsResource}, Policy: policy, Revision: read, Refresh: 15 * time.Millisecond})
		revision := func(owner string) string {
			t.Helper()
			v, err := read(t.Context(), db, engine.Dependency{Table: eventsResource.Table, Tenant: owner})
			if err != nil || v == "" {
				t.Fatal(v, err)
			}
			return v
		}
		before, other := revision("A"), revision("B")

		const remove = `mutation Remove($rule:ID!,$doc:ID!){
 observers(where:{id:{eq:$rule},docId:{eq:$doc}},expectedCount:1,delete:true){id}
 savedDocs(where:{id:{eq:$doc},` + unusedSubscription + `},delete:true){id}
 }`
		const rollback = `mutation Rollback{
 observers(where:{id:{eq:1}},expectedCount:1,delete:true){id}
 savedDocs(where:{id:{eq:5}},expectedCount:1,delete:true){id}
 }`
		api, err := api.WithDocuments([]string{remove, rollback})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(t.Context(), identity{}, "A")
		live, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := peer.Subscribe(live, `subscription{observerEvents{countRows}}`, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		frame(t, stream, `{"observerEvents":[{"countRows":"4"}]}`)
		verify := func(rules, events, docs []int) {
			t.Helper()
			expected := []any{}
			for _, id := range events {
				if id != 41 {
					expected = append(expected, map[string]any{"id": fmt.Sprint(id)})
				}
			}
			gotEvents := success(t, peer.Execute(ctx, `{observerEvents(orderBy:{id:asc}){id}}`, "", nil))
			if !reflect.DeepEqual(gotEvents["observerEvents"], expected) || revision("B") != other {
				t.Fatal(gotEvents, expected)
			}
			for table, want := range map[string][]int{"observers": rules, "observer_events": events, "saved_docs": docs} {
				rows, err := db.Query("SELECT id FROM " + table + " ORDER BY id")
				if err != nil {
					t.Fatal(err)
				}
				var got []int
				for rows.Next() {
					var id int
					if err := rows.Scan(&id); err != nil {
						t.Fatal(err)
					}
					got = append(got, id)
				}
				if rows.Err() != nil || !reflect.DeepEqual(got, want) {
					t.Fatal(table, rows.Err(), got, want)
				}
			}
		}
		type row = map[string]any
		verify([]int{1, 2, 3, 4}, []int{11, 12, 21, 31, 41}, []int{1, 2, 3, 4, 5, 6})
		for _, vars := range []row{nil, {"rule": "4", "doc": "5"}, {"rule": "1", "doc": "2"}} {
			doc := remove
			if vars == nil {
				doc = rollback
			}
			r := api.Execute(ctx, doc, "", vars)
			if r.Data != nil || len(r.Errors) != 1 || r.Errors[0].Message != "change target unavailable" {
				t.Fatal(r)
			}
			verify([]int{1, 2, 3, 4}, []int{11, 12, 21, 31, 41}, []int{1, 2, 3, 4, 5, 6})
		}
		if revision("A") != before {
			t.Fatal("rollback advanced revision")
		}
		drop := func(rule, doc string, removed []any) {
			t.Helper()
			got := success(t, api.Execute(ctx, remove, "", row{"rule": rule, "doc": doc}))
			if !reflect.DeepEqual(got, row{"observers": []any{row{"id": rule}}, "savedDocs": removed}) {
				t.Fatal(got)
			}
		}
		drop("1", "1", []any{})
		frame(t, stream, `{"observerEvents":[{"countRows":"2"}]}`)
		if revision("A") == before {
			t.Fatal("cascade did not advance revision")
		}
		verify([]int{2, 3, 4}, []int{21, 31, 41}, []int{1, 2, 3, 4, 5, 6})
		drop("2", "1", []any{row{"id": "1"}})
		frame(t, stream, `{"observerEvents":[{"countRows":"1"}]}`)
		verify([]int{3, 4}, []int{31, 41}, []int{2, 3, 4, 5, 6})
		drop("3", "3", []any{})
		frame(t, stream, `{"observerEvents":[{"countRows":"0"}]}`)
		cancel()
		frame(t, stream, "")
		verify([]int{4}, []int{41}, []int{2, 3, 4, 5, 6})
	})
}
