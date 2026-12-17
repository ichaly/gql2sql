package graphjintest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/files"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
	"gitee.com/ichaly/gql2sql/gateway"
	"github.com/dosco/graphjin/codesql"
)

const paymentsSpec = `openapi: 3.0.3
info: {title: Payments, version: "1"}
paths:
  /payments/{id}:
    get:
      operationId: payments
      parameters:
        - {in: path, name: id, required: true, schema: {type: string}}
      responses:
        "200":
          description: ok
          content:
            application/json:
              schema:
                type: object
                properties:
                  data:
                    type: array
                    items:
                      type: object
                      properties:
                        desc: {type: string}
                        version: {type: integer}
`

// GraphJin TestCombinedCacheInvalidationSources, outside the SQL assertion suite.
func TestServiceCombinedSources(t *testing.T) {
	compilerDatabases(t, checkedInventory(t), "tests/cache_invalidation_sources_test.go", 3, checkCombined)
}

func checkCombined(t *testing.T, db *sql.DB, d database, docs map[int]string) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const table = "combined_users"
	if _, err := db.ExecContext(ctx, "CREATE TABLE combined_users (id INTEGER PRIMARY KEY,email TEXT NOT NULL,stripe_id TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	defer db.Exec("DROP TABLE combined_users")
	if _, err := db.ExecContext(ctx, "INSERT INTO combined_users VALUES(1,'initial@test.com','payment_id_1001')"); err != nil {
		t.Fatal(err)
	}

	var calls, version atomic.Int32
	version.Store(1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/payments/payment_id_1001" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"data":[{"desc":"payment for payment_id_1001","version":%d}]}`, version.Load())
	}))
	defer srv.Close()
	revisions := map[string]string{"payment_id_1001": "v1"}
	payments := openapi.Source{Document: []byte(paymentsSpec), BaseURL: srv.URL, Transport: srv.Client().Transport,
		Queries:   map[string]openapi.Query{"payments": {Name: "payments", Envelope: "data", Join: &openapi.Join{Table: table, Column: "stripe_id", Param: "id"}}},
		Authorize: func(context.Context, string, map[string]any) (http.Header, error) { return nil, nil },
		Revision: func(_ context.Context, _ string, args map[string]any) (string, string) {
			id, _ := args["id"].(string)
			return "fixture", revisions[id]
		}}

	const key = "docs/guide.txt"
	store := fstest.MapFS{key: {Data: []byte("one")}}
	idx, err := files.NewIndex("fixture", []files.Entry{{Key: key, Size: 3}})
	if err != nil {
		t.Fatal(err)
	}
	uploads := files.Source{Name: "uploads", MaxBytes: 64, Index: func(context.Context) (*files.Index, error) { return idx, nil }, Open: func(_ context.Context, key string) (fs.File, string, error) {
		f, err := store.Open(key)
		return f, "", err
	}}
	policy := func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }
	app, err := engine.New(ctx, db, d.dialect, engine.Config{NumericScalars: true, Policy: policy, Resources: []engine.Resource{{Table: table, PublicName: "users", Fields: []string{"id", "email", "stripe_id"}, Writable: []string{"email"}}}, Extensions: []engine.Extension{uploads.Register, payments.Register}})
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	var snippet, hash string
	write := func(n int) {
		t.Helper()
		snippet = fmt.Sprintf("func WatchMe() int {\n\treturn %d\n}", n)
		body := []byte("package main\n\n" + snippet + "\n")
		hash = fmt.Sprintf("%x", sha256.Sum256(body))
		if err := os.WriteFile(filepath.Join(root, "main.go"), body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(1)
	index, _, err := codesql.OpenManaged(ctx, codesql.Options{Name: "code", Root: root, CacheDir: t.TempDir(), Watch: true})
	if err != nil {
		t.Fatal(err)
	}
	defer index.Close()
	if _, err = index.DB.ExecContext(ctx, `CREATE VIEW symbols AS SELECT id, kind, name, hash, CAST(codesql_source(abs_path,start_byte,end_byte,0) AS TEXT) AS code FROM gj_code WHERE kind='symbol'`); err != nil {
		t.Fatal(err)
	}
	code, err := engine.New(ctx, index.DB, sqlite.Dialect{}, engine.Config{ReadOnly: true, Policy: policy, Resources: []engine.Resource{{Table: "symbols", PublicName: "gjCode", View: &engine.View{Key: "id"}, Fields: []string{"id", "name", "kind", "hash", "code"}}}})
	if err != nil {
		t.Fatal(err)
	}
	h, err := gateway.Compose(ctx, gateway.Config{Services: []gateway.Service{{Name: "app", Local: app}, {Name: "code", Local: code}}})
	if err != nil {
		t.Fatal(err)
	}

	request := gatewayCheck(t, ctx, h)
	query := strings.NewReplacer("gj_code", "gjCode", "stripe_id", "stripeId").Replace(docs[165])
	check := func(n int, email string, payment int32) {
		t.Helper()
		want := fmt.Sprintf(`{"data":{"users":[{"id":1,"email":%q,"stripeId":"payment_id_1001","payments":[{"desc":"payment for payment_id_1001","version":%d}]}],"uploads":[{"key":"docs/guide.txt","etag":"%x"}],"gjCode":[{"name":"WatchMe","code":%q,"hash":%q}]}}`, email, payment, sha256.Sum256(store[key].Data), snippet, hash)
		var wg sync.WaitGroup
		for range n {
			wg.Go(func() { request(query, want) })
		}
		wg.Wait()
		if t.Failed() || calls.Load() != payment {
			t.Fatalf("calls=%d want %d", calls.Load(), payment)
		}
	}
	check(1, "initial@test.com", 1)
	check(1, "initial@test.com", 1)
	check(8, "initial@test.com", 1)
	request(docs[108], `{"data":{"users":[{"id":1,"email":"updated@test.com"}]}}`)
	var email string
	if err = db.QueryRowContext(ctx, "SELECT email FROM combined_users WHERE id=1").Scan(&email); err != nil || email != "updated@test.com" {
		t.Fatal(email, err)
	}
	check(1, email, 1)
	store[key].Data = []byte("two")
	check(1, email, 1)
	changed := make(chan struct{}, 1)
	index.SetSourceChangeHook(func() {
		select {
		case changed <- struct{}{}:
		default:
		}
	})
	write(2)
	select {
	case <-changed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var got string
	if err = index.DB.QueryRowContext(ctx, "SELECT hash FROM gj_code WHERE name='WatchMe' AND kind='symbol'").Scan(&got); err != nil || got != hash {
		t.Fatal(got, hash, err)
	}
	check(1, email, 1)
	version.Store(2)
	check(1, email, 1)
	revisions["payment_id_1001"] = "v2"
	check(1, email, 2)
}

func gatewayResponse(ctx context.Context, h http.Handler, q string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"query": q})
	r := httptest.NewRequestWithContext(ctx, http.MethodPost, "/graphql", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func gatewayCheck(t *testing.T, ctx context.Context, h http.Handler) func(string, string) {
	return func(q, want string) {
		w := gatewayResponse(ctx, h, q)
		if v := result(w.Body.Bytes(), nil, []byte(want)); w.Code != 200 || v.status != "matched" {
			t.Errorf("%d %s %v", w.Code, w.Body.String(), v)
		}
	}
}
