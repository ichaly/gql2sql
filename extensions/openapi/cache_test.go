package openapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/examples/files"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
)

// Match GraphJin TestCombinedCacheInvalidationSources for the SQL, remote
// and file roots. Every new request observes the downstream service directly.
func TestRemoteReads(t *testing.T) {
	ctx := t.Context()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(q string) {
		t.Helper()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE users(id INTEGER PRIMARY KEY,email TEXT,external_id TEXT); INSERT INTO users VALUES(1,'before','key')")
	var calls, version, checks atomic.Int32
	version.Store(1)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/labels/private":
			w.Header().Set("Cache-Control", "no-store")
		case "/labels/expired":
			w.Header().Set("Expires", "0")
		case "/labels/error":
			http.Error(w, "unavailable", 503)
			return
		}
		suffix := ""
		if r.Header.Get("Accept-Language") == "en" {
			suffix = "-en"
		}
		fmt.Fprintf(w, `[{"full_name":"B%d%s"},{"full_name":"A%d%s"}]`, version.Load(), suffix, version.Load(), suffix)
	}))
	defer srv.Close()
	type identity struct {
		lang   string
		denied bool
	}
	type account struct{}

	source := openapi.Source{BaseURL: srv.URL, Transport: srv.Client().Transport,
		Document: []byte(strings.Replace(spec, "      parameters:\n        - {name: max_items, in: query, schema: {type: integer, minimum: 1}}\n", "", 1)),
		Queries:  map[string]openapi.Query{"getLabels": {Name: "labels", Join: &openapi.Join{Table: "users", Column: "external_id", Param: "key"}}},
		Authorize: func(ctx context.Context, _ string, _ map[string]any) (openapi.Authorization, error) {
			checks.Add(1)
			u := ctx.Value(account{}).(identity)
			if u.denied {
				return openapi.Authorization{}, errors.New("denied")
			}
			return openapi.Authorization{Headers: http.Header{"Accept-Language": {u.lang}}}, nil
		},
	}
	store := fstest.MapFS{"guide.txt": {Data: []byte("first")}}
	uploads := files.Source{Name: "uploads", MaxBytes: 64, Open: func(ctx context.Context, key string) (fs.File, string, error) {
		f, err := store.Open(key)
		return f, "", err
	}}
	build := func() *engine.Engine {
		t.Helper()
		api, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{Resources: []engine.Resource{{Table: "users", Fields: []string{"id", "email"}}}, Extensions: []engine.Extension{source.Register, uploads.Register}, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }})
		if err != nil {
			t.Fatal(err)
		}
		return api
	}
	api := build()
	const query = `{users(id:1){email first:labels(orderBy:{fullName:asc},limit:1){fullName} labels{fullName}} uploads(key:"guide.txt"){text}}`
	a := identity{lang: "zh"}
	check := func(u identity, email, text string, n int) {
		t.Helper()
		r := api.Execute(context.WithValue(ctx, account{}, u), query, "", nil)
		got, _ := json.Marshal(r.Data)
		label := strconv.Itoa(n)
		if u.lang == "en" {
			label += "-en"
		}
		want := fmt.Sprintf(`{"uploads":[{"text":%q}],"users":[{"email":%q,"first":[{"fullName":"A%s"}],"labels":[{"fullName":"B%s"},{"fullName":"A%s"}]}]}`, text, email, label, label, label)
		if len(r.Errors) != 0 || string(got) != want {
			t.Errorf("got %s %v; want %s", got, r.Errors, want)
		}
	}
	check(a, "before", "first", 1)
	check(a, "before", "first", 1)
	exec("UPDATE users SET email='after' WHERE id=1")
	check(a, "after", "first", 1)
	store["guide.txt"].Data = []byte("updated")
	check(a, "after", "updated", 1)
	version.Store(2)
	check(a, "after", "updated", 2)
	denied := a
	denied.denied = true
	if r := api.Execute(context.WithValue(ctx, account{}, denied), query, "", nil); len(r.Errors) == 0 || calls.Load() != 5 || checks.Load() != 6 {
		t.Fatal(r.Errors, calls.Load(), checks.Load())
	}
	check(identity{lang: "en"}, "after", "updated", 2)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { check(a, "after", "updated", 2) })
	}
	wg.Wait()
	if calls.Load() != 14 || checks.Load() != 15 {
		t.Fatal(calls.Load(), checks.Load())
	}
	source.Queries["getLabels"] = openapi.Query{Name: "labels"}
	api = build()
	request := func(key string, u identity, want string, n int) {
		t.Helper()
		r := api.Execute(context.WithValue(ctx, account{}, u), "{labels("+key+"){fullName}}", "", nil)
		got, _ := json.Marshal(r.Data)
		if int(calls.Load()) != n || want == "" && len(r.Errors) != 1 || want != "" && (len(r.Errors) != 0 || string(got) != want) {
			t.Fatal(r.Errors, string(got), calls.Load(), n)
		}
	}
	const all = `{"labels":[{"fullName":"B2"},{"fullName":"A2"}]}`
	request(`key:"key",where:{fullName:{eq:"A2"}}`, a, `{"labels":[{"fullName":"A2"}]}`, 15)
	request(`key:"key"`, a, all, 16)
	for i := range 2 {
		request(`key:"private"`, a, all, 17+4*i)
		request(`key:"error"`, a, "", 18+4*i)
		request(`key:"key"`, identity{}, all, 19+4*i)
		request(`key:"expired"`, a, all, 20+4*i)
	}
	request(`key:"other"`, a, all, 25)
	version.Store(3)
	const updated = `{"labels":[{"fullName":"B3"},{"fullName":"A3"}]}`
	request(`key:"key"`, a, updated, 26)
	request(`key:"other"`, a, updated, 27)
}
