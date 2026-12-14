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
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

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
	for _, test := range []struct{ got, want, status string }{
		{`{"v":1}`, `{"v":"1"}`, "mismatch"},
		{`{"v":[]}`, `{"v":null}`, "mismatch"},
		{`{"v":[2,1]}`, `{"v":[1,2]}`, "mismatch"},
		{`{"v":9007199254740992}`, `{"v":9007199254740993}`, "mismatch"},
		{`{"v":1.00,"x":null}`, `{"x":null,"v":1}`, "matched"},
	} {
		if got := result([]byte(test.got), nil, []byte(test.want)).status; got != test.status {
			t.Fatal(test, got)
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
	if _, err = db.Exec("CREATE TABLE users(id INTEGER PRIMARY KEY, name TEXT, first_name TEXT); INSERT INTO users VALUES(1,'A',NULL)"); err != nil {
		t.Fatal(err)
	}
	e, err := engine.New(t.Context(), db, sqlite.Dialect{}, engine.Config{NumericScalars: true, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	schema, err := discover(t.Context(), e)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		doc, expected string
		vars          map[string]any
	}{
		{`query { u:users(id:$k) { ...Fields } } fragment Fields on user { id name }`, `{"u":[{"id":1,"name":"A"}]}`, map[string]any{"k": 1}},
		{`mutation{users(id:1,update:$data){first_name}}`, `{"users":[{"first_name":"John"}]}`, map[string]any{"data": map[string]any{"first_name": "John"}}},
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
}

func runSample(ctx context.Context, f fixture, s sample) (verdict, verdict) {
	snapshot := strings.HasPrefix(strings.TrimSpace(s.query), "subscription")
	run := func(q string) (json.RawMessage, error) {
		c, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		return f.target(c, q, s.vars, snapshot)
	}
	data, rawErr := run(s.query)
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
	iw.Write([]string{"source", "function", "suite", "document"})
	for _, s := range cases.samples {
		state := s.missing
		if state == "" {
			state = "static"
		}
		iw.Write([]string{s.location(), s.function, scope(s), state})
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
	for _, d := range []database{{"sqlite", "sqlite3", sqlite.Dialect{}}, {"postgres", "pgx", postgres.Dialect{}}, {"mysql", "mysql", mysql.Dialect{}}} {
		t.Run(d.name, func(t *testing.T) {
			dsn := os.Getenv("GRAPHJIN_TEST_" + strings.ToUpper(d.name))
			if dsn == "" {
				t.Fatal("missing disposable " + d.name + " fixture")
			}
			f := openFixture(t, d, dsn)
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
			w.Write([]string{"source", "function", "suite", "original", "explicit", "original_detail", "explicit_detail", "oracle"})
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
				w.Write([]string{s.location(), s.function, kind, a.status, b.status, a.detail, b.detail, oracle})
			}
			w.Flush()
			if err := w.Error(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
