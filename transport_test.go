package gql2sql_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/change"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	gql "github.com/gql-go/graphql"
)

func TestHTTPActionAndLive(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text)")
	c := configured()
	c.Refresh = 20 * time.Millisecond
	c.Actions = map[string]engine.Action{"retire": {Resource: "Product", Type: gql.Boolean, Run: func(ctx context.Context, sql engine.Runner, grant engine.Grant, args map[string]any) (any, error) {
		if _, err := sql.ExecContext(ctx, "DELETE FROM products WHERE tenant=?", grant.Tenant); err != nil {
			return nil, err
		}
		return nil, errors.New("domain rejected operation")
	}}}
	e := setup(t, db, sqlite.Dialect{}, c)
	ctx, cancel := context.WithTimeout(context.WithValue(t.Context(), identity{}, "A"), 3*time.Second)
	defer cancel()
	stream, err := e.Subscribe(ctx, "subscription{products{name}}", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	receive := func() []any {
		t.Helper()
		select {
		case r := <-stream:
			if r == nil {
				t.Fatal("early close")
			}
			return success(t, r)["products"].([]any)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return nil
		}
	}
	if len(receive()) != 0 {
		t.Fatal("expected empty snapshot")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, "A")))
	}))
	defer server.Close()
	payload, _ := json.Marshal(map[string]any{"query": `mutation{products(insert:{name:"from HTTP"}){__typename}}`})
	r, err := http.Post(server.URL, "application/json", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	if r.StatusCode != 200 || !bytes.Contains(body, []byte(`"products":[{"__typename":"Products"}]`)) {
		t.Fatal(r.StatusCode, string(body))
	}
	if len(receive()) != 1 {
		t.Fatal("missing update")
	}
	result := e.Execute(ctx, "mutation{retire}", "", nil)
	if len(result.Errors) == 0 {
		t.Fatal("expected rollback")
	}
	if success(t, e.Execute(ctx, "{totals:products{countRows}}", "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "1" {
		t.Fatal("failed action committed")
	}
	cancel()
	select {
	case _, open := <-stream:
		if open {
			t.Fatal("unexpected message")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription leak")
	}
}

// Count generated JSON wrappers separately so a redundant second SQL
// rendering cannot hide behind a single round trip.
type projectionDialect struct {
	sqlite.Dialect
	lists atomic.Int32
}

func (my *projectionDialect) JSONList(page string) string {
	my.lists.Add(1)
	return my.Dialect.JSONList(page)
}

func TestRenderChosenProjection(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY, tenant TEXT, name TEXT)")
	exec(t, db, "INSERT INTO products VALUES (1,'A','pencil'),(2,'B','hidden')")
	d := new(projectionDialect)
	e := setup(t, db, d, configured())
	ctx := context.WithValue(t.Context(), identity{}, "A")
	for _, tc := range []struct {
		doc, want string
		lists     int32
	}{
		{`{products(id:1){name}}`, `{"products":[{"name":"pencil"}]}`, 0},
		{`query($skip:Boolean!){one:products(id:1){name} two:products(id:2) @skip(if:$skip){id}}`, `{"one":[{"name":"pencil"}]}`, 0},
		{`{one:products(id:1){name} two:products(id:2){id}}`, `{"one":[{"name":"pencil"}],"two":[]}`, 2},
	} {
		d.lists.Store(0)
		counter := &counting{Runner: db}
		got, err := json.Marshal(success(t, e.ExecuteOn(ctx, counter, tc.doc, "", map[string]any{"skip": true})))
		if err != nil || string(got) != tc.want || d.lists.Load() != tc.lists || counter.queries.Load() != 1 {
			t.Fatalf("%s: data %s, SQL %d, JSON lists %d, err %v", tc.doc, got, counter.queries.Load(), d.lists.Load(), err)
		}
	}
}

func TestSQLCountBound(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE brands(id INTEGER PRIMARY KEY,tenant text,name text)")
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text,brand INTEGER REFERENCES brands(id))")
	exec(t, db, "INSERT INTO brands VALUES(1,'A','brand')")
	exec(t, db, `WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100) INSERT INTO products SELECT i,'A','x',1 FROM n`)
	c := configured()
	c.Resources[0].Relations = map[string]string{"maker": "brand"}
	c.Resources = append(c.Resources, engine.Resource{Name: "Brand", Table: "brands", Tenant: "tenant", Fields: []string{"name"}})
	e := setup(t, db, sqlite.Dialect{}, c)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	for _, n := range []int{1, 50, 100} {
		counter := &counting{Runner: db}
		success(t, e.ExecuteOn(ctx, counter, `query($n:Int!){products(limit:$n){name maker{name}}}`, "", map[string]any{"n": n}))
		if counter.queries.Load() != 1 {
			t.Fatalf("%d rows needed %d SQL queries", n, counter.queries.Load())
		}
	}
}

type counting struct {
	engine.Runner
	queries atomic.Int32
	execs   atomic.Int32
}

func (my *counting) QueryContext(ctx context.Context, sql string, args ...any) (*sql.Rows, error) {
	my.queries.Add(1)
	return my.Runner.QueryContext(ctx, sql, args...)
}
func (my *counting) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	my.execs.Add(1)
	return my.Runner.ExecContext(ctx, query, args...)
}

func TestConcurrentCacheAndFragments(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text)")
	c := configured()
	clock, err := change.New(sqlite.Dialect{}, c.Resources[0])
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := clock.Migration("Product")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ddl {
		exec(t, db, s)
	}
	c.Revision = clock.Revision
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
func TestScopedStats(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,owner text,name text,amount integer)")
	exec(t, db, "INSERT INTO products VALUES(1,'A','alice','same',4),(2,'A','bob','same',7),(3,'A','alice','same',5)")
	c := configured()
	c.Resources[0].Fields = append(c.Resources[0].Fields, "amount")
	c.Resources[0].Groups = []string{"name"}
	c.Resources[0].Sums = []string{"amount"}
	c.Policy = func(ctx context.Context, a engine.Access) (engine.Grant, error) {
		return engine.Grant{Tenant: "A", Match: map[string]any{"owner": "alice"}}, nil
	}
	e := setup(t, db, sqlite.Dialect{}, c)
	r := success(t, e.Execute(t.Context(), "{summary:products(distinct:[name]){name count:countRows sumAmount} products(id:2){name}}", "", nil))
	group := r["summary"].([]any)[0].(map[string]any)
	if group["count"] != "2" || group["sumAmount"] != "9" || len(r["products"].([]any)) != 0 {
		t.Fatal(r)
	}
	if rows := success(t, e.Execute(t.Context(), "mutation{products(delete:true,where:{id:{eq:2}}){__typename}}", "", nil))["products"].([]any); len(rows) != 0 {
		t.Fatal("owner restriction")
	}
}
func TestHTTPSubscription(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text)")
	c := configured()
	c.Refresh = 20 * time.Millisecond
	e := setup(t, db, sqlite.Dialect{}, c)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		e.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), identity{}, "A")))
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	const doc = "subscription{products{name}}"
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(doc)))
	connect := func(query string) *bufio.Reader {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "POST", srv.URL, strings.NewReader(persistedBody(query, hash, 1, 1)))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatal(res.Status, res.Header)
		}
		return bufio.NewReader(res.Body)
	}
	reader := connect(doc)
	read := func() string {
		t.Helper()
		var frame strings.Builder
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				t.Fatal(err)
			}
			if line == "\n" {
				return frame.String()
			}
			frame.WriteString(line)
		}
	}
	if got := read(); !strings.Contains(got, `"products":[]`) {
		t.Fatal(got)
	}
	reader = connect("")
	if got := read(); !strings.Contains(got, `"products":[]`) {
		t.Fatal(got)
	}
	exec(t, db, "INSERT INTO products VALUES(1,'A','external')")
	if got := read(); !strings.Contains(got, "external") {
		t.Fatal(got)
	}
}
func TestAtomicMutation(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text UNIQUE)")
	e := setup(t, db, sqlite.Dialect{}, configured())
	ctx := context.WithValue(t.Context(), identity{}, "A")
	r := e.Execute(ctx, `mutation{a:products(insert:{name:"same"}){__typename} b:products(insert:{name:"same"}){__typename}}`, "", nil)
	if len(r.Errors) == 0 || r.Data != nil {
		t.Fatal(r)
	}
	if success(t, e.Execute(ctx, "{totals:products{countRows}}", "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "0" {
		t.Fatal("partial commit")
	}
}
func TestClockMoveRollbackAndRecovery(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text not null,name text not null)")
	c := configured()
	clock, err := change.New(sqlite.Dialect{}, c.Resources...)
	if err != nil {
		t.Fatal(err)
	}
	ddl, err := clock.Migration("Product")
	if err != nil {
		t.Fatal(err)
	}
	for _, stmt := range ddl {
		exec(t, db, stmt)
	}
	c.Revision = clock.Revision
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
func TestRegisteredDocumentsAndIntrospection(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text)")
	c := configured()
	c.Resources[0].Operations = []string{"list"}
	const schema = `{__schema{queryType{fields{name}} mutationType{name}}}`
	c.Documents = []string{schema}
	e := setup(t, db, sqlite.Dialect{}, c)
	r := success(t, e.Execute(t.Context(), schema, "", nil))
	doc := r["__schema"].(map[string]any)
	fields := doc["queryType"].(map[string]any)["fields"].([]any)
	if len(fields) != 1 || fields[0].(map[string]any)["name"] != "products" || doc["mutationType"] != nil {
		t.Fatal(r)
	}
	if len(e.Execute(t.Context(), "{products{id}}", "", nil).Errors) == 0 {
		t.Fatal("unregistered document")
	}
	if data, err := e.Introspect(t.Context()); err == nil || data != nil {
		t.Fatal("export bypassed document registration")
	}
	c.Documents = []string{engine.IntrospectionQuery}
	c.Authenticate = func(ctx context.Context, _ engine.Runner) (context.Context, error) {
		if ctx.Value(identity{}) == nil {
			return nil, errors.New("denied")
		}
		return ctx, nil
	}
	e = setup(t, db, sqlite.Dialect{}, c)
	if data, err := e.Introspect(t.Context()); err == nil || data != nil {
		t.Fatal("export bypassed authentication")
	}
	data, err := e.Introspect(context.WithValue(t.Context(), identity{}, "A"))
	if err != nil || !bytes.Contains(data, []byte(`"mutationType":null`)) || bytes.Contains(data, []byte(`"tenant"`)) {
		t.Fatalf("unexpected export: %v", err)
	}
	c.Authenticate = nil
	c.Documents = nil
	e = setup(t, db, sqlite.Dialect{}, c)
	if len(e.Execute(t.Context(), "{totals:products{countRows}}", "", nil).Errors) == 0 {
		t.Fatal("undocumented capability")
	}
}
func TestSQLiteIntegerPrecision(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,tenant text,name text,amount integer)")
	exec(t, db, "INSERT INTO products VALUES(1,'A','exact',9007199254740993)")
	c := configured()
	c.Resources[0].Fields = append(c.Resources[0].Fields, "amount")
	e := setup(t, db, sqlite.Dialect{}, c)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	r := success(t, e.Execute(ctx, "{products(id:1){amount}}", "", nil))
	if r["products"].([]any)[0].(map[string]any)["amount"] != "9007199254740993" {
		t.Fatal(r)
	}
	c.NumericScalars = true
	e = setup(t, db, sqlite.Dialect{}, c)
	body, err := json.Marshal(success(t, e.Execute(ctx, "{products(id:1){amount}}", "", nil)))
	if err != nil || string(body) != `{"products":[{"amount":9007199254740993}]}` {
		t.Fatal(string(body), err)
	}

}
func TestRevisionFailureReadsThrough(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text)")
	c := configured()
	var offline atomic.Bool
	var reports atomic.Int32
	c.Revision = func(context.Context, engine.Runner, string, string) (string, error) {
		if offline.Load() {
			return "", errors.New("clock unavailable")
		}
		return "fixture-before-write", nil
	}
	c.OnError = func(context.Context, error) { reports.Add(1) }
	e := setup(t, db, sqlite.Dialect{}, c)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	query := "{totals:products{countRows}}"
	if success(t, e.Execute(ctx, query, "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "0" {
		t.Fatal("initial count")
	}
	offline.Store(true)
	exec(t, db, "INSERT INTO products VALUES(1,'A','external')")
	if success(t, e.Execute(ctx, query, "", nil))["totals"].([]any)[0].(map[string]any)["countRows"] != "1" || reports.Load() != 1 {
		t.Fatal("stale fallback")
	}
}
func TestParallelBuildAndIntrospection(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE products(id integer primary key,tenant text,name text)")
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e, err := engine.New(t.Context(), db, sqlite.Dialect{}, *configured())
			if err != nil {
				t.Error(err)
				return
			}
			if r := e.Execute(t.Context(), "{__schema{types{name}}}", "", nil); len(r.Errors) > 0 {
				t.Error(r.Errors)
			}
		}()
	}
	wg.Wait()
}

func TestNestedTransactionAndRevision(t *testing.T) {
	db := sqliteDB(t)
	exec(t, db, "CREATE TABLE brands(id INTEGER PRIMARY KEY,name TEXT)")
	exec(t, db, "CREATE TABLE products(id INTEGER PRIMARY KEY,brand_id INTEGER REFERENCES brands(id))")
	exec(t, db, "INSERT INTO brands VALUES(1,'initial')")
	exec(t, db, "INSERT INTO products VALUES(1,1),(2,1)")
	cfg := engine.Config{Policy: policy, Revision: func(context.Context, engine.Runner, string, string) (string, error) { return "fixed-root", nil }}
	loads := 0
	cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{{Table: "brands", Loaders: map[string]engine.Loader{
		"label": {Key: "id", Load: func(ctx context.Context, r engine.Runner, keys []string) (map[string]any, error) {
			loads++
			if len(keys) != 1 || keys[0] != "1" {
				t.Fatalf("unexpected loader keys %v", keys)
			}
			return map[string]any{"1": "loaded"}, nil
		}},
	}}}}
	e := setup(t, db, sqlite.Dialect{}, &cfg)
	ctx := context.WithValue(t.Context(), identity{}, "A")
	const query = "{products{brand{name label}}}"
	check := func(result *gql.Result, want string) {
		t.Helper()
		rows := success(t, result)["products"].([]any)
		if len(rows) != 2 {
			t.Fatalf("rows=%v", rows)
		}
		for _, r := range rows {
			brand := r.(map[string]any)["brand"].(map[string]any)
			if brand["name"] != want || brand["label"] != "loaded" {
				t.Fatal(brand)
			}
		}
	}
	check(e.Execute(ctx, query, "", nil), "initial")
	exec(t, db, "UPDATE brands SET name='committed'")
	check(e.Execute(ctx, query, "", nil), "committed")
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE brands SET name='pending'"); err != nil {
		t.Fatal(err)
	}
	counter := &counting{Runner: tx}
	check(e.ExecuteOn(ctx, counter, query, "", nil), "pending")
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	check(e.Execute(ctx, query, "", nil), "committed")
	if loads != 4 || counter.queries.Load() != 1 {
		t.Fatalf("loader calls=%d transaction queries=%d", loads, counter.queries.Load())
	}
}
