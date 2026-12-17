package graphjintest

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"math/big"
	"net/mail"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/mysql"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	up "github.com/dosco/graphjin/core/v3"
	_ "github.com/go-sql-driver/mysql"
	gql "github.com/gql-go/graphql"
	_ "github.com/jackc/pgx/v5/stdlib"
	_ "github.com/mattn/go-sqlite3"
)

type database struct {
	name, driver string
	dialect      catalog.Dialect
}

var replayDatabases = []database{{"sqlite", "sqlite3", sqlite.Dialect{}}, {"postgres", "pgx", postgres.Dialect{}}, {"mysql", "mysql", mysql.Dialect{}}}

type fixture struct {
	db     *sql.DB
	api    *engine.Engine
	schema clientSchema
}

func openFixture(t *testing.T, d database, dsn string) fixture {
	t.Helper()
	db, err := sql.Open(d.driver, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	var n int
	if err = db.QueryRow("SELECT count(*) FROM products").Scan(&n); err != nil || n != 100 {
		t.Fatalf("expected fresh upstream products fixture: %d, %v", n, err)
	}
	cfg := engine.Config{NumericScalars: true, DefaultLimit: 20, Refresh: 20 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	products := engine.Resource{Table: "products"}
	fixtureProductArrays(&products, d.dialect)
	cfg.Discovery = &engine.Discovery{Overrides: []engine.Resource{products}}
	api, err := engine.New(t.Context(), db, d.dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), api)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{db, api, schema}
}

func (my fixture) target(ctx context.Context, q string, vars map[string]any, subscription bool) (json.RawMessage, error) {
	var r *gql.Result
	if subscription {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		ch, err := my.api.Subscribe(ctx, q, "", vars)
		if err != nil {
			return nil, err
		}
		select {
		case r = <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	} else {
		tx, err := my.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback()
		r = my.api.ExecuteOn(ctx, tx, q, "", vars)
	}
	if r == nil {
		return nil, errors.New("empty response")
	}
	if len(r.Errors) > 0 {
		return nil, r.Errors[0]
	}
	return json.Marshal(r.Data)
}

func decode(b []byte) (any, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, err
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, fmt.Errorf("unexpected trailing JSON")
	}
	return v, nil
}

// Numbers compare by their exact mathematical value. Object key order does not
// matter; list order, nullability, field names and JSON scalar kinds do.
func difference(a, b any, path string) string {
	switch x := a.(type) {
	case map[string]any:
		// Diagnose content independently without accepting a shape change.
		if rows, ok := b.([]any); ok && len(rows) == 1 {
			reason := path + ": expected object, got singleton list"
			if detail := difference(x, rows[0], path+"[0]"); detail != "" {
				return reason + ", " + detail
			}
			return reason + " (item matches)"
		}
		y, ok := b.(map[string]any)
		if ok && len(x) == len(y) {
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				v, found := y[k]
				if !found {
					return path + "." + k + " missing"
				}
				if s := difference(x[k], v, path+"."+k); s != "" {
					return s
				}
			}
			return ""
		}
	case []any:
		y, ok := b.([]any)
		if ok && len(x) == len(y) {
			for i, v := range x {
				if s := difference(v, y[i], fmt.Sprintf("%s[%d]", path, i)); s != "" {
					return s
				}
			}
			return ""
		}
	case json.Number:
		if y, ok := b.(json.Number); ok {
			p, ok1 := new(big.Rat).SetString(x.String())
			q, ok2 := new(big.Rat).SetString(y.String())
			if ok1 && ok2 && p.Cmp(q) == 0 {
				return ""
			}
		}
	default:
		if reflect.DeepEqual(a, b) {
			return ""
		}
	}
	return fmt.Sprintf("%s: expected %T, got %T (value or size differs)", path, a, b)
}

var nonSQL = regexp.MustCompile(`(?i)(mongo|snowflake|clickhouse|oracle|cassandra|databricks|bigquery|redshift|mssql|openapi|fstable|filesystem|multidb|multi_database|codesql|workflows|hostedemu|control_plane|remoteAPI|remoteJoin|multiSource)`)
var fixtureReview = regexp.MustCompile(`(?i)(exploit|injection|adversarial|bypass|fuzz|crash|malicious|panic|overflow|sandbox|attack|unsafe|recursionlimit|depthlimit|securityreport)`)

func scope(s sample) string {
	label := s.path + "#" + s.function
	if nonSQL.MatchString(label) {
		return "other-surface"
	}
	if fixtureReview.MatchString(label) {
		return "review-fixture"
	}
	if strings.HasPrefix(s.path, "tests/") {
		return "integration"
	}
	if strings.HasPrefix(s.path, "core/") {
		return "compiler"
	}
	return "other-suite"
}
func short(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 220 {
		return string(r[:220])
	}
	return s
}

type verdict struct{ status, detail string }

func result(data json.RawMessage, err error, want json.RawMessage) verdict {
	if err != nil {
		return verdict{"rejected", short(err.Error())}
	}
	if want == nil {
		return verdict{"no-oracle", "executed without a verified reference result"}
	}
	a, err := decode(want)
	if err != nil {
		return verdict{"no-oracle", "invalid expected JSON"}
	}
	b, err := decode(data)
	if err != nil {
		return verdict{"mismatch", "invalid result JSON"}
	}
	if diff := difference(a, b, "data"); diff != "" {
		return verdict{"mismatch", diff}
	}
	return verdict{"matched", ""}
}

func TestResponseComparison(t *testing.T) {
	for _, tc := range []struct{ got, detail string }{
		{`{"v":[{"n":1}]}`, "(item matches)"},
		{`{"v":[{"n":2}]}`, "data.v[0].n"},
	} {
		got := result([]byte(tc.got), nil, []byte(`{"v":{"n":1}}`))
		if got.status != "mismatch" || !strings.Contains(got.detail, tc.detail) {
			t.Fatal(tc, got)
		}
	}

	for _, test := range []struct{ got, want, status string }{
		{`{"v":1}`, `{"v":"1"}`, "mismatch"},
		{`{"v":[]}`, `{"v":null}`, "mismatch"},
		{`{"v":null}`, `{"v":[]}`, "mismatch"},
		{`{"v":{"id":1}}`, `{"v":[{"id":1}]}`, "mismatch"},
		{`{"v":[{"id":1},{"id":1}]}`, `{"v":[{"id":1}]}`, "mismatch"},
		{`{"v":[2,1]}`, `{"v":[1,2]}`, "mismatch"},
		{`{"v":9007199254740992}`, `{"v":9007199254740993}`, "mismatch"},
		{`{"v":1.00,"x":null}`, `{"x":null,"v":1}`, "matched"},
	} {
		if got := result([]byte(test.got), nil, []byte(test.want)).status; got != test.status {
			t.Fatal(test, got)
		}
	}
}

// Exercise GraphJin's search_headline_<column> convention separately from
// upstream assertion counts. The translator must use actual introspection.
func TestExplicitSearchHeadline(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	var fts bool
	if err := db.QueryRow("SELECT sqlite_compileoption_used('ENABLE_FTS5')").Scan(&fts); err != nil {
		t.Fatal(err)
	}
	if !fts {
		t.Skip("requires -tags sqlite_fts5")
	}
	if _, err = db.Exec(`CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT);
CREATE TABLE notes(id INTEGER PRIMARY KEY,user_id INTEGER REFERENCES users(id),title TEXT,body_text TEXT);
INSERT INTO users VALUES(1,'A'),(2,'B');
INSERT INTO notes VALUES(1,1,'green','Tea leaves'),(2,2,'tea','green pot'),(3,2,'other','coffee');
CREATE VIRTUAL TABLE notes_fts USING fts5(title,body_text,content='notes',content_rowid='id');
INSERT INTO notes_fts(notes_fts) VALUES('rebuild')`); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	cfg := engine.Config{Discovery: &engine.Discovery{Overrides: []engine.Resource{
		{Table: "notes", Relations: map[string]string{"users": "user_id"}, Search: engine.Search{Columns: []string{"title", "body_text"}, Config: "notes_fts"}},
	}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }}
	api, err := engine.New(ctx, db, sqlite.Dialect{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	const doc = `{users(order_by:{id:asc}){name notes(search:$term){search_headline_title detail:search_headline_body_text}}}`
	values := map[string]any{"term": "green tea"}
	query, err := schema.explicit(doc, values)
	if err != nil {
		t.Fatal(err)
	}
	res := api.Execute(ctx, query, "", values)
	data, err := json.Marshal(res.Data)
	const want = `{"users":[{"name":"A","notes":[{"search_headline_title":"<b>green</b>","detail":"<b>Tea</b> leaves"}]},{"name":"B","notes":[{"search_headline_title":"<b>tea</b>","detail":"<b>green</b> pot"}]}]}`
	if len(res.Errors) != 0 || result(data, err, []byte(want)).status != "matched" {
		t.Fatal(query, res.Errors, string(data))
	}
}

func TestExplicitNestedLinks(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	checkNestedLinks(t, db, sqlite.Dialect{})
}

func checkNestedLinks(t *testing.T, db *sql.DB, dialect catalog.Dialect) {
	ctx := t.Context()
	for _, ddl := range []string{
		"CREATE TABLE writers(id INTEGER PRIMARY KEY)",
		"CREATE TABLE topics(id INTEGER PRIMARY KEY)",
		"INSERT INTO topics VALUES(7)",
		"CREATE TABLE stories(id INTEGER PRIMARY KEY,writer_id INTEGER NOT NULL,topic_id INTEGER,title VARCHAR(32) DEFAULT 'draft',FOREIGN KEY(writer_id) REFERENCES writers(id),FOREIGN KEY(topic_id) REFERENCES topics(id))",
	} {
		if _, err := db.ExecContext(ctx, ddl); err != nil {
			t.Fatal(err)
		}
	}
	defer func() {
		for _, name := range []string{"stories", "topics", "writers"} {
			if _, err := db.ExecContext(ctx, "DROP TABLE "+name); err != nil {
				t.Error(err)
			}
		}
	}()
	api, err := engine.New(ctx, db, dialect, engine.Config{
		Discovery:      &engine.Discovery{Overrides: []engine.Resource{{Table: "stories", Relations: map[string]string{"topic": "topic_id", "writer": "writer_id"}}}},
		NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	type row = map[string]any
	const doc = `mutation{writers(insert:$data){id stories(order_by:{id:asc}){id title topic{id}}}}`
	for _, invalid := range []row{{"topic_id": 7, "topic": row{"connect": 7}}, {"topic_id": 99}, {"unknown_id": 7}, nil} {
		first := row{"id": 1, "writer_id": 8, "topic_id": 7}
		maps.Copy(first, invalid)
		vars := row{"data": row{"id": 9, "stories": []any{first, row{"id": 2, "title": "second"}}}}
		q, err := schema.explicit(doc, vars)
		if err != nil {
			t.Fatal(err)
		}
		res := api.Execute(ctx, q, "", vars)
		if invalid != nil {
			var n int
			if err := db.QueryRowContext(ctx, "SELECT (SELECT COUNT(*) FROM writers)+(SELECT COUNT(*) FROM stories)").Scan(&n); err != nil || n != 0 || len(res.Errors) == 0 {
				t.Fatal(invalid, n, res.Errors, err)
			}
			continue
		}
		got, err := json.Marshal(res.Data)
		if len(res.Errors) > 0 || result(got, err, []byte(`{"writers":[{"id":9,"stories":[{"id":1,"title":"draft","topic":{"id":7}},{"id":2,"title":"second","topic":null}]}]}`)).status != "matched" {
			t.Fatal(q, vars, res.Errors, string(got))
		}
		var n int
		if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM stories WHERE writer_id=9 AND ((id=1 AND topic_id=7 AND title='draft') OR (id=2 AND topic_id IS NULL AND title='second'))").Scan(&n); err != nil || n != 2 {
			t.Fatal(err, n)
		}
	}
}

func TestExplicitOperations(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(`CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT, first_name TEXT, rate INTEGER, flags JSON);
 INSERT INTO users VALUES(1,'A',NULL,3,'{"active":false}');
 CREATE TABLE comments(id INTEGER PRIMARY KEY,reply_to_id INTEGER REFERENCES comments(id));
 INSERT INTO comments VALUES(1,NULL),(2,1),(3,2);
 CREATE TABLE notes(id INTEGER PRIMARY KEY,user_id INTEGER REFERENCES users(id), body TEXT);
 CREATE TABLE groups_list(id INTEGER PRIMARY KEY,user_ids TEXT NOT NULL,flags JSON);
 INSERT INTO notes VALUES(1,1,'a,b:c'),(2,1,'next')`); err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{NumericScalars: true, Discovery: &engine.Discovery{Overrides: []engine.Resource{{Table: "notes", Relations: map[string]string{"users": "user_id"}}, {Table: "groups_list", Arrays: map[string]engine.Array{"user_ids": {Type: gql.Int, Table: "users"}, "flags": {Type: gql.Int}}}, {Table: "users", Conditional: []string{"id"}, JSONKeys: map[string]map[string]engine.JSONKey{"flags": {"active": {Type: gql.Boolean}}}}}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), e)
	if err != nil {
		t.Fatal(err)
	}
	for _, selection := range []string{"aggregate{count} nodes{id}", "aggregate{count max{id}}", "aggregate{count(distinct:true)}", "aggregate @skip(if:true){count}"} {
		q, err := schema.explicit("{notes_aggregate{"+selection+"}}", nil)
		if err == nil && len(e.Execute(t.Context(), q, "", nil).Errors) == 0 {
			t.Fatal("silently discarded aggregate selection", q)
		}
	}
	for _, invalid := range []map[string]any{
		{"users": map[string]any{"connect": map[string]any{"id": []any{1}, "name": "wrong"}}},
		{"flags": map[string]any{"connect": map[string]any{"id": []any{1}}}},
	} {
		if !reflect.DeepEqual(schema.inputKeys(invalid, "GroupsListInsertRow"), invalid) {
			t.Fatal("unexpected key conversion", invalid)
		}
	}
	for i, doc := range []string{`mutation{users(id:1,update:$data){active}}`, `mutation{users(id:1,update:{flags:{active:false}}){active}}`} {
		vars := map[string]any{"data": map[string]any{"flags": map[string]any{"active": true}}}
		q, err := schema.explicit(doc, vars)
		if err != nil {
			t.Fatal(err)
		}
		r := e.Execute(t.Context(), q, "", vars)
		got, _ := json.Marshal(r.Data)
		if len(r.Errors) != 0 || string(got) != fmt.Sprintf(`{"users":[{"active":%t}]}`, i == 0) {
			t.Fatal(q, r.Errors, string(got))
		}
	}
	const byRole = `{users @add(ifRole:"user"){name} notes{id @remove(ifRole:"anon")}}`
	for role, want := range map[string]string{"anon": `{"notes":[{},{}]}`, "user": `{"users":[{"name":"A"}],"notes":[{"id":1},{"id":2}]}`} {
		vars := map[string]any{"role": "user"}
		q, err := schema.translate(byRole, vars, nil, role, nil)
		if err != nil {
			t.Fatal(err)
		}
		res := e.Execute(t.Context(), q, "", vars)
		data, err := json.Marshal(res.Data)
		if len(res.Errors) != 0 || result(data, err, []byte(want)).status != "matched" {
			t.Fatalf("%s: %s %v", q, data, res.Errors)
		}
	}
	for _, tc := range []struct {
		doc, expected string
		vars          map[string]any
	}{
		{`mutation{comments(insert:$data,where:{id:{in:[4,5,6]}}){id reply_to_id}}`, `{"comments":[{"id":4,"reply_to_id":null},{"id":5,"reply_to_id":4},{"id":6,"reply_to_id":5}]}`, map[string]any{"data": map[string]any{"id": 4, "comments": map[string]any{"find": "children", "id": 5, "comments": map[string]any{"find": "children", "id": 6}}}}},
		{`mutation{groupsList(insert:$data){users{id}}}`, `{"groupsList":[{"users":[{"id":1}]}]}`, map[string]any{"data": map[string]any{"id": 1, "users": map[string]any{"connect": map[string]any{"id": []any{1, 1}}}}}},
		{`{users{yes:id(includeIf:{id:{eq:1}}) no:id(skipIf:{id:{eq:1}})}}`, `{"users":[{"yes":1,"no":null}]}`, nil},
		{`{users(where:{flags_active:{eq:false}}){id active}}`, `{"users":[{"id":1,"active":false}]}`, nil},
		{`{users(where:{flags:{has_key_any:["active"]}}){id active}}`, `{"users":[{"id":1,"active":false}]}`, nil},
		{`{comments(id:3){comments(find:"parents",order_by:{id:desc}){id}}}`, `{"comments":[{"comments":[{"id":2},{"id":1}]}]}`, nil},
		{`{comments(id:1){replies:comments(find:"children"){count_id}}}`, `{"comments":[{"replies":[{"count_id":2}]}]}`, nil},
		{`mutation{comments(insert:$data,where:{id:{in:[3,17]}},order_by:{id:desc}){id reply_to_id}}`, `{"comments":[{"id":17,"reply_to_id":null},{"id":3,"reply_to_id":17}]}`, map[string]any{"data": map[string]any{"id": 17, "comments": map[string]any{"find": "children", "connect": map[string]any{"id": 3}}}}},
		{`{notes(distinct:$groups){user_id count_id}}`, `{"notes":[{"user_id":1,"count_id":2}]}`, map[string]any{"groups": []any{"user_id"}}},
		{`query($max:Int!=1){stats:notes_aggregate(where:{id:{lteq:$max}}){aggregate{total:count}}}`, `{"stats":[{"total":1}]}`, nil},
		{`{notes_aggregate(where:{id:{gt:2}}){aggregate{count}}}`, `{"notes_aggregate":[{"count":0}]}`, nil},
		{`{notes(where:{or:{id:{eq:$one},id:{eq:$two}}},order_by:{id:desc}) @object{id}}`, `{"notes":[{"id":2}]}`, map[string]any{"one": 1, "two": 2}},
		{`{notes @include(ifVar:$show){id body @skip(ifVar:$show)}}`, `{"notes":[{"id":1},{"id":2}]}`, map[string]any{"show": true}},
		{`{notes(order_by:{body:[$list,"asc"]}){id}}`, `{"notes":[{"id":2},{"id":1}]}`, map[string]any{"list": []any{"next", "a,b:c"}}},
		{`{notes(order_by:{id:[$list,"asc"]},where:{id:{in:$list}}){id}}`, `{"notes":[{"id":2},{"id":1}]}`, map[string]any{"list": []any{2, 1}}},
		{`{notes(order_by:{users:{name:asc},id:desc}){id}}`, `{"notes":[{"id":2},{"id":1}]}`, nil},
		{`{notes{amount:sum(expr:{mul:[user_id,users.rate]}) ratio:ratio(expr:{div:[{sum:{mul:[user_id,2]}},{sum:user_id}]})}}`, `{"notes":[{"amount":6,"ratio":2}]}`, nil},
		{`query { u:users(id:$k) { ...Fields } } fragment Fields on user { id name }`, `{"u":[{"id":1,"name":"A"}]}`, map[string]any{"k": 1}},
		{`mutation{users(update:$data,where:{id:{eq:1}}){id first_name}}`, `{"users":[{"id":1,"first_name":"Bulk"}]}`, map[string]any{"data": []any{map[string]any{"id": 1, "first_name": "Bulk"}}}},
		{`mutation{users(id:1,update:$data){first_name}}`, `{"users":[{"first_name":"John"}]}`, map[string]any{"data": map[string]any{"first_name": "John"}}},
		{`{users(where:{name:{ilike:"a"}},order_by:{first_name:desc_nulls_last}){id}}`, `{"users":[{"id":1}]}`, nil},
		{`{users(where:$filter,order_by:$order){id}}`, `{"users":[{"id":1}]}`, map[string]any{"filter": map[string]any{"name": map[string]any{"ilike": "a"}}, "order": []any{map[string]any{"first_name": "asc_nulls_first"}}}},
		{`{ users(where:{id:[1,2]}){id} }`, `{"users":[{"id":1}]}`, nil},
		{`mutation { users(id:$k,update:{name:$name}){id name} }`, `{"users":[{"id":1,"name":"B"}]}`, map[string]any{"k": 1, "name": "B"}},
	} {
		if res := e.Execute(t.Context(), tc.doc, "", tc.vars); len(res.Errors) == 0 {
			t.Fatalf("source unexpectedly passed: %s", tc.doc)
		}
		q, err := schema.explicit(tc.doc, tc.vars)
		if err != nil {
			t.Fatal(err)
		}
		res := e.Execute(t.Context(), q, "", tc.vars)
		b, err := json.Marshal(res.Data)
		if len(res.Errors) > 0 || result(b, err, []byte(tc.expected)).status != "matched" {
			t.Fatalf("%s: %s %v", q, b, res.Errors)
		}
	}
	for _, tc := range []struct{ ids, child string }{
		{"7,9", `{"find":"children","id":8}`},
		{"7,8,9", `{"find":"children","id":8}`},
		{"7,8", `{"find":"parents","id":8}`},
		{"7,8", `{"find":"children","id":8,"reply_to_id":1}`},
		{"7,8", `{"find":"children","connect":{"id":8,"reply_to_id":2}}`},
		{"7,9", `{"find":"children","connect":{"id":8}}`},
		{"7,8", `{"find":"parents","connect":{"id":8}}`},
	} {
		vars := map[string]any{}
		if err := json.Unmarshal([]byte(`{"data":{"id":7,"comments":`+tc.child+`}}`), &vars); err != nil {
			t.Fatal(err)
		}
		doc := `mutation{comments(insert:$data,where:{id:{in:[` + tc.ids + `]}}){id}}`
		q, err := schema.explicit(doc, vars)
		if err != nil || !strings.Contains(q, "where:") || len(e.Execute(t.Context(), q, "", vars).Errors) == 0 {
			t.Fatal(tc, q, err)
		}
	}
	const sorted = `{users(order_by:$by,limit:2,before:$cursor){id}}`
	presets := orderPresets{"users": {"ranking": {"rate desc", "id asc"}}}
	for _, tc := range []struct {
		by, cursor string
		valid      bool
	}{{"ranking", "", true}, {"rate desc", "", false}, {"ranking", "nonempty", false}} {
		values := map[string]any{"by": tc.by}
		if tc.cursor != "" {
			values["cursor"] = tc.cursor
		}
		p := pageBridge{}
		query, err := schema.translate(sorted, values, p, "", presets)
		if err != nil {
			if tc.valid {
				t.Fatal(err)
			}
			continue
		}
		res := e.Execute(t.Context(), query, "", values)
		if tc.valid != (len(res.Errors) == 0) {
			t.Fatal(query, res.Errors)
		}
		if tc.valid {
			if err := p.restore(res.Data); err != nil {
				t.Fatal(err)
			}
			token, _ := res.Data.(map[string]any)["users_cursor"].(string)
			if token == "" {
				t.Fatal("no page cursor")
			}
			values["cursor"] = token
			prior := e.Execute(t.Context(), query, "", values)
			if len(prior.Errors) != 0 || len(prior.Data.(map[string]any)["users"].([]any)) != 0 {
				t.Fatal("before was ignored", prior.Errors)
			}
		}
	}
	pages := pageBridge{}
	for _, args := range []string{"first:1,after:", "limit:1,before:"} {
		for _, v := range []string{"$cursor", "$users_cursor", "$users_cursor_2", "$products_cursor", "$other", "null"} {
			doc := "{users(" + args + v + "){id} users_cursor}"
			_, err := schema.translate(doc, nil, pageBridge{}, "", nil)
			valid := v == "$cursor" || v == "$users_cursor" || v == "$users_cursor_2"
			if (err == nil) != valid || err != nil && !strings.Contains(err.Error(), "requires $cursor") {
				t.Errorf("%s: %v", doc, err)
			}
		}
	}
	vars := map[string]any{"cursor": ""}
	q, err := schema.translate(`{users(first:1,after:$cursor){id} users_cursor}`, vars, pages, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		r, err := pages.result(e.Execute(t.Context(), q, "", vars))
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Users  []map[string]any
			Cursor *string `json:"users_cursor"`
		}
		if json.Unmarshal(r.Data, &page) != nil || len(page.Users) != 1-i {
			t.Fatal(string(r.Data))
		}
		if i == 0 {
			if len(page.Users[0]) != 1 || page.Users[0]["id"] != float64(1) || page.Cursor == nil || *page.Cursor == "" {
				t.Fatal(string(r.Data))
			}
			vars["cursor"] = *page.Cursor
		} else if page.Cursor != nil {
			t.Fatal("unexpected cursor on empty page")
		}
	}
	pages = pageBridge{}
	vars = map[string]any{"users_cursor_1": "", "notes_cursor_2": ""}
	q, err = schema.translate(`{users(first:1,after:$users_cursor_1){id notes(first:1,after:$notes_cursor_2){id body} notes_cursor} users_cursor}`, vars, pages, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`[{"body": "a,b:c", "id": 1}]`, `[{"body": "next", "id": 2}]`} {
		r, err := pages.result(e.Execute(t.Context(), q, "", vars))
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Users []struct {
				Notes  json.RawMessage
				Cursor string `json:"notes_cursor"`
			}
			Cursor string `json:"users_cursor"`
		}
		if json.Unmarshal(r.Data, &page) != nil || len(page.Users) != 1 || string(page.Users[0].Notes) != want || page.Users[0].Cursor == "" || page.Cursor == "" || page.Cursor == page.Users[0].Cursor {
			t.Fatal(string(r.Data))
		}
		vars["notes_cursor_2"] = page.Users[0].Cursor
	}

	for i, row := range []map[string]any{
		{"user": map[string]any{"id": 91, "first_name": "Nested"}},
		{"user_id": 91},
		{"user": map[string]any{"connect": map[string]any{"id": 91}}},
		{"user": map[string]any{"connect": map[string]any{"id": 91, "name": "wrong"}}},
		{"user": map[string]any{"connect": 91}, "user_id": 1},
	} {
		row["id"] = 91 + i
		vars := map[string]any{"data": row}
		q, err := schema.explicit(`mutation{notes(insert:$data){id user{id first_name}}}`, vars)
		if err != nil {
			t.Fatal(err)
		}
		r := e.Execute(t.Context(), q, "", vars)
		got, _ := json.Marshal(r.Data)
		if i < 3 {
			if len(r.Errors) > 0 || string(got) != fmt.Sprintf(`{"notes":[{"id":%d,"user":{"first_name":"Nested","id":91}}]}`, 91+i) {
				t.Fatal(q, vars, r.Errors, string(got))
			}
		} else if len(r.Errors) == 0 {
			t.Fatal("accepted ambiguous link", vars)
		}
	}
	var linked, total int
	if err := db.QueryRow(`SELECT count(u.id),count(*) FROM notes n LEFT JOIN users u ON n.user_id=u.id AND u.first_name='Nested' WHERE n.id>=91`).Scan(&linked, &total); err != nil || linked != 3 || total != 3 {
		t.Fatal(err, linked, total)
	}

}

func runSample(ctx context.Context, f fixture, s sample) (verdict, verdict) {
	snapshot := strings.HasPrefix(strings.TrimSpace(s.query), "subscription")
	run := func(q string) (json.RawMessage, error) {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return f.target(c, q, s.vars, snapshot)
	}
	data, rawErr := run(s.query)
	// Translation replaces top-level variables. Keep the shared inventory pristine for the next dialect.
	s.vars = maps.Clone(s.vars)
	eq, eqErr := f.schema.explicit(s.query, s.vars)
	var explicit []byte
	if eqErr == nil {
		explicit, eqErr = run(eq)
	}
	return result(data, rawErr, s.want), result(explicit, eqErr, s.want)
}

// These three upstream compiler documents are plain webshop queries. Evaluate
// them against both engines on the same seeded data, separately from Go assertions.
func compilerExample(path string) bool {
	switch path {
	case "core/internal/qcode/corpus/001.gql", "core/internal/qcode/corpus/002.gql", "core/internal/qcode/corpus/003.gql":
		return true
	}
	return false
}

func checkedInventory(t *testing.T) inventory {
	t.Helper()
	root := os.Getenv("GRAPHJIN_UPSTREAM")
	if root == "" {
		t.Skip("set GRAPHJIN_UPSTREAM to the pinned checkout")
	}
	hash, err := exec.Command("git", "-C", root, "rev-parse", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(hash)) != upstreamCommit {
		t.Fatal("upstream revision must be " + upstreamCommit)
	}
	dirty, err := exec.Command("git", "-C", root, "status", "--porcelain", "--untracked-files=normal").Output()
	if err != nil || len(dirty) != 0 {
		t.Fatal("upstream fixture must be a clean checkout")
	}
	cases, err := readInventory(root)
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

// Standard GraphQL omits skipped keys, including the only selected key of a
// list element. Keep that distinction visible in the upstream assertion lane.
func checkConditionalReads(t *testing.T, db *sql.DB, api *engine.Engine, schema clientSchema, cases inventory) {
	ctx := t.Context()
	type row = map[string]any
	var products, ids, names, users, empty []row
	rows, err := db.QueryContext(ctx, "SELECT u.id,p.id,p.name FROM (SELECT id FROM users ORDER BY id LIMIT 3) u LEFT JOIN (SELECT id,name FROM products ORDER BY id LIMIT 2) p ON p.id=u.id ORDER BY u.id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var user int
		var id *int
		var label sql.NullString
		if err := rows.Scan(&user, &id, &label); err != nil {
			t.Fatal(err)
		}
		users = append(users, row{"id": user})
		empty = append(empty, row{})
		if id != nil {
			name := label.String
			products = append(products, row{"id": *id, "name": name})
			ids = append(ids, row{"id": *id})
			names = append(names, row{"name": name})
		}
	}
	if rows.Err() != nil || len(users) != 3 || len(products) != 2 {
		t.Fatal("unexpected upstream seed", rows.Err())
	}
	for i := 1; i <= 4; i++ {
		fn := fmt.Sprintf("Example_queryWithSkipAndIncludeDirective%d", i)
		idx := slices.IndexFunc(cases.samples, func(s sample) bool { return s.function == fn })
		if idx < 0 {
			t.Fatal(fn)
		}
		for _, show := range []bool{true, false} {
			role := "anon"
			if show {
				role = "user"
			}
			var vars row
			if i > 2 {
				vars = row{"test": show}
			}
			q, err := schema.translate(cases.samples[idx].query, vars, nil, role, nil)
			if err != nil {
				t.Fatal(fn, err)
			}
			expected := row{"users": users}
			if i%2 == 0 {
				expected["products"] = ids
				if show {
					expected = row{"products": names, "users": empty}
				}
			} else if show {
				expected = row{"products": products}
			}
			checkListResult(t, db, api, fmt.Sprintf("%s(%t)", fn, show), q, vars, expected)
		}
		cases.verified(t, fn)
	}
}

// Only record completed assertions. Failed or partial runs must never reuse an earlier report.
func (my inventory) verified(t *testing.T, fn string) {
	t.Helper()
	if _, exists := my.contracts[fn]; exists {
		t.Fatalf("duplicate project check: %s", fn)
	}
	my.contracts[fn] = t.Name()
}

func (my inventory) original(t *testing.T, fn string) sample {
	t.Helper()
	i := slices.IndexFunc(my.samples, func(s sample) bool { return s.function == fn })
	if i < 0 {
		t.Fatal(fn)
	}
	return my.samples[i]
}

func explicitSample(t *testing.T, schema clientSchema, cases inventory, fn string) sample {
	t.Helper()
	s := cases.original(t, fn)
	s.vars = maps.Clone(s.vars)
	var err error
	s.query, err = schema.explicit(s.query, s.vars)
	if err != nil {
		t.Fatal(fn, err)
	}
	return s
}

func checkJSONReads(t *testing.T, db *sql.DB, dialect catalog.Dialect, api *engine.Engine, schema clientSchema, cases inventory) {
	control := `SELECT j.value->>'$.count', c.name FROM users u,json_each(u.category_counts) j JOIN categories c ON c.id=j.value->>'$.category_id' WHERE u.id=1 ORDER BY c.id`
	switch dialect.(type) {
	case postgres.Dialect:
		control = `SELECT j->>'count', c.name FROM users u CROSS JOIN json_array_elements(u.category_counts) j JOIN categories c ON c.id=(j->>'category_id')::int WHERE u.id=1 ORDER BY c.id`
	case mysql.Dialect:
		control = `SELECT j.n, c.name FROM users u JOIN JSON_TABLE(u.category_counts,'$[*]' COLUMNS(k INT PATH '$.category_id',n INT PATH '$.count')) j JOIN categories c ON c.id=j.k WHERE u.id=1 ORDER BY c.id`
	}
	rows, err := db.QueryContext(t.Context(), control)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	var counts []row
	for rows.Next() {
		var n int
		var name string
		if err := rows.Scan(&n, &name); err != nil {
			t.Fatal(err)
		}
		counts = append(counts, row{"count": n, "category": row{"name": name}})
	}
	if rows.Err() != nil || len(counts) != 2 {
		t.Fatal("unexpected category counts", rows.Err(), counts)
	}
	const fn = "TestQueryWithJsonColumn"
	op := explicitSample(t, schema, cases, fn)
	checkListResult(t, db, api, fn, op.query, op.vars, row{"users": []row{{"id": 1, "category_counts": counts}}})
	cases.verified(t, fn)
	// Reuse the original bulk input, including all four embedded rows.
	const bulk = "Example_insertBulk"
	op = explicitSample(t, schema, cases, bulk)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	c := &queryCounter{Runner: tx}
	res := api.ExecuteOn(t.Context(), c, op.query, "", op.vars)
	got, err := json.Marshal(res.Data)
	want := json.RawMessage(`{"users":[{"email":"user1002@test.com","id":1002},{"email":"user1003@test.com","id":1003}]}`)
	if v := result(got, err, want); len(res.Errors) != 0 || v.status != "matched" || c.statements != 3 {
		t.Fatal(bulk, res.Errors, v, string(got), c.statements, op.query)
	}
	for id, first := range map[int]int{1002: 1, 1003: 2} {
		query := strings.Replace(control, "WHERE u.id=1", fmt.Sprintf("WHERE u.id=%d", id), 1)
		query = strings.Replace(query, "c.name", "c.id", 1)
		actual, err := tx.QueryContext(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		defer actual.Close()
		for index, n := range []int{400, 600} {
			var count, category int
			if !actual.Next() || actual.Scan(&count, &category) != nil || count != n || category != first+index {
				t.Fatal(id, index, count, category, actual.Err())
			}
		}
		if actual.Next() || actual.Err() != nil {
			t.Fatal(id, actual.Err())
		}
	}

}

func checkRecursiveReads(t *testing.T, db *sql.DB, api *engine.Engine, schema clientSchema, cases inventory) {
	ctx := t.Context()
	// Compare the upstream chain against an independent bounded traversal.
	rows, err := db.QueryContext(ctx, `WITH RECURSIVE chain(root,id,reply_to_id,level_no) AS (
 SELECT id,id,reply_to_id,0 FROM comments WHERE id IN (50,95)
 UNION ALL
 SELECT p.root,c.id,c.reply_to_id,p.level_no+1 FROM chain p JOIN comments c
 ON (p.root=50 AND c.id=p.reply_to_id) OR (p.root=95 AND c.reply_to_id=p.id)
 WHERE p.level_no<16
) SELECT root,id FROM chain WHERE level_no>0 AND (root=95 OR (id<50 AND level_no<=5)) ORDER BY root,level_no,id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	paths := map[int][]row{}
	for rows.Next() {
		var root, id int
		if err := rows.Scan(&root, &id); err != nil {
			t.Fatal(err)
		}
		paths[root] = append(paths[root], row{"id": id})
	}
	if rows.Err() != nil || len(paths[50]) != 5 || len(paths[95]) != 5 {
		t.Fatal("unexpected comment chain", rows.Err(), paths)
	}
	for _, tc := range []struct {
		suffix, field string
		id            int
		children      []row
	}{
		{"1", "reply", 50, paths[50]},
		{"2", "comments", 95, paths[95]},
		{"AndAggregations", "comments", 95, []row{{"count_id": len(paths[95])}}},
	} {
		fn := "Example_queryWithRecursiveRelationship" + tc.suffix
		op := explicitSample(t, schema, cases, fn)
		child := "replies"
		if tc.id == 50 {
			child = "comments"
		}
		expected := row{tc.field: []row{{"id": tc.id, child: tc.children}}}
		checkListResult(t, db, api, fn, op.query, op.vars, expected)
		cases.verified(t, fn)
	}
}

func checkListResult(t *testing.T, db engine.Runner, api *engine.Engine, fn, q string, vars, expected map[string]any) {
	t.Helper()
	checkOperationResult(t, db, api, fn, q, "", vars, expected)
}
func checkOperationResult(t *testing.T, db engine.Runner, api *engine.Engine, fn, q, name string, vars, expected map[string]any) {
	t.Helper()
	checkOperationAs(t, t.Context(), db, api, fn, q, name, vars, expected)
}

func checkOperationAs(t *testing.T, ctx context.Context, db engine.Runner, api *engine.Engine, fn, q, name string, vars, expected map[string]any) {
	t.Helper()
	counter := &queryCounter{Runner: db}
	r := api.ExecuteOn(ctx, counter, q, name, vars)
	got, err := json.Marshal(r.Data)
	want, _ := json.Marshal(expected)
	if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" || counter.statements != 1 {
		t.Fatal(fn, r.Errors, v, string(got), counter.statements)
	}
}

// Exercise the public list contract on the same upstream data. Keep these
// checks separate from both lanes so shape differences still fail there.
// Replay validation on the trusted schema side. The original document's
// untyped variables and client-controlled directives are still scored as-is.
func checkWriteValidation(t *testing.T, db *sql.DB, dialect catalog.Dialect, cases inventory) {
	sample := cases.original(t, "Example_insertInlineWithValidation")
	const rule = "ID must exceed 1006. Email must be a single address of 1–100 characters. User 1007 needs a nonblank full name."
	cfg := engine.Config{Discovery: &engine.Discovery{}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{
		func(s *engine.Schema) error {
			return s.ValidateInput("users", rule, func(_ context.Context, in engine.WriteInput) error {
				id, _ := in.Value("id")
				raw, _ := id.(string)
				if n, err := strconv.ParseInt(raw, 10, 64); err != nil || n <= 1006 {
					return errors.New("greaterThan id")
				}
				name, _ := in.Value("full_name")
				if id == "1007" && (name == nil || strings.TrimSpace(name.(string)) == "") {
					return errors.New("requiredIf fullName")
				}
				if v, present := in.Value("email"); present {
					email, _ := v.(string)
					if email == "" || utf8.RuneCountInString(email) > 100 {
						return errors.New("length email")
					}
					address, err := mail.ParseAddress(email)
					if err != nil || address.Address != email {
						return errors.New("format email")
					}
				}
				return nil
			})
		},
	}}
	ctx := t.Context()
	api, err := engine.New(ctx, db, dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	c := &queryCounter{Runner: tx}
	const doc = `mutation NewUser($id:ID!,$email:String!,$full_name:String!){users(insert:{id:$id,email:$email,fullName:$full_name}){id email fullName}}`
	vars := maps.Clone(sample.vars)
	if vars["email"] != "not_an_email" || fmt.Sprint(vars["id"]) != "1007" {
		t.Fatal("unexpected validation fixture")
	}
	reject := func(fragment string) {
		t.Helper()
		res := api.ExecuteOn(ctx, c, doc, "", vars)
		if len(res.Errors) != 1 || res.Data != nil || !strings.Contains(res.Errors[0].Message, fragment) || c.statements != 0 {
			t.Fatal(res.Errors, c.statements)
		}
	}
	reject("full_name")
	vars["full_name"] = "Example"
	reject("format email")
	vars["email"] = ""
	reject("length email")
	vars["email"] = strings.Repeat("a", 101) + "@example.invalid"
	reject("length email")
	vars["id"] = 1006
	reject("greaterThan id")
	vars["id"] = 1007
	vars["email"] = "example1007@example.invalid"
	vars["full_name"] = " "
	reject("requiredIf fullName")
	vars["full_name"] = "Example"
	res := api.ExecuteOn(ctx, c, doc, "", vars)
	got, err := json.Marshal(res.Data)
	if v := result(got, err, []byte(`{"users":[{"id":"1007","email":"example1007@example.invalid","fullName":"Example"}]}`)); len(res.Errors) != 0 || v.status != "matched" {
		t.Fatal(res.Errors, v, string(got))
	}
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM users WHERE id=1007 AND email='example1007@example.invalid' AND full_name='Example'").Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	cases.verified(t, sample.function)
}

// TestArrayColumnRelationshipPerDialect expands text keys before matching
// tags. IDs and slugs deliberately differ, and tags are ordered by slug.
func checkArraySlugs(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	if _, err := db.ExecContext(ctx, "CREATE TABLE metric_tags(slug VARCHAR(32) UNIQUE NOT NULL,id INTEGER PRIMARY KEY,tenant VARCHAR(8) NOT NULL,name VARCHAR(32) NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.Exec("DROP TABLE metric_tags"); err != nil {
			t.Error(err)
		}
	})
	p := engine.Resource{Table: "products", Fields: []string{"id", "tags"}, Arrays: map[string]engine.Array{}}
	fixtureProductArrays(&p, d)
	link := p.Arrays["tags"]
	link.Table, link.Column = "metric_tags", "slug"
	p.Arrays = map[string]engine.Array{"tags": link}
	cfg := engine.Config{NumericScalars: true, Resources: []engine.Resource{p, {Table: "metric_tags", PublicName: "tags", Tenant: "tenant", Fields: []string{"slug", "id", "name"}}}, Policy: func(_ context.Context, a engine.Access) (engine.Grant, error) {
		if a.PublicName == "products" {
			return engine.Grant{Match: map[string]any{"id": engine.IDSet{1, 2}}}, nil
		}
		return engine.Grant{Tenant: "A"}, nil
	}}
	if _, err := engine.New(ctx, db, d, cfg); err == nil || !strings.Contains(err.Error(), "ambiguous relation products.tags") {
		t.Fatal(err)
	}
	cfg.Resources[1].PublicName = "labels"
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO metric_tags VALUES ('blue',9,'A','Blue'),('red',2,'A','Red'),('green',5,'B','Green')"); err != nil {
		t.Fatal(err)
	}
	values := `'["red","missing","green","blue","red"]' ELSE '[]'`
	predicate := "slug IN (SELECT value FROM json_each(p.tags))"
	switch d.(type) {
	case postgres.Dialect:
		values = "ARRAY['red','missing','green','blue','red'] ELSE ARRAY[]::text[]"
		predicate = "slug IN (SELECT unnest(p.tags))"
	case mysql.Dialect:
		predicate = "JSON_CONTAINS(p.tags,JSON_QUOTE(slug))"
	}
	if _, err = tx.ExecContext(ctx, "UPDATE products SET tags=CASE id WHEN 1 THEN "+values+" END WHERE id IN (1,2)"); err != nil {
		t.Fatal(err)
	}
	rows, err := tx.QueryContext(ctx, "SELECT t.id,t.name FROM products p JOIN metric_tags t ON "+predicate+" WHERE p.id=1 AND t.tenant='A' ORDER BY t.slug")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	type row = map[string]any
	var tags []row
	for rows.Next() {
		var id int
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			t.Fatal(err)
		}
		tags = append(tags, row{"id": id, "name": name})
	}
	if rows.Err() != nil || len(tags) != 2 || tags[0]["id"] != 9 || tags[1]["id"] != 2 {
		t.Fatal(rows.Err(), tags)
	}
	op := cases.original(t, "TestArrayColumnRelationshipPerDialect")
	doc := strings.Replace(op.query, "tags {", "tags:labels(orderBy:{slug:asc}) {", 1)
	checkListResult(t, tx, api, op.location(), doc, nil, row{"products": []row{{"id": 1, "tags": tags}, {"id": 2, "tags": []row{}}}})
}

func checkArrayConnect(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	const fn = "TestInsertIntoTableAndConnectToRelatedTableWithArrayColumn"
	products := engine.Resource{Table: "products", Arrays: map[string]engine.Array{}}
	fixtureProductArrays(&products, d)
	link := products.Arrays["category_ids"]
	link.Table = "categories"
	products.Arrays["category_ids"] = link
	ctx := context.WithValue(t.Context(), up.UserIDKey, 3)
	api, err := engine.New(ctx, db, d, engine.Config{NumericScalars: true, Discovery: &engine.Discovery{Overrides: []engine.Resource{products}}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	op := explicitSample(t, schema, cases, fn)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	r := api.ExecuteOn(ctx, tx, op.query, "", op.vars)
	got, err := json.Marshal(r.Data)
	if v := result(got, err, []byte(`{"products":[{"categories":[{"id":1,"name":"Category 1"},{"id":2,"name":"Category 2"},{"id":3,"name":"Category 3"},{"id":4,"name":"Category 4"},{"id":5,"name":"Category 5"}],"id":100006,"name":"Product 100006"}]}`)); len(r.Errors) != 0 || v.status != "matched" {
		t.Fatal(r.Errors, v, string(got))
	}
	cols := "tags,category_ids"
	if _, pg := d.(postgres.Dialect); pg {
		cols = "to_json(tags),to_json(category_ids)"
	}
	var tags, ids []byte
	if err := tx.QueryRowContext(ctx, "SELECT "+cols+" FROM products WHERE id=100006 AND name='Product 100006' AND description='Description for product 100006' AND price=2016.5").Scan(&tags, &ids); err != nil {
		t.Fatal(err)
	}
	if result(tags, nil, []byte(`["Tag 1","Tag 2"]`)).status != "matched" || result(ids, nil, []byte("[1,2,3,4,5]")).status != "matched" {
		t.Fatal(string(tags), string(ids))
	}
	cases.verified(t, fn)
}

func checkNativeReads(t *testing.T, db *sql.DB, dialect catalog.Dialect, cases inventory) {
	ctx := t.Context()
	resource := engine.Resource{Table: "products", Sums: []string{"id", "price", "count_likes", "owner_id"}}
	fixtureHotProducts(&resource, dialect)
	fixtureProductArrays(&resource, dialect)
	cfg := engine.Config{
		Discovery: &engine.Discovery{CompositeReads: true, Overrides: []engine.Resource{resource}}, NumericScalars: true, Extensions: []engine.Extension{fixtureProductDisplay},
		Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil },
	}
	cfg.Many = fixtureMemberships()
	fixtureHotView(cfg.Discovery, "product_id")
	if !fixtureJSONRows(up.Table{Name: "category_counts", Table: "users", Type: "json", Columns: []up.Column{
		{Name: "category_id", Type: "int", ForeignKey: "categories.id"}, {Name: "count", Type: "int"},
	}}, cfg.Discovery) {
		t.Fatal("invalid JSON fixture")
	}
	fixtureResource(cfg.Discovery, "users").Writable = []string{"full_name", "stripe_id", "email", "category_counts"}
	api, err := engine.New(ctx, db, dialect, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var name, sku string
	var count, countries int
	if err = db.QueryRowContext(ctx, "SELECT variant_name,sku FROM product_variants WHERE product_id=1 AND variant_id=2").Scan(&name, &sku); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRowContext(ctx, "SELECT count(*),count(DISTINCT country_code) FROM products WHERE id BETWEEN 1 AND 100").Scan(&count, &countries); err != nil {
		t.Fatal(err)
	}
	c := &queryCounter{Runner: db}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := dialect.(postgres.Dialect); ok {
		t.Run("scalar functions", func(t *testing.T) { checkScalarFunctions(t, db, api, schema, cases) })
	}
	t.Run("grouped relation", func(t *testing.T) {
		const fn = "TestStage3_DistinctAggregateNestedJoinThroughNonDistinctColumn"
		op := explicitSample(t, schema, cases, fn)
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(ctx, counter, op.query, "", op.vars)
		if counter.statements != 0 || r.Data != nil || len(r.Errors) != 1 || !strings.Contains(r.Errors[0].Message, "requires customer_id in distinct") {
			t.Fatal(op.query, r.Errors, counter.statements)
		}
		// The same selection is unambiguous once the join key is grouped.
		doc := strings.Replace(cases.original(t, fn).query, "[product_id]", "[product_id,customer_id],order_by:{product_id:asc,customer_id:asc},limit:3", 1)
		query, err := schema.explicit(doc, op.vars)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := db.QueryContext(ctx, "SELECT p.product_id,SUM(p.quantity),u.id FROM purchases p JOIN users u ON u.id=p.customer_id WHERE p.id<=100 GROUP BY p.product_id,p.customer_id,u.id ORDER BY p.product_id,p.customer_id LIMIT 3")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var want []map[string]any
		for rows.Next() {
			var product, total, user int
			if err := rows.Scan(&product, &total, &user); err != nil {
				t.Fatal(err)
			}
			want = append(want, map[string]any{"product_id": product, "sum_quantity": total, "users": map[string]int{"id": user}})
		}
		if err := rows.Err(); err != nil || len(want) != 3 {
			t.Fatal(err, want)
		}
		checkListResult(t, db, api, fn, query, op.vars, map[string]any{"purchases": want})
		cases.verified(t, fn)
	})
	t.Run("bare ratio", func(t *testing.T) {
		const fn = "Example_queryWithExprBare"
		op := explicitSample(t, schema, cases, fn)
		var ratio float64
		if err := db.QueryRowContext(ctx, "SELECT SUM(id*2.0)/SUM(id) FROM products WHERE id<=100").Scan(&ratio); err != nil || ratio != 2 {
			t.Fatal(err, ratio)
		}
		checkListResult(t, db, api, fn, op.query, op.vars, map[string]any{"products": []map[string]float64{{"ratio": ratio}}})
		cases.verified(t, fn)
	})
	t.Run("aggregate count", func(t *testing.T) {
		const fn = "Example_queryWithHasuraCompatibleAggregation"
		op := explicitSample(t, schema, cases, fn)
		checkListResult(t, db, api, fn, op.query, op.vars, map[string]any{"stats": []map[string]int{{"count": count}}})
		cases.verified(t, fn)
	})
	t.Run("nested parent conflicts", func(t *testing.T) {
		for _, input := range []map[string]any{
			{"owner_id": 3, "owner": map[string]any{"connect": 1}},
			{"other_id": 3}, {"owner_id": map[string]any{"id": 3}}, {"owner_id": nil},
		} {
			if !reflect.DeepEqual(schema.inputKeys(input, "UsersNestedProductsRow"), input) {
				t.Fatal(input)
			}
		}
	})
	for _, tc := range []struct {
		fn             string
		user, first, n int
	}{
		{"Example_insertIntoTableAndRelatedTable1", 1005, 2003, 1},
		{"Example_insertIntoTableBulkInsertIntoRelatedTable", 10051, 20031, 2},
	} {
		t.Run(tc.fn, func(t *testing.T) {
			op := explicitSample(t, schema, cases, tc.fn)
			tx, err := db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			counter := &queryCounter{Runner: tx}
			res := api.ExecuteOn(ctx, counter, op.query, "", op.vars)
			if len(res.Errors) > 0 {
				t.Fatal(res.Errors)
			}
			var n int
			query := fmt.Sprintf("SELECT count(*) FROM products p JOIN users u ON u.id=p.owner_id WHERE u.id=%d AND p.id BETWEEN %d AND %d", tc.user, tc.first, tc.first+tc.n-1)
			if err := tx.QueryRowContext(ctx, query).Scan(&n); err != nil || n != tc.n {
				t.Fatal(n, err)
			}
			got, err := json.Marshal(res.Data)
			if v := result(got, err, op.want); v.status != "matched" || counter.statements != 5 {
				t.Fatal(v, string(got), counter.statements)
			}
		})
	}
	t.Run("key lookups", func(t *testing.T) {
		type row = map[string]any
		const composite = "TestCompositePKLookup"
		if name != "Medium" {
			t.Fatal(name)
		}
		lookup := explicitSample(t, schema, cases, composite)
		checkListResult(t, db, api, composite, lookup.query, lookup.vars, row{"product_variants": []row{{"product_id": 1, "variant_id": 2, "variant_name": name, "sku": sku}}})
		cases.verified(t, composite)
		// Compare the complete ordered list, including zero rows for a missing key.
		rows, err := db.QueryContext(ctx, "SELECT id,name FROM products WHERE id IN (1,2,3,-1) ORDER BY id")
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ordered []row
		for rows.Next() {
			var id int
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				t.Fatal(err)
			}
			ordered = append(ordered, row{"id": id, "name": name})
		}
		if rows.Err() != nil || len(ordered) != 3 || ordered[0]["id"] != 1 {
			t.Fatal(rows.Err(), ordered)
		}
		checkListResult(t, db, api, "list cardinality", `{missing:products(id:-1){id name} products(where:{id:{in:[3,1,2]}}){id name}}`, nil, row{"missing": []row{}, "products": ordered})
		var title, second, email, customer, country string
		var purchase int
		// The fixture links product 1 to a single buyer, distinct from user 1.
		const control = `SELECT p.name,p2.name,u.email,b.email,x.id,h.country_code FROM products p
 JOIN purchases x ON x.product_id=p.id JOIN users b ON b.id=x.customer_id
 CROSS JOIN users u CROSS JOIN products p2 CROSS JOIN hot_products h
 WHERE p.id=1 AND u.id=1 AND x.id=1 AND p2.id=2 AND h.product_id=51`
		if err := db.QueryRowContext(ctx, control).Scan(&title, &second, &email, &customer, &purchase, &country); err != nil {
			t.Fatal(err)
		}
		for suffix, expected := range map[string]row{
			"ByID":                       {"products": []row{{"id": 2, "name": second}}},
			"WithTypename":               {"__typename": "Query", "users": []row{{"__typename": "Users", "id": 1, "email": email}}},
			"ViewByID":                   {"hot_products": []row{{"product_id": 51, "country_code": country}}},
			"WithMultipleTopLevelTables": {"products": []row{{"id": 1, "name": title, "customer": []row{{"email": customer}}}}, "users": []row{{"id": 1, "email": email}}, "purchases": []row{{"id": purchase}}},
		} {
			fn := "Example_query" + suffix
			op := explicitSample(t, schema, cases, fn)
			checkListResult(t, db, api, fn, op.query, op.vars, expected)
			cases.verified(t, fn)
		}
	})
	t.Run("json rows", func(t *testing.T) { checkJSONReads(t, db, dialect, api, schema, cases) })
	t.Run("recursive", func(t *testing.T) { checkRecursiveReads(t, db, api, schema, cases) })
	t.Run("directives", func(t *testing.T) {
		checkConditionalReads(t, db, api, schema, cases)
	})
	t.Run("catalog", func(t *testing.T) {
		version := catalog.Version{Source: "native", Revision: upstreamCommit}
		raw, err := version.Capture(ctx, db, dialect, "hot_products")
		if err != nil {
			t.Fatal(err)
		}
		config := cfg
		config.Catalog, err = version.Restore(db, dialect, raw)
		if err != nil {
			t.Fatal(err)
		}
		restored, err := engine.New(ctx, db, dialect, config)
		if err != nil {
			t.Fatal(err)
		}
		var id int
		var title string
		if err := db.QueryRowContext(ctx, "SELECT id,name FROM products WHERE id=2").Scan(&id, &title); err != nil {
			t.Fatal(err)
		}
		want := []byte(fmt.Sprintf(`{"products":[{"id":%d,"name":%q}]}`, id, title))
		engines := []*engine.Engine{api, restored}
		for _, s := range cases.samples {
			if s.function != "TestEnableSchema" {
				continue
			}
			if len(engines) == 0 {
				t.Fatal("unexpected additional schema document")
			}
			q, err := schema.translate(s.query, s.vars, nil, "", nil)
			if err != nil {
				t.Fatal(err)
			}
			counter := &queryCounter{Runner: db}
			r := engines[0].ExecuteOn(ctx, counter, q, "", s.vars)
			got, err := json.Marshal(r.Data)
			if v := result(got, err, want); len(r.Errors) != 0 || v.status != "matched" || counter.statements != 1 {
				t.Fatal(v, r.Errors, string(got), counter.statements)
			}
			engines = engines[1:]
		}
		if len(engines) != 0 {
			t.Fatal("missing schema documents")
		}
		cases.verified(t, "TestEnableSchema")
	})
	t.Run("APQ", func(t *testing.T) {
		i := slices.IndexFunc(cases.samples, func(s sample) bool { return s.function == "TestAPQ" })
		if i < 0 || cases.samples[i].query == "" {
			t.Fatal("missing APQ document")
		}
		var id int
		if err := db.QueryRowContext(ctx, "SELECT id FROM products WHERE id=2").Scan(&id); err != nil {
			t.Fatal(err)
		}
		want := []byte(fmt.Sprintf(`{"products":[{"id":%d}]}`, id))
		client := candidate{api: api, schema: schema}
		for _, q := range []string{cases.samples[i].query, ""} {
			r, err := client.GraphQL(ctx, q, nil, &up.RequestConfig{APQKey: "getProducts"})
			if err != nil {
				t.Fatal(err)
			}
			if v := result(r.Data, nil, want); v.status != "matched" {
				t.Fatal(v, string(r.Data))
			}
		}
		cases.verified(t, "TestAPQ")
	})
	field, _ := findField(schema["Products"].Fields, "hotById")
	arg, _ := findField(field.Args, "productId")
	if _, ok := findField(field.Args, "where"); !ok || arg.Type.String() != "ID!" {
		t.Fatal(field)
	}
	pages := map[string]engine.PageInfo{}
	var hints []engine.NameHint
	observed := engine.WithQueryObserver(ctx, engine.QueryObserver{
		Page:        func(page engine.PageInfo) { pages[page.Path] = page },
		MissingName: func(h engine.NameHint) { hints = append(hints, h) },
	})
	r := api.ExecuteOn(observed, c, `query($min:ID!,$hot:ID!){
    productVariants(where:{productId:{eq:1},variantId:{eq:2}}){variantName sku}
    byKey:productVariants(id:{productId:1,variantId:2}){variantName sku}
    absent:productVariants(id:{productId:1,variantId:-1}){sku}
    stats:products(where:{id:{gte:$min,lte:100}}){countRows countDistinctCountryCode}
    groups:products(limit:5){name countId}
    users(limit:1,orderBy:{id:asc}){cursor}
    hot:products(where:{id:{in:[50,51]}},orderBy:{id:asc}){
      id isHotProduct masked:isHotProduct(where:{not:{id:{eq:51}}})
      literal:hotById(productId:51)
      variable:hotById(productId:$hot,where:{id:{eq:51}})
    }
 }`, "", map[string]any{"min": 1, "hot": "51"})
	if len(r.Errors) > 0 || c.statements != 1 {
		t.Fatal(r.Errors, c.statements)
	}
	data := r.Data.(map[string]any)
	check := func(key string, want string) {
		t.Helper()
		b, err := json.Marshal(data[key])
		if v := result(b, err, []byte(want)); v.status != "matched" {
			t.Errorf("%s: %v, got %s", key, v, b)
		}
	}
	for _, field := range []string{"productVariants", "byKey"} {
		check(field, fmt.Sprintf(`[{"variantName":%q,"sku":%q}]`, name, sku))
	}
	check("absent", "[]")
	if !pages["byKey"].Singular || pages["byKey"].MayBeTruncated() {
		t.Fatal(pages["byKey"])
	}
	check("stats", fmt.Sprintf(`[{"countRows":%d,"countDistinctCountryCode":%d}]`, count, countries))
	rows, err := db.QueryContext(ctx, "SELECT name,COUNT(id) FROM products GROUP BY name ORDER BY name LIMIT 5")
	if err != nil {
		t.Fatal(err)
	}
	var groups []map[string]any
	for rows.Next() {
		var product string
		var n int
		if err := rows.Scan(&product, &n); err != nil {
			rows.Close()
			t.Fatal(err)
		}
		groups = append(groups, map[string]any{"name": product, "countId": n})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(groups)
	if err != nil {
		t.Fatal(err)
	}
	check("groups", string(want))
	g, total, top := pages["groups"], pages["stats"], pages["users"]
	if !g.Aggregate || g.Rows != len(groups) || g.Limit != 5 || !g.MayBeTruncated() ||
		!total.Aggregate || !total.NoLimit || total.MayBeTruncated() ||
		!top.TopN || top.Rows != 1 || top.MayBeTruncated() {
		t.Fatal(pages)
	}
	var cold, hot bool
	if err = db.QueryRowContext(ctx, "SELECT COUNT(CASE WHEN product_id=50 THEN 1 END), COUNT(CASE WHEN product_id=51 THEN 1 END) FROM hot_products").Scan(&cold, &hot); err != nil || cold || !hot {
		t.Fatal(cold, hot, err)
	}
	check("hot", `[{"id":50,"isHotProduct":false,"masked":false,"literal":true,"variable":null},{"id":51,"isHotProduct":true,"masked":null,"literal":true,"variable":true}]`)
	if !slices.Equal(hints, []engine.NameHint{{Path: "hot", Table: "products", Key: "id", Name: "name"}}) {
		t.Fatal(hints)
	}
	// Apply the relationship hint using public names, then compare with a direct JOIN.
	hints = nil
	c.statements = 0
	first := api.ExecuteOn(observed, c, `{items:purchases(limit:1,orderBy:{id:asc}){productId}}`, "", nil)
	if len(first.Errors) > 0 || c.statements != 1 || !slices.Equal(hints, []engine.NameHint{{Path: "items", Table: "products", Key: "productId", Name: "name", Relationship: "product"}}) {
		t.Fatal(first.Errors, c.statements, hints)
	}
	h := hints[0]
	hints = nil
	q := fmt.Sprintf(`{items:purchases(limit:1,orderBy:{id:asc}){%s %s{%s}}}`, h.Key, h.Relationship, h.Name)
	named := api.ExecuteOn(observed, c, q, "", nil)
	if len(named.Errors) > 0 || c.statements != 2 || len(hints) != 0 {
		t.Fatal(named.Errors, c.statements, hints)
	}
	var productID int
	var title string
	if err := db.QueryRowContext(ctx, "SELECT p.id,p.name FROM purchases j JOIN products p ON p.id=j.product_id ORDER BY j.id LIMIT 1").Scan(&productID, &title); err != nil {
		t.Fatal(err)
	}
	cursor := data["users"].([]any)[0].(map[string]any)["cursor"]
	data = first.Data.(map[string]any)
	check("items", fmt.Sprintf(`[{"productId":%d}]`, productID))
	data = named.Data.(map[string]any)
	check("items", fmt.Sprintf(`[{"productId":%d,"product":{"name":%q}}]`, productID, title))
	translated, err := schema.translate(`{products(id:50){
		row:is_hot_product(args:{id:id})
		arg:is_hot_product(args:{a0:51})
		masked:is_hot_product(args:{id:id},skipIf:{id:{eq:50}})
	}}`, nil, nil, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	c.statements = 0
	v := api.ExecuteOn(ctx, c, translated, "", nil)
	b, err := json.Marshal(v.Data)
	if len(v.Errors) != 0 || c.statements != 1 || result(b, err, []byte(`{"products":[{"row":false,"arg":true,"masked":null}]}`)).status != "matched" {
		t.Fatal(translated, v.Errors, c.statements, string(b))
	}
	c.statements = 0
	r = api.ExecuteOn(ctx, c, `query($productsCursor:ID!){products(limit:3,orderBy:{id:asc},after:$productsCursor){name}}`, "", map[string]any{"productsCursor": cursor})
	if len(r.Errors) != 1 || r.Errors[0].Message != "invalid or out-of-scope cursor" || c.statements != 0 {
		t.Fatalf("cross-table cursor: %v, statements %d", r, c.statements)
	}
	const badCursor = "Example_queryWithNamedCursorInvalidVariable"
	if _, err := schema.translate(cases.original(t, badCursor).query, nil, pageBridge{}, "", nil); err == nil || !strings.Contains(err.Error(), "products.after requires $cursor") {
		t.Fatal(err)
	}
	cases.verified(t, badCursor)
	// Exercise both upstream variable examples with typed variables. The
	// host supplies the price threshold, and the document defaults the ID.
	products, _ := findField(schema["Query"].Fields, "products")
	where, _ := findField(products.Args, "where")
	price, _ := findField(schema[where.Type.base()].InputFields, "price")
	gt, ok := findField(schema[price.Type.base()].InputFields, "gt")
	if !ok {
		t.Fatal("missing products.where.price.gt")
	}
	doc := `query($productId:ID=70,$productPrice:` + gt.Type.base() + `!){
      products(where:{id:{eq:$productId},price:{gt:$productPrice}}){id name}
    }`
	for _, test := range []struct{ id, threshold int }{{70, 50}, {71, 50}, {70, 999999}} {
		id := test.id
		vars := map[string]any{"productPrice": test.threshold}
		if id != 70 {
			vars["productId"] = id
		}
		var product string
		want := "[]"
		err = db.QueryRowContext(ctx, "SELECT name FROM products WHERE id="+dialect.Bind(1)+" AND price>"+dialect.Bind(2), id, test.threshold).Scan(&product)
		if err == nil {
			want = fmt.Sprintf(`[{"id":%d,"name":%q}]`, id, product)
		} else if err != sql.ErrNoRows || test.threshold == 50 {
			t.Fatal(err)
		}
		c.statements = 0
		r = api.ExecuteOn(ctx, c, doc, "", vars)
		if len(r.Errors) > 0 || c.statements != 1 {
			t.Fatal(r.Errors, c.statements)
		}
		data = r.Data.(map[string]any)
		check("products", want)
	}
}

func checkNestedCursors(t *testing.T, f fixture, cases inventory) {
	const fn = "Example_queryWithNestedIndependentCursors"
	op := cases.original(t, fn)
	vars := map[string]any{"users_cursor": "", "products_cursor": ""}
	pages := pageBridge{}
	q, err := f.schema.translate(op.query, vars, pages, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	counter := &queryCounter{Runner: f.db}
	type row = map[string]any
	for i := range 2 {
		rows, err := f.db.QueryContext(ctx, fmt.Sprintf("SELECT u.id,u.email,p.id,p.name FROM users u JOIN products p ON p.owner_id=u.id WHERE u.id BETWEEN %d AND %d ORDER BY u.id,p.id", 2*i+1, 2*i+2))
		if err != nil {
			t.Fatal(err)
		}
		var expected []row
		for rows.Next() {
			var user, product int
			var email, name string
			if err := rows.Scan(&user, &email, &product, &name); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			expected = append(expected, row{"id": user, "email": email, "products": []row{{"id": product, "name": name}}})
		}
		if rows.Err() != nil || len(expected) != 2 {
			t.Fatal(rows.Err(), expected)
		}
		r := f.api.ExecuteOn(ctx, counter, q, "", vars)
		if len(r.Errors) > 0 || counter.statements != i+1 {
			t.Fatal(q, r.Errors, counter.statements)
		}
		if err := pages.restore(r.Data); err != nil {
			t.Fatal(err)
		}
		data := r.Data.(row)
		next, _ := data["users_cursor"].(string)
		users := data["users"].([]any)
		if len(users) != 2 || next == "" || next == vars["users_cursor"] {
			t.Fatal(data)
		}
		vars["users_cursor"] = next
		for j, u := range users {
			cursor, _ := u.(row)["products_cursor"].(string)
			if cursor == "" || cursor == next || cursor == vars["products_cursor"] {
				t.Fatal(data)
			}
			if j == 0 {
				vars["products_cursor"] = cursor
			}
			delete(u.(row), "products_cursor")
		}
		got, err := json.Marshal(users)
		want, _ := json.Marshal(expected)
		if v := result(got, err, want); v.status != "matched" {
			t.Fatal(v, string(got))
		}
	}
	cases.verified(t, fn)
}

// TestCursorPageAndCursorAreReadTogether is MSSQL-only upstream. Exercise
// the same poller invariant here by resuming from the actual row token.
func checkConcurrentCursor(t *testing.T, f fixture, d database, cases inventory) {
	const first, count = 1000, 400
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	const doc = `query Poll($cursor:ID!){chats(limit:1,after:$cursor){id body cursor}}`
	vars := map[string]any{"cursor": strconv.Itoa(first - 1)}
	c := &queryCounter{Runner: f.db}
	read := func() []any {
		t.Helper()
		c.statements = 0
		res := f.api.ExecuteOn(ctx, c, doc, "", vars)
		if len(res.Errors) > 0 || c.statements != 1 {
			t.Fatal(res.Errors, c.statements)
		}
		return res.Data.(map[string]any)["chats"].([]any)
	}
	if rows := read(); len(rows) != 0 {
		t.Fatal("expected unused chat ids")
	}
	insert := "INSERT INTO chats (id,body) VALUES (" + d.dialect.Bind(1) + "," + d.dialect.Bind(2) + ")"
	done := make(chan error, 1)
	go func() {
		for id := first; id < first+count; id++ {
			if _, err := f.db.ExecContext(ctx, insert, id, fmt.Sprintf("race %d", id)); err != nil {
				done <- err
				return
			}
			time.Sleep(time.Duration(id%4) * time.Millisecond)
		}
		done <- nil
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		if _, err := f.db.ExecContext(t.Context(), "DELETE FROM chats WHERE id BETWEEN 1000 AND 1399"); err != nil {
			t.Error(err)
		}
	}()
	for id := first; id < first+count; {
		rows := read()
		if len(rows) == 0 {
			time.Sleep(time.Millisecond)
			continue
		}
		row := rows[0].(map[string]any)
		token, _ := row["cursor"].(string)
		if len(rows) != 1 || fmt.Sprint(row["id"]) != strconv.Itoa(id) || row["body"] != fmt.Sprintf("race %d", id) || token == "" || token == vars["cursor"] {
			t.Fatalf("unexpected page at %d", id)
		}
		vars["cursor"] = token
		id++
	}
	if rows := read(); len(rows) != 0 {
		t.Fatal("repeated last page")
	}
	var stored int
	if err := f.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM chats WHERE id BETWEEN 1000 AND 1399").Scan(&stored); err != nil || stored != count {
		t.Fatal(stored, err)
	}
	cases.verified(t, "TestCursorPageAndCursorAreReadTogether")
}

// Verify every upstream phone snapshot against SQL under the public list
// contract. The original assertion still compares against a single object.
func checkPhoneSnapshots(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	i := slices.IndexFunc(cases.samples, func(s sample) bool { return s.function == "Example_subscription" && s.path == "tests/subs_test.go" })
	if i < 0 {
		t.Fatal("missing upstream subscription")
	}
	s := cases.samples[i]
	s.vars = maps.Clone(s.vars)
	doc, err := f.schema.explicit(s.query, s.vars)
	if err != nil {
		t.Fatal(err)
	}
	const read = "SELECT id,email,phone FROM users WHERE id=3"
	write := "UPDATE users SET phone=" + d.Bind(1) + " WHERE id=3"
	var id int
	var email string
	var phone *string
	readUser := func() {
		t.Helper()
		if err := f.db.QueryRowContext(t.Context(), read).Scan(&id, &email, &phone); err != nil {
			t.Fatal(err)
		}
	}
	readUser()
	if phone != nil || email != "user3@test.com" {
		t.Fatal("expected fresh user fixture")
	}
	defer func() {
		if _, err := f.db.ExecContext(t.Context(), write, nil); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	stream, err := f.api.Subscribe(ctx, doc, "", s.vars)
	if err != nil {
		t.Fatal(err)
	}
	for n := range 10 {
		if n > 0 {
			next := fmt.Sprintf("650-447-000%d", n-1)
			if _, err := f.db.ExecContext(ctx, write, next); err != nil {
				t.Fatal(err)
			}
			readUser()
			if phone == nil || *phone != next {
				t.Fatal("update not visible", n)
			}
		}
		checkUserFrame(t, ctx, stream, map[string]any{"id": id, "email": email, "phone": phone})
	}
	stopStream(t, cancel, stream)
	cases.verified(t, s.function)
}

// TestSubscription supplies one absent and one present key per client.
// Keep every worker live until the last client has subscribed.
func checkUserPairs(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	defer f.db.SetMaxOpenConns(f.db.Stats().MaxOpenConnections)
	f.db.SetMaxOpenConns(8)
	op := cases.original(t, "TestSubscription")
	vars := map[string]any{"id": 101, "id2": 1}
	doc, err := f.schema.explicit(op.query, vars)
	if err != nil {
		t.Fatal(err)
	}
	type client struct {
		stream <-chan *gql.Result
		stop   context.CancelFunc
	}
	var clients [99]client
	for i := range clients {
		child, stop := context.WithCancel(ctx)
		vars["id"], vars["id2"] = 101+i, 1+i
		if i%2 != 0 {
			vars["id"], vars["id2"] = vars["id2"], vars["id"]
		}
		stream, err := f.api.Subscribe(child, doc, "", vars)
		if err != nil {
			stop()
			t.Fatal(i, err)
		}
		clients[i] = client{stream, stop}
	}
	read := "SELECT id,email,count(*) OVER () FROM users WHERE id IN (" + d.Bind(1) + "," + d.Bind(2) + ")"
	verify := func(i int) string {
		t.Helper()
		var id, count int
		var email string
		if err := f.db.QueryRowContext(ctx, read, 101+i, 1+i).Scan(&id, &email, &count); err != nil || id != 1+i || count != 1 {
			t.Fatal(i, id, count, err)
		}
		checkUserFrame(t, ctx, clients[i].stream, map[string]any{"id": id, "email": email})
		return email
	}
	for i := range clients {
		if email := verify(i); email != fmt.Sprintf("user%d@test.com", i+1) {
			t.Fatal("unexpected fixture email", i)
		}
	}
	// Update all clients in one commit while all 99 streams are still live.
	const change = "UPDATE users SET email=replace(email,'@','+pair@') WHERE id BETWEEN 1 AND 99"
	const restore = "UPDATE users SET email=replace(email,'+pair@','@') WHERE id BETWEEN 1 AND 99"
	if _, err := f.db.ExecContext(ctx, change); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.db.ExecContext(t.Context(), restore); err != nil {
			t.Error(err)
		}
	}()
	for i, c := range clients {
		if !strings.Contains(verify(i), "+pair@") {
			t.Fatal("missing update", i)
		}
		if i == len(clients)-1 {
			if _, err := f.db.ExecContext(ctx, restore+" AND id=99"); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(verify(i), "+pair@") {
				t.Fatal("last client did not refresh")
			}
		}
		stopStream(t, c.stop, c.stream)
	}
	cases.verified(t, op.function)
}

func checkUserFrame(t *testing.T, ctx context.Context, stream <-chan *gql.Result, user map[string]any) {
	t.Helper()
	checkFrame(t, ctx, stream, map[string]any{"users": []map[string]any{user}})
}

func checkFrame(t *testing.T, ctx context.Context, stream <-chan *gql.Result, expected map[string]any) {
	t.Helper()
	select {
	case r, ok := <-stream:
		if !ok || len(r.Errors) > 0 {
			t.Fatal(expected, r)
		}
		got, err := json.Marshal(r.Data)
		want, _ := json.Marshal(expected)
		if v := result(got, err, want); v.status != "matched" {
			t.Fatal(expected, v, string(got))
		}
	case <-ctx.Done():
		t.Fatal(expected, ctx.Err())
	}
}

func stopStream(t *testing.T, cancel context.CancelFunc, stream <-chan *gql.Result) {
	t.Helper()
	cancel()
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatal("unexpected frame after cancellation")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("subscription did not stop")
	}
}

// Example_queryWithSyntheticTables uses the authenticated user's key.
// Publish a single read-only root, with no second path to the base table.
func checkCurrentUser(t *testing.T, db *sql.DB, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	cfg := currentUserConfig()
	cfg.Refresh = 20 * time.Millisecond
	api, err := engine.New(ctx, db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	if fields := schema["Query"].Fields; len(fields) != 2 || fields[0].Name != "me" || fields[1].Name != "products" || len(schema["Mutation"].Fields) != 0 {
		t.Fatal("unexpected account roots", fields)
	}
	runner := &queryCounter{Runner: db}
	for _, doc := range []string{`{me{email}}`, `{products{id}}`, `{users{email}}`, `{me{disabled}}`} {
		if r := api.ExecuteOn(ctx, runner, doc, "", map[string]any{"user_id": 1}); len(r.Errors) == 0 || runner.statements != 0 {
			t.Fatal(doc, r, runner.statements)
		}
	}
	// The same function also contains the role filter {id:$user_id}.
	const fn = "Example_queryWithSyntheticTables"
	i := slices.IndexFunc(cases.samples, func(s sample) bool { return s.function == fn && strings.Contains(s.query, "me @object") })
	if i < 0 {
		t.Fatal(fn)
	}
	doc, err := schema.explicit(cases.samples[i].query, nil)
	if err != nil {
		t.Fatal(err)
	}
	var email string
	if err := db.QueryRowContext(ctx, "SELECT email FROM users WHERE id=1").Scan(&email); err != nil || email != "user1@test.com" {
		t.Fatal(email, err)
	}
	resultMe := api.ExecuteOn(context.WithValue(ctx, up.UserIDKey, 1), runner, doc, "", nil)
	got, err := json.Marshal(resultMe.Data)
	if v := result(got, err, []byte(fmt.Sprintf(`{"me":[{"email":%q}]}`, email))); len(resultMe.Errors) != 0 || runner.statements != 1 || v.status != "matched" {
		t.Fatal(resultMe.Errors, v, runner.statements)
	}
	cases.verified(t, fn)
	t.Run("transfer", func(t *testing.T) {
		watch, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		type row = map[string]any
		var product int
		if err := db.QueryRowContext(watch, "SELECT id FROM products WHERE owner_id=1").Scan(&product); err != nil {
			t.Fatal(err)
		}
		const doc = `subscription($user_id:ID!){me{id products(where:{id:{eq:$user_id}}){id}}}`
		streams := make([]<-chan *gql.Result, 2)
		verify := func() {
			t.Helper()
			for i, stream := range streams {
				var n int
				if err := db.QueryRowContext(watch, "SELECT count(*) FROM products WHERE owner_id="+d.Bind(1)+" AND id="+d.Bind(2), i+1, product).Scan(&n); err != nil {
					t.Fatal(err)
				}
				products := []row{}
				if n == 1 {
					products = append(products, row{"id": product})
				}
				checkFrame(t, watch, stream, row{"me": []row{{"id": i + 1, "products": products}}})
			}
		}
		for i := range streams {
			stream, err := api.Subscribe(context.WithValue(watch, up.UserIDKey, i+1), doc, "", row{"user_id": product})
			if err != nil {
				t.Fatal(err)
			}
			streams[i] = stream
		}
		verify()
		change := "UPDATE products SET owner_id=" + d.Bind(1) + " WHERE id=" + d.Bind(2)
		if _, err := db.ExecContext(watch, change, 2, product); err != nil {
			t.Fatal(err)
		}
		defer func() {
			cancel()
			if _, err := db.ExecContext(ctx, change, 1, product); err != nil {
				t.Error(err)
			}
		}()
		verify()
	})
	for _, id := range []int{1, 2, 3, 4} {
		t.Run(fmt.Sprint(id), func(t *testing.T) {
			t.Parallel()
			var email string
			var product int
			if err := db.QueryRowContext(ctx, "SELECT u.email,p.id FROM users u JOIN products p ON p.owner_id=u.id WHERE u.id="+d.Bind(1), id).Scan(&email, &product); err != nil {
				t.Fatal(err)
			}
			counter := &queryCounter{Runner: db}
			who := context.WithValue(ctx, up.UserIDKey, id)
			const query = `query($user_id:ID!){me{id email products{id}} other:me(where:{id:{eq:$user_id}}){email} products{id}}`
			want := []byte(fmt.Sprintf(`{"me":[{"id":%d,"email":%q,"products":[{"id":%d}]}],"other":[],"products":[{"id":%d}]}`, id, email, product, product))
			for range 2 {
				counter.statements = 0
				r := api.ExecuteOn(who, counter, query, "", map[string]any{"user_id": 5 - id})
				data, err := json.Marshal(r.Data)
				if v := result(data, err, want); len(r.Errors) > 0 || counter.statements != 1 || v.status != "matched" {
					t.Fatal(r.Errors, counter.statements, v, string(data))
				}
			}
		})
	}
}

// One private lookup per operation, including aliased roots. Observe the
// caller's transaction, and recheck a live stream on every refresh.
func checkAccountBlock(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx := t.Context()
	cfg, err := accountConfig(ctx, f.db, d)
	if err != nil {
		t.Fatal(err)
	}
	api, err := engine.New(ctx, f.db, d, cfg)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := f.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	counter := &queryCounter{Runner: tx}
	// An inherited decision must never outlive the lookup that produced it.
	stale := context.WithValue(ctx, accountEnabled{}, true)
	const doc = `{a:users(limit:1){id fullName email} b:users(limit:1){id}}`
	check := func(id int, enabled bool) {
		t.Helper()
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM users WHERE disabled=false AND id="+d.Bind(1), id).Scan(&n); err != nil || enabled != (n == 1) {
			t.Fatal(id, n, err)
		}
		counter.statements = 0
		caller := context.WithValue(stale, up.UserIDKey, id)
		r := api.ExecuteOn(caller, counter, doc, "", map[string]any{"role": "admin", "user_id": 1})
		if enabled && len(r.Errors) == 0 {
			data := r.Data.(map[string]any)
			for _, key := range []string{"a", "b"} {
				if len(data[key].([]any)) != 1 {
					t.Fatal("missing visible alias", key)
				}
			}
		}
		if counter.statements != 1+n || enabled && len(r.Errors) != 0 || !enabled && (len(r.Errors) == 0 || r.Errors[0].Message != "access denied" || r.Data != nil) {
			t.Fatalf("id %d, statements %d, result %#v", id, counter.statements, r)
		}
	}
	check(50, false)
	schema, err := discover(ctx, api)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range []string{"Example_queryBlockWithRoles", "Example_queryBlockWithGraphQLRoles"} {
		i := slices.IndexFunc(cases.samples, func(s sample) bool { return s.function == fn && strings.Contains(s.query, "full_name") })
		if i < 0 {
			t.Fatal(fn)
		}
		q, err := schema.explicit(cases.samples[i].query, nil)
		if err != nil {
			t.Fatal(err)
		}
		checkDenied(t, api, context.WithValue(ctx, up.UserIDKey, 50), tx, q, nil, 1)
		cases.verified(t, fn)
	}
	check(1, true)
	check(9999, false)
	counter.statements = 0
	for _, q := range []string{doc, `{users{disabled}}`} {
		if r := api.ExecuteOn(stale, counter, q, "", map[string]any{"user_id": 1}); len(r.Errors) == 0 || counter.statements != 0 {
			t.Fatal(r, counter.statements)
		}
	}
	if _, err := tx.ExecContext(ctx, "UPDATE users SET disabled=true WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	check(1, false)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	watch, cancel := context.WithTimeout(context.WithValue(ctx, up.UserIDKey, 1), 10*time.Second)
	defer cancel()
	stream, err := api.Subscribe(watch, `subscription{users(limit:1){id}}`, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if r := <-stream; r == nil || len(r.Errors) > 0 {
		t.Fatal("first frame", r)
	}
	if _, err := f.db.ExecContext(watch, "UPDATE users SET disabled=true WHERE id=1"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.db.ExecContext(ctx, "UPDATE users SET disabled=false WHERE id=1"); err != nil {
			t.Error(err)
		}
	}()
	if r := <-stream; r == nil || len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || r.Data != nil {
		t.Fatal("revoked frame", r)
	}
	if _, ok := <-stream; ok || watch.Err() != nil {
		t.Fatal("stream did not terminate on revocation")
	}
}

// Exercise different predicate columns using the same trusted roles on both engines.
func checkIntegerGroups(t *testing.T, db *sql.DB, d database) {
	cfg := &up.Config{DBType: d.name, DisableAllowList: true, DBSchemaPollDuration: -1}
	if err := cfg.AddRoleTable("member", "users", up.Query{Columns: []string{"id"}, Filters: []string{`{id:{in:$user_groups}}`}}); err != nil {
		t.Fatal(err)
	}
	copyCfg := up.Config{Roles: cfg.Roles}
	policy := fixturePolicy(&copyCfg, &engine.Discovery{})
	if policy == nil {
		t.Fatal("missing fixture policy")
	}
	ref, err := up.NewGraphJin(cfg, db, up.OptionSetFS(up.NewOsFS(t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	api, err := engine.New(t.Context(), db, d.dialect, engine.Config{NumericScalars: true, Resources: []engine.Resource{{Table: "users", Name: "users", Fields: []string{"id"}, Operations: []string{"list"}}}, Policy: policy})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.WithValue(t.Context(), up.UserIDKey, 1)
	ctx = context.WithValue(ctx, up.IdentityRolesKey, []string{"member"})
	var count int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM users WHERE id IN (1,3)").Scan(&count); err != nil || count != 2 {
		t.Fatal(err, count)
	}
	for _, groups := range [][]string{{"3", "1", "3"}, nil} {
		c := context.WithValue(ctx, up.IdentityVarsKey, map[string]any{up.UserGroupsVar: groups})
		list := `[]`
		if len(groups) > 0 {
			list = `[{"id":1},{"id":3}]`
		}
		want := fmt.Appendf(nil, `{"users":%s}`, list)
		upstreamWant := want
		switch d.name {
		case "sqlite":
			upstreamWant = fmt.Appendf(nil, `{"users":%q}`, list)
		case "mysql":
			// The pinned MySQL reference returns no rows for the string
			// groups against integer IDs. Keep the SQL expectation for us.
			upstreamWant = []byte(`{"users":[]}`)
		}
		reply, err := ref.GraphQL(c, `{users(order_by:{id:asc}){id}}`, json.RawMessage(`{"user_groups":["2"]}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		if v := result(reply.Data, nil, upstreamWant); v.status != "matched" {
			t.Fatal(v, string(reply.Data))
		}
		counter := &queryCounter{Runner: db}
		r := api.ExecuteOn(c, counter, `{users(orderBy:{id:asc}){id}}`, "", map[string]any{"user_groups": []string{"2"}})
		b, err := json.Marshal(r.Data)
		if v := result(b, err, want); v.status != "matched" || len(r.Errors) > 0 || counter.statements != 1 {
			t.Fatal(v, r.Errors, counter.statements, string(b))
		}
	}
}

func checkRoleUnion(t *testing.T, db *sql.DB, d database) {
	cfg := &up.Config{DBType: d.name, DisableAllowList: true, DBSchemaPollDuration: -1}
	cfg.Identity.RoleMode = up.RoleModeUnion
	roles := []string{"finance", "sales", "support"}
	for i, filter := range []string{`{ id: { lte: 2 } }`, `{ name: { eq: "Product 99" } }`, `{ id: { eq: 2 } }`} {
		cols := []string{"id", "name"}
		if i == 0 {
			cols = append(cols, "price")
		}
		if err := cfg.AddRoleTable(roles[i], "products", up.Query{Filters: []string{filter}, Columns: cols}); err != nil {
			t.Fatal(err)
		}
	}
	ref, err := up.NewGraphJin(cfg, db, up.OptionSetFS(up.NewOsFS(t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	ctx := context.WithValue(t.Context(), up.UserIDKey, 1)
	ctx = context.WithValue(ctx, up.IdentityRolesKey, roles)
	var ids []int
	rows, err := db.QueryContext(ctx, "SELECT id FROM products WHERE id<=2 OR name='Product 99' OR id=2 ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if rows.Err() != nil || !slices.Equal(ids, []int{1, 2, 99}) {
		t.Fatal(ids, rows.Err())
	}
	const list = `[{"id":1},{"id":2},{"id":99}]`
	want := []byte(`{"products":` + list + `}`)
	// Pinned upstream SQLite returns a JSON string here. Keep this difference
	// local to the reference check. Our GraphQL list must still be an array.
	upstreamWant := want
	if d.name == "sqlite" {
		upstreamWant = fmt.Appendf(nil, `{"products":%q}`, list)
	}
	res, err := ref.GraphQL(ctx, `{products(order_by:{id:asc}){id}}`, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if v := result(res.Data, nil, upstreamWant); v.status != "matched" {
		t.Fatal(v, string(res.Data))
	}
	if _, err := ref.GraphQL(ctx, `{products{id price}}`, nil, nil); err == nil {
		t.Fatal("upstream allowed price")
	}
	api, err := engine.New(ctx, db, d.dialect, engine.Config{
		NumericScalars: true, Resources: []engine.Resource{{Table: "products", Name: "Product", Fields: []string{"id", "name", "price"}, Operations: []string{"list", "count", "stats"}}},
		Policy: func(ctx context.Context, a engine.Access) (engine.Grant, error) {
			if !reflect.DeepEqual(ctx.Value(up.IdentityRolesKey), roles) || slices.Contains(a.Fields, "price") {
				return engine.Grant{}, errors.New("denied")
			}
			return engine.Grant{MatchAny: []map[string]any{{"id": engine.ReadRanges{{Min: math.MinInt64, Max: 2}}}, {"name": "Product 99"}, {"id": 2}}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &queryCounter{Runner: db}
	r := api.ExecuteOn(ctx, c, `{products(orderBy:{id:asc}){id}}`, "", nil)
	b, err := json.Marshal(r.Data)
	if v := result(b, err, want); len(r.Errors) > 0 || v.status != "matched" || c.statements != 1 {
		t.Fatal(v, string(b), r.Errors, c.statements)
	}
	for _, doc := range []string{
		`{products{id price}}`,
		`{products(where:{price:{gt:1}}){id}}`,
		`{products(orderBy:{price:asc}){id}}`,
		`{products{countPrice}}`,
	} {
		denied := api.ExecuteOn(ctx, c, doc, "", nil)
		if len(denied.Errors) != 1 || denied.Errors[0].Message != "access denied" || c.statements != 1 {
			t.Fatal("price not blocked before SQL", doc, denied.Errors)
		}
	}
	// Two roles grant row 2. Intersect the OR with the client filter before
	// counting and paginating, keeping the total independent of the cursor.
	const page = `query($after:ID){
		products(where:{id:{gt:1}},orderBy:{id:asc},limit:1,after:$after){id cursor}
		total:products(where:{id:{gt:1}}){countRows countId}
	}`
	filtered := ids[1:]
	wantTotal := fmt.Sprintf(`[{"countId":%d,"countRows":%d}]`, len(filtered), len(filtered))
	var after any
	for _, id := range filtered {
		c.statements = 0
		res := api.ExecuteOn(ctx, c, page, "", map[string]any{"after": after})
		if len(res.Errors) != 0 || c.statements != 1 {
			t.Fatal(res.Errors, c.statements)
		}
		data := res.Data.(map[string]any)
		items := data["products"].([]any)
		if len(items) != 1 {
			t.Fatal(items)
		}
		item := items[0].(map[string]any)
		after = item["cursor"]
		total, err := json.Marshal(data["total"])
		if err != nil || after == nil || fmt.Sprint(item["id"]) != fmt.Sprint(id) || string(total) != wantTotal {
			t.Fatal(err, data)
		}
	}
}

func checkRelatedUpdates(t *testing.T, f fixture, dialect catalog.Dialect, cases inventory) {
	ctx := t.Context()
	// Use the generated parent key directly, checking the child's old parent.
	for _, tc := range []struct {
		suffix             string
		parent, child      int
		product, commenter any
		cost               int
	}{
		{"1", 5003, 5, nil, nil, 5},
		{"2", 5004, 6, map[string]any{"id": 26}, map[string]any{"id": 3}, 7},
	} {
		fn := "Example_insertIntoRecursiveRelationshipAndConnectTable" + tc.suffix
		t.Run(fn, func(t *testing.T) {
			op := explicitSample(t, f.schema, cases, fn)
			if tc.suffix == "2" {
				var root map[string]json.RawMessage
				if err := json.Unmarshal(op.want, &root); err != nil || len(root) != 1 || root["comments"] == nil {
					t.Fatal(err, string(op.want))
				}
				op.want, _ = json.Marshal(map[string][]json.RawMessage{"comments": {root["comments"]}})
			}
			const doc = `mutation Attach($parent:CommentsInsertRow!,$child:ID!,$previous:ID!){
				comments(insert:[$parent],attach:{comments:{ids:[$child],expected:{replyToId:{eq:$previous}}}}){
				  id replyToId body product{id} commenter{id} comments{id replyToId}
				}
			}`
			type row = map[string]any
			parent := maps.Clone(cases.original(t, fn).vars["data"].(row))
			link := parent["comments"].(row)
			if len(link) != 2 || link["find"] != "children" || fmt.Sprint(link["connect"].(row)["id"]) != fmt.Sprint(tc.child) {
				t.Fatal("unexpected child link")
			}
			delete(parent, "comments")
			values := row{"parent": f.schema.inputKeys(parent, "CommentsInsertRow"), "child": tc.child, "previous": tc.child - 1}
			expected, _ := json.Marshal(row{"comments": []row{{"id": tc.parent, "replyToId": nil, "body": parent["body"], "product": tc.product, "commenter": tc.commenter, "comments": []row{{"id": tc.child, "replyToId": tc.parent}}}}})
			check := func(test sample) {
				t.Helper()
				tx, err := f.db.BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				c := &queryCounter{Runner: tx}
				res := f.api.ExecuteOn(ctx, c, test.query, "", test.vars)
				if len(res.Errors) != 0 || c.statements != tc.cost {
					t.Fatal(res.Errors, c.statements)
				}
				got, err := json.Marshal(res.Data)
				if v := result(got, err, test.want); v.status != "matched" {
					t.Fatal(v, string(got))
				}
				var n int
				control := fmt.Sprintf(`SELECT count(*) FROM comments c JOIN comments p ON p.id=c.reply_to_id
				WHERE c.id=%d AND p.id=%d AND p.reply_to_id IS NULL`, tc.child, tc.parent)
				if tc.product != nil {
					control += " AND p.product_id=26 AND p.commenter_id=3"
				} else {
					control += " AND p.product_id IS NULL AND p.commenter_id IS NULL"
				}
				if err := tx.QueryRowContext(ctx, control).Scan(&n); err != nil || n != 1 {
					t.Fatal(err, n)
				}
			}
			check(op)
			check(sample{query: doc, vars: values, want: expected})
			if tc.suffix == "2" {
				cases.verified(t, fn)
			}
		})
	}
	// Exercise direct edges of the same chain as the recursive read cases.
	t.Run("comment chain", func(t *testing.T) {
		const doc = `mutation {
			comments(id:50,update:{body:"middle"},related:{
				replyTo:{update:{body:"parent"}}
				comments:{where:{id:{eq:51}},update:{body:"child"}}
			}){id body replyTo{id body} comments{id body}}
		}`
		tx, err := f.db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		c := &queryCounter{Runner: tx}
		r := f.api.ExecuteOn(ctx, c, doc, "", nil)
		if len(r.Errors) > 0 || c.statements != 7 {
			t.Fatal(r.Errors, c.statements)
		}
		got, err := json.Marshal(r.Data)
		if v := result(got, err, []byte(`{"comments":[{"id":50,"body":"middle","replyTo":{"id":49,"body":"parent"},"comments":[{"id":51,"body":"child"}]}]}`)); v.status != "matched" {
			t.Fatal(v, string(got))
		}
		var n int
		const control = `SELECT count(*) FROM comments m JOIN comments p ON m.reply_to_id=p.id JOIN comments c ON c.reply_to_id=m.id
			WHERE m.id=50 AND m.body='middle' AND p.id=49 AND p.body='parent' AND c.id=51 AND c.body='child'`
		if err := tx.QueryRowContext(ctx, control).Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
	})
	const connect = "Example_updateTableAndConnectToRelatedTables"
	t.Run("stale disconnect", func(t *testing.T) {
		op := explicitSample(t, f.schema, cases, connect)
		op.vars["dataDetach"] = map[string]any{"products": map[string]any{"ids": []any{98}}}
		denied := f.api.Execute(ctx, op.query, "", op.vars)
		if len(denied.Errors) != 1 || denied.Errors[0].Message != "attachment target unavailable" {
			t.Fatal(op.query, denied.Errors)
		}
		var unchanged int
		if err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM products WHERE id BETWEEN 98 AND 100 AND owner_id=id AND EXISTS(SELECT 1 FROM users WHERE id=100 AND full_name='User 100')`).Scan(&unchanged); err != nil || unchanged != 3 {
			t.Fatal(unchanged, err)
		}
	})
	scalarCost := 2
	if _, ok := dialect.(interface{ ReturningKey(string) string }); ok {
		scalarCost = 1
	}
	for _, tc := range []struct {
		fn, control string
		cost        int
	}{
		{connect, `SELECT count(*) FROM users u JOIN products p ON p.owner_id=u.id
            WHERE u.id=100 AND u.full_name='Updated user 100' AND p.id=99
            AND EXISTS(SELECT 1 FROM products WHERE id=100 AND owner_id IS NULL)`, 6},
		{"Example_update", `SELECT count(*) FROM products WHERE id=100 AND name='Updated Product 100' AND description='Description for updated product 100'`, scalarCost},
		{"Example_updateMultipleRelatedTables1", `SELECT count(*) FROM purchases b JOIN users u ON u.id=b.customer_id JOIN products p ON p.id=b.product_id WHERE b.id=100 AND b.quantity=6 AND u.full_name='Updated user related to purchase 100' AND p.description='Updated product related to purchase 100'`, 7},
		{"Example_updateTableAndRelatedTable", `SELECT count(*) FROM users u JOIN products p ON p.owner_id=u.id WHERE u.id=90 AND u.full_name='Updated user 90' AND p.id=90 AND p.name='Updated Product 90'`, 5},
	} {
		t.Run(tc.fn, func(t *testing.T) {
			op := explicitSample(t, f.schema, cases, tc.fn)
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			c := &queryCounter{Runner: tx}
			r := f.api.ExecuteOn(ctx, c, op.query, "", op.vars)
			if len(r.Errors) != 0 || c.statements != tc.cost {
				t.Fatal(op.query, r.Errors, c.statements)
			}
			var n int
			if err := tx.QueryRowContext(ctx, tc.control).Scan(&n); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			var want map[string]json.RawMessage
			if err := json.Unmarshal(op.want, &want); err != nil || len(want) != 1 {
				t.Fatal(err)
			}
			for key, object := range want {
				expected, _ := json.Marshal(map[string][]json.RawMessage{key: {object}})
				got, err := json.Marshal(r.Data)
				if v := result(got, err, expected); v.status != "matched" {
					t.Fatal(v, string(got))
				}
			}
			cases.verified(t, tc.fn)
		})
	}
}

// Run both the update and the upstream restore inside an isolated transaction.
// Compare each aliased list to the actual row, including the changed name.
func checkAliasUpdates(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	ctx := context.WithValue(t.Context(), up.UserIDKey, 3)
	for _, tc := range []struct {
		fn, alias, prefix string
		first, count      int
	}{
		{"TestMultiAliasUpdate", "p", "Multi Alias Product ", 87, 2},
		{"TestMultiAliasUpdateThreeRoots", "a", "Tri ", 81, 3},
	} {
		t.Run(tc.fn, func(t *testing.T) {
			tx, err := f.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			type row = map[string]any
			seen := 0
			for _, sample := range cases.samples {
				if sample.function != tc.fn {
					continue
				}
				vars := maps.Clone(sample.vars)
				doc, err := f.schema.explicit(sample.query, vars)
				if err != nil {
					t.Fatal(err)
				}
				res := f.api.ExecuteOn(ctx, tx, doc, "", vars)
				if len(res.Errors) > 0 {
					t.Fatal(res.Errors)
				}
				want := row{}
				for i := range tc.count {
					id := tc.first + i
					var name string
					prefix := tc.prefix
					if seen > 0 {
						prefix = "Product "
					}
					if err := tx.QueryRowContext(ctx, "SELECT name FROM products WHERE id="+d.Bind(1), id).Scan(&name); err != nil || name != fmt.Sprint(prefix, id) {
						t.Fatal(id, name, err)
					}
					item := row{"id": id}
					if seen == 0 {
						item["name"] = name
					}
					want[fmt.Sprint(tc.alias, i+1)] = []row{item}
				}
				data, err := json.Marshal(res.Data)
				expected, _ := json.Marshal(want)
				if v := result(data, err, expected); v.status != "matched" {
					t.Fatal(v, string(data))
				}
				seen++
			}
			if seen != 2 {
				t.Fatal("expected update and restore", seen)
			}
			cases.verified(t, tc.fn)
		})
	}
}

// Verify both pinned forms without changing the original object assertion.
func checkPriceVariables(t *testing.T, f fixture, d catalog.Dialect, cases inventory) {
	t.Setenv("GRAPHJIN_CASE_LANE", "explicit")
	c := candidate{schema: f.schema, price: "50"}
	ctx := t.Context()
	counter := &queryCounter{Runner: f.db}
	seen := 0
	for _, s := range cases.samples {
		if s.path != "tests/query_test.go" || s.function != "Example_queryWithVariables" && s.function != "Example_queryWithVariablesDefaultValue" {
			continue
		}
		seen++
		for _, id := range []int{70, 1, 71, 70} {
			vars := s.vars
			if id != 70 {
				vars = map[string]any{"product_id": id, "product_price": 0}
			}
			raw, err := json.Marshal(vars)
			if err != nil {
				t.Fatal(err)
			}
			doc, values, err := c.prepare(ctx, s.query, raw, nil)
			if err != nil {
				t.Fatal(s.function, err)
			}
			var name string
			err = f.db.QueryRowContext(ctx, "SELECT name FROM products WHERE id="+d.Bind(1)+" AND price>50", id).Scan(&name)
			want := []map[string]any{}
			if err == nil {
				want = append(want, map[string]any{"id": id, "name": name})
			} else if err != sql.ErrNoRows {
				t.Fatal(err)
			}
			if (id == 1) != (len(want) == 0) {
				t.Fatal("unexpected seed", id, name)
			}
			counter.statements = 0
			r := f.api.ExecuteOn(ctx, counter, doc, "", values)
			if len(r.Errors) > 0 || counter.statements != 1 {
				t.Fatal(s.function, doc, r.Errors, counter.statements)
			}
			got, err := json.Marshal(r.Data)
			expected, _ := json.Marshal(map[string]any{"products": want})
			if v := result(got, err, expected); v.status != "matched" {
				t.Fatal(s.function, id, v, string(got))
			}
		}
		cases.verified(t, s.function)
	}
	if seen != 2 {
		t.Fatal("expected both configured variable examples", seen)
	}
}

func TestReplay(t *testing.T) {
	cases := checkedInventory(t)
	out := os.Getenv("GRAPHJIN_REPORT")
	if out == "" {
		out = t.TempDir()
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		t.Fatal(err)
	}
	inv, err := os.Create(filepath.Join(out, "inventory.tsv"))
	if err != nil {
		t.Fatal(err)
	}
	iw := csv.NewWriter(inv)
	iw.Comma = '\t'
	iw.Write([]string{"source", "function", "suite", "document", "column"})
	for _, s := range cases.samples {
		state := s.missing
		if state == "" {
			state = "static"
		}
		iw.Write([]string{s.location(), s.function, scope(s), state, strconv.Itoa(s.column)})
	}
	iw.Flush()
	if err := iw.Error(); err != nil {
		t.Fatal(err)
	}
	if err := inv.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "upstream-tests.txt"), []byte(strings.Join(cases.functions, "\n")+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, d := range replayDatabases {
		t.Run(d.name, func(t *testing.T) {
			cases := cases
			cases.contracts = make(map[string]string)
			path := filepath.Join(out, "contracts-"+d.name+".json")
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
			dsn := os.Getenv("GRAPHJIN_TEST_" + strings.ToUpper(d.name))
			if dsn == "" {
				t.Fatal("missing disposable " + d.name + " fixture")
			}
			f := openFixture(t, d, dsn)
			if d.name == "postgres" {
				t.Run("schema rule", func(t *testing.T) { checkSchemaRule(t, f.db) })
				t.Run("table functions", func(t *testing.T) { checkStableTableFunctions(t, f.db, cases) })
			} else {
				t.Run("table functions", func(t *testing.T) { t.Run(dataCase, func(t *testing.T) { checkPortableData(t, d, cases, dsn) }) })
			}
			t.Run("nested links", func(t *testing.T) { checkNestedLinks(t, f.db, d.dialect) })
			t.Run("integer groups", func(t *testing.T) { checkIntegerGroups(t, f.db, d) })
			t.Run("role union", func(t *testing.T) { checkRoleUnion(t, f.db, d) })
			t.Run("document namespaces", func(t *testing.T) { checkDocumentNamespaces(t, f.db, d.dialect, cases) })
			t.Run("range predicates", func(t *testing.T) { checkRangePredicates(t, f, d.dialect, cases) })
			t.Run("range nested", func(t *testing.T) { checkRangeUpdate(t, f, cases, true) })
			t.Run("range update", func(t *testing.T) { checkRangeUpdate(t, f, cases, false) })
			t.Run("column_references", func(t *testing.T) { checkColumnReferences(t, f, d.dialect, cases) })
			t.Run("query_relations", func(t *testing.T) { checkQueryRelations(t, f.db, d.dialect, cases) })
			t.Run("statistics", func(t *testing.T) { checkStatistics(t, f, d.dialect, cases) })
			t.Run("aggregate_path", func(t *testing.T) { checkAggregatePath(t, f, d.dialect, cases) })
			t.Run("aggregate_forms", func(t *testing.T) { checkAggregateForms(t, f, d.dialect, cases) })
			t.Run("dashboard_examples", func(t *testing.T) { checkDashboardExamples(t, f.db, d, cases) })
			t.Run("manufacturing", func(t *testing.T) { checkManufacturing(t, f.db, d, cases) })
			t.Run("date_windows", func(t *testing.T) { checkDateWindows(t, f.db, d.dialect, cases) })
			t.Run("windows", func(t *testing.T) { checkWindows(t, f.db, d.dialect, cases) })
			t.Run("keywords", func(t *testing.T) { checkKeywords(t, f.db, d.dialect, cases) })
			t.Run("column_policy", func(t *testing.T) { checkColumnPolicy(t, f.db, d.dialect, cases) })
			t.Run("registered_text", func(t *testing.T) { checkRegisteredText(t, f.db, d.dialect, cases) })
			t.Run("documents", func(t *testing.T) { checkDocuments(t, f, d.dialect, cases) })
			t.Run("range pairs", func(t *testing.T) { checkRangePairs(t, f, cases) })
			t.Run("bulk rejections", func(t *testing.T) { checkBulkRejections(t, f, cases) })
			t.Run("bulk updates", func(t *testing.T) { checkBulkUpdates(t, f, cases) })
			t.Run("write validation", func(t *testing.T) { checkWriteValidation(t, f.db, d.dialect, cases) })
			t.Run("composite_offering", func(t *testing.T) { checkCompositeOffering(t, f.db, d.dialect, cases) })
			t.Run("shipment_paths", func(t *testing.T) { checkShipmentPaths(t, f, d.dialect, cases) })
			t.Run("array_slugs", func(t *testing.T) { checkArraySlugs(t, f.db, d.dialect, cases) })
			t.Run("array connect", func(t *testing.T) { checkArrayConnect(t, f.db, d.dialect, cases) })
			t.Run("json keys", func(t *testing.T) { checkJSONKeys(t, f.db, d.dialect, cases) })
			t.Run("discovery_profile", func(t *testing.T) { checkDiscoveryProfile(t, f.db, d.dialect) })
			t.Run("partitions", func(t *testing.T) { checkPartitions(t, f.db, d.dialect, cases) })
			t.Run("compiler_pages", func(t *testing.T) { checkCompilerPages(t, f, d.dialect, cases) })
			t.Run("native reads", func(t *testing.T) { checkNativeReads(t, f.db, d.dialect, cases) })
			t.Run("file_roots", func(t *testing.T) { checkFileRoots(t, f.db, d.dialect, cases) })
			t.Run("remote join", func(t *testing.T) { checkRemoteJoin(t, f.db, d.dialect, cases) })
			t.Run("related updates", func(t *testing.T) { checkRelatedUpdates(t, f, d.dialect, cases) })
			t.Run("alias updates", func(t *testing.T) { checkAliasUpdates(t, f, d.dialect, cases) })
			t.Run("price variables", func(t *testing.T) { checkPriceVariables(t, f, d.dialect, cases) })
			t.Run("user pairs", func(t *testing.T) { checkUserPairs(t, f, d.dialect, cases) })
			t.Run("nested cursors", func(t *testing.T) { checkNestedCursors(t, f, cases) })
			t.Run("cursor under inserts", func(t *testing.T) { checkConcurrentCursor(t, f, d, cases) })
			t.Run("phone snapshots", func(t *testing.T) { checkPhoneSnapshots(t, f, d.dialect, cases) })
			t.Run("current user", func(t *testing.T) { checkCurrentUser(t, f.db, d.dialect, cases) })
			t.Run("aggregate policy", func(t *testing.T) { checkAggregatePolicy(t, f.db, d.dialect, cases) })
			t.Run("account block", func(t *testing.T) { checkAccountBlock(t, f, d.dialect, cases) })
			t.Run("points", func(t *testing.T) { checkPoints(t, f.db, d, cases) })
			t.Run("conflict winners", func(t *testing.T) { checkConflictWinners(t, f, d, cases) })
			t.Run("conflict constraints", func(t *testing.T) { checkConflictConstraints(t, f, d, cases) })
			if t.Failed() {
				return
			}
			evidence, err := json.Marshal(cases.contracts)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, evidence, 0644); err != nil {
				t.Fatal(err)
			}
			t.Run("samples", func(t *testing.T) { checkSamples(t, f, d, cases, out) })
		})
	}
}

func checkSamples(t *testing.T, f fixture, d database, cases inventory, out string) {
	ref, err := up.NewGraphJin(&up.Config{DBType: d.name, DisableAllowList: true, DBSchemaPollDuration: -1}, f.db, up.OptionSetFS(up.NewOsFS(t.TempDir())))
	if err != nil {
		t.Fatal(err)
	}
	defer ref.Close()
	control, controlErr := ref.GraphQL(t.Context(), `{products(limit:1,order_by:{id:asc}){id}}`, nil, nil)
	refOK := controlErr == nil && control != nil && result(control.Data, nil, []byte(`{"products":[{"id":1}]}`)).status == "matched"
	file, err := os.Create(filepath.Join(out, d.name+".tsv"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	w := csv.NewWriter(file)
	w.Comma = '\t'
	w.Write([]string{"source", "function", "suite", "original", "explicit", "original_detail", "explicit_detail", "oracle", "column"})
	for _, s := range cases.samples {
		kind := scope(s)
		var a, b verdict
		oracle := ""
		switch {
		case compilerExample(s.path) && !refOK:
			a = verdict{"no-oracle", "live GraphJin control returned a different response shape on the shared fixture"}
			b = a
		case compilerExample(s.path):
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			r, err := ref.GraphQL(ctx, s.query, nil, nil)
			cancel()
			if err != nil || r == nil || !json.Valid(r.Data) {
				a = verdict{"no-oracle", "upstream could not produce a reference on this fixture"}
				b = a
			} else {
				s.want = r.Data
				a, b = runSample(t.Context(), f, s)
			}
			oracle = "live GraphJin on shared webshop fixture"
		case kind != "integration":
			a = verdict{"inventory-only", kind}
			b = a
		case strings.Contains(s.path, "adventureworks") || strings.Contains(s.path, "core_test.go") || (s.want == nil && s.missing != ""):
			a = verdict{"fixture-required", "use original Go assertions with the original host, variables and fixture"}
			b = a
		case s.query == "":
			a = verdict{"dynamic", s.missing}
			b = a
		case s.want == nil:
			a = verdict{"assertions-required", "no complete single-response upstream Output; see original Go assertion"}
			b = a
		case strings.Contains(s.path, "query_pg_test") && d.name != "postgres":
			a = verdict{"not-applicable", "upstream dialect build constraint"}
			b = a
		default:
			a, b = runSample(t.Context(), f, s)
			oracle = "upstream Output"
		}
		w.Write([]string{s.location(), s.function, kind, a.status, b.status, a.detail, b.detail, oracle, strconv.Itoa(s.column)})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		t.Fatal(err)
	}
}

func TestAnonymousReadPolicy(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE products(id INTEGER PRIMARY KEY, price INTEGER); INSERT INTO products VALUES(1,8)"); err != nil {
		t.Fatal(err)
	}
	for _, rule := range []up.Query{{Columns: []string{"id"}}, {DisableFunctions: true}, {Filters: []string{"{active:true}"}}} {
		var cfg up.Config
		if err := cfg.AddRoleTable("anon", "products", rule); err != nil {
			t.Fatal(err)
		}
		discovery := &engine.Discovery{}
		policy := fixturePolicy(&cfg, discovery)
		if len(rule.Filters) > 0 {
			if policy != nil || len(cfg.Roles) == 0 {
				t.Fatal("unmapped filters silently ignored")
			}
			continue
		}
		e, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{Discovery: discovery, Policy: policy})
		if err != nil {
			t.Fatal(err)
		}
		if r := e.Execute(t.Context(), "{products{id}}", "", nil); len(r.Errors) > 0 {
			t.Fatal(r.Errors)
		}
		for _, doc := range []string{"{products{sumPrice}}", "{products{aggregate(expr:{sum:{mul:[{column:price},{value:2}]}})}}"} {
			counter := &queryCounter{Runner: db}
			r := e.ExecuteOn(t.Context(), counter, doc, "", nil)
			if len(r.Errors) != 1 || r.Errors[0].Message != "access denied" || counter.statements != 0 {
				t.Fatalf("%s: %v (%d statements)", doc, r.Errors, counter.statements)
			}
		}
	}
}

func TestSpatialInput(t *testing.T) {
	schema := clientSchema{
		"Query":          {Fields: []schemaField{{Name: "locations", Type: typeRef{Name: "Locations"}, Args: []schemaField{{Name: "where", Type: typeRef{Name: "LocationsWhere"}}}}}},
		"LocationsWhere": {InputFields: []schemaField{{Name: "near"}, {Name: "inside"}}},
	}
	for _, tc := range []struct{ query, expected string }{
		{`st_dwithin:{point:[-122.4,37.8],distance:10000}`, "near:"},
		{`st_dwithin:{point:[1,2],distance:5,unit:"miles"}`, "8046.72"},
		{`st_dwithin:{point:[1,2],distance:5,unit:"unknown"}`, "st_dwithin:"},
		{`st_dwithin:{point:[1,2],distance:null,unit:"miles"}`, "st_dwithin:"},
		{`st_dwithin:{point:[1,2],distance:5,srid:3857}`, "st_dwithin:"},
		{`near:{point:[1,2],maxDistance:5}`, "meters:"},
		{`st_within:{polygon:[[1,2],[-2,2],[-2,0],[1,0],[1,2]]}`, "inside:"},
		{`st_within:{polygon:[[1,2],[-2,2],[-2,0],[1,1],[1,2]]}`, "st_within:"},
		{`st_within:{polygon:[[1,2],[-2,2],[-2,0],[1,0],[1,1]]}`, "st_within:"},
	} {
		q, err := schema.explicit("{locations(where:{geom:{"+tc.query+"}}){id}}", nil)
		if err != nil || !strings.Contains(q, tc.expected) {
			t.Fatalf("%v: %s", err, q)
		}
	}
}

func TestGroupPolicy(t *testing.T) {
	for _, filter := range []string{"{email:{in:$user_groups}}", "{email:{in:$groups}}", "{email:{in:$user_groups}} {active:true}"} {
		var cfg up.Config
		if err := cfg.AddRoleTable("member", "users", up.Query{Columns: []string{"email"}, Filters: []string{filter}}); err != nil {
			t.Fatal(err)
		}
		policy := fixturePolicy(&cfg, &engine.Discovery{})
		if filter != "{email:{in:$user_groups}}" {
			if policy != nil || len(cfg.Roles) == 0 {
				t.Fatal("unsupported rule accepted")
			}
			continue
		}
		if policy == nil {
			t.Fatal("member group rule not recognized")
		}
		ctx := context.WithValue(t.Context(), up.UserIDKey, 1)
		a := engine.Access{Resource: "users", Action: "list", Fields: []string{"email"}}
		if _, err := policy(ctx, a); err == nil {
			t.Fatal("missing role admitted")
		}
		ctx = context.WithValue(ctx, up.IdentityRolesKey, []string{"member"})
		for _, values := range [][]string{nil, {"red", "blue"}} {
			g, err := policy(context.WithValue(ctx, up.IdentityVarsKey, map[string]any{up.UserGroupsVar: values}), a)
			if got, ok := g.Match["email"].(engine.OneOf); err != nil || !ok || !slices.Equal(got, values) {
				t.Fatalf("unexpected groups: %v %v", g, err)
			}
		}
	}
}
