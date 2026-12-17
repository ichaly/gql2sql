package openapi_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
)

func TestRemoteCursor(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE scores(id TEXT PRIMARY KEY, points INTEGER); INSERT INTO scores VALUES('b',3),('z',NULL),('a',3),('d',1),('c',2),('e',NULL)"); err != nil {
		t.Fatal(err)
	}
	var calls, version atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/labels/dup":
			fmt.Fprint(w, `[{"full_name":"x"},{"full_name":"x"}]`)
		case "/labels/missing":
			fmt.Fprint(w, `[{"points":3}]`)
		default:
			b := `{"full_name":"b","points":3},`
			if version.Load() > 0 {
				b = ""
			}
			fmt.Fprint(w, `[{"full_name":"z"},{"full_name":"a","points":3},{"full_name":"d","points":1},`+b+`{"full_name":"e"},{"full_name":"c","points":2}]`)
		}
	}))
	defer srv.Close()
	type account struct{}
	type language struct{}
	ctx := context.WithValue(t.Context(), account{}, "team")
	document := strings.Replace(strings.Replace(spec, "required: [full_name]", "", 1), "display: {type: boolean}", "points: {type: integer}", 1)
	src := openapi.Source{Document: []byte(document), BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{"getLabels": {Name: "labels", CursorKey: "fullName", Counts: true}},
		Authorize: func(ctx context.Context, _ string, _ map[string]any) (http.Header, error) {
			if ctx.Value(account{}) == "denied" {
				return nil, errors.New("denied")
			}
			if lang, ok := ctx.Value(language{}).(string); ok {
				return http.Header{"Accept-Language": {lang}}, nil
			}
			return nil, nil
		}, Revision: func(ctx context.Context, _ string, _ map[string]any) (string, string) {
			return ctx.Value(account{}).(string), fmt.Sprint(version.Load())
		}}
	build := func(s openapi.Source) (*engine.Engine, error) {
		return engine.New(ctx, db, sqlite.Dialect{}, engine.Config{Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{s.Register}})
	}
	api, err := build(src)
	if err != nil {
		t.Fatal(err)
	}
	const args = `key:"ok",orderBy:{points:desc}`
	query := func(a string) string { return "{labels(" + a + "){fullName cursor}}" }
	page := func(a, suffix string) []string {
		t.Helper()
		res := api.Execute(ctx, query(a), "", nil)
		if len(res.Errors) != 0 {
			t.Fatal(a, res.Errors)
		}
		got := res.Data.(map[string]any)["labels"].([]any)
		rows, err := db.Query("SELECT id FROM scores ORDER BY points DESC NULLS LAST,id " + suffix)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var tokens []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			i := len(tokens)
			if i >= len(got) {
				t.Fatal(a, got, id)
			}
			row := got[i].(map[string]any)
			token, ok := row["cursor"].(string)
			if !ok || token == "" || row["fullName"] != id {
				t.Fatal(a, id, row)
			}
			tokens = append(tokens, token)
		}
		if rows.Err() != nil || len(got) != len(tokens) {
			t.Fatal(a, rows.Err(), got)
		}
		return tokens
	}
	start := page(args+",limit:2", "LIMIT 2")
	// Filtering counts must not remove rows from the cached detail page.
	const counts = `{labels(key:"ok",where:{points:{isNull:false}}){countRows countPoints}}`
	totals := api.Execute(ctx, counts, "", nil)
	encoded, _ := json.Marshal(totals.Data)
	if len(totals.Errors) != 0 || string(encoded) != `{"labels":[{"countPoints":"4","countRows":"4"}]}` || calls.Load() != 1 {
		t.Fatal(totals, calls.Load())
	}
	after := func(s string) string { return `,after:"` + s + `"` }
	before := func(s string) string { return `,before:"` + s + `"` }
	next := page(args+after(start[1])+",limit:3", "LIMIT 3 OFFSET 2")
	if prior := page(args+before(next[2])+",limit:2", "LIMIT 2 OFFSET 2"); prior[0] != next[0] || prior[1] != next[1] {
		t.Fatal(prior, next)
	}
	last := page(args+after(next[2]), "LIMIT -1 OFFSET 5")
	page(args+after(last[0]), "LIMIT 0")
	page(args+before(start[0]), "LIMIT 0")
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	// Both aliases read the same cached response with distinct sort orders.
	const aliases = `query($pos:String!){
 next:labels(key:"ok",orderBy:{points:desc},after:$pos,limit:1){fullName cursor}
 tail:labels(key:"ok",orderBy:{fullName:desc},limit:1){fullName}
 }`
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			res := api.Execute(ctx, aliases, "", map[string]any{"pos": start[1]})
			got, err := json.Marshal(res.Data)
			want := `{"next":[{"cursor":"` + next[0] + `","fullName":"c"}],"tail":[{"fullName":"z"}]}`
			if err != nil || len(res.Errors) > 0 || string(got) != want {
				t.Error(res.Errors, string(got), err)
			}
		})
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	page(args+",where:{points:{gte:2}},limit:3", "LIMIT 3")
	reject := func(c context.Context, a string) {
		t.Helper()
		res := api.Execute(c, query(a), "", nil)
		if len(res.Errors) != 1 || res.Data.(map[string]any)["labels"] != nil {
			t.Fatal(a, res.Errors, res.Data)
		}
	}
	for _, a := range []string{args + after("invalid"), args + after(start[0]) + before(start[1]), args + after(start[0]) + ",offset:0", args + after(start[0]) + ",where:{points:{gt:0}}", `key:"ok",orderBy:{points:asc}` + after(start[0]), `key:"other",orderBy:{points:desc}` + after(start[0])} {
		reject(ctx, a)
	}
	for _, scope := range []string{"", "other", "denied"} {
		reject(context.WithValue(ctx, account{}, scope), args+after(start[0]))
	}
	reject(context.WithValue(ctx, language{}, "en"), args+after(start[1]))
	if calls.Load() != 1 {
		t.Fatal("invalid cursor reached HTTP", calls.Load())
	}
	for _, key := range []string{"dup", "missing"} {
		reject(ctx, `key:"`+key+`"`)
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
	version.Add(1)
	if _, err := db.Exec("DELETE FROM scores WHERE id='b'"); err != nil {
		t.Fatal(err)
	}
	page(args+after(start[1]), "LIMIT -1 OFFSET 1")
	page(args+before(start[1]), "LIMIT 1")
	if calls.Load() != 4 {
		t.Fatal(calls.Load())
	}
	for _, change := range []func(*openapi.Source){
		func(s *openapi.Source) { s.Revision = nil },
		func(s *openapi.Source) { s.Document = []byte(strings.Replace(document, "points:", "count_rows:", 1)) },
		func(s *openapi.Source) { s.Document = []byte(strings.Replace(document, "max_items", "before", 1)) },
		func(s *openapi.Source) { s.Document = []byte(strings.Replace(document, "points:", "cursor:", 1)) },
		func(s *openapi.Source) {
			s.Queries = map[string]openapi.Query{"getLabels": {Name: "labels", CursorKey: "absent"}}
		},
	} {
		invalid := src
		change(&invalid)
		if _, err := build(invalid); err == nil {
			t.Fatal("accepted invalid cursor configuration")
		}
	}
	// Refresh is opt-in. Only subscription roots expose follow.
	const doc = `subscription {labels(key:"ok",limit:1,follow:true,orderBy:{points:desc}){fullName}}`
	if _, err := api.Subscribe(ctx, doc, "", nil); err == nil {
		t.Fatal("unexpected subscription")
	}
	live, err := engine.New(ctx, db, sqlite.Dialect{}, engine.Config{Refresh: 10 * time.Millisecond, Policy: func(context.Context, engine.Access) (engine.Grant, error) { return engine.Grant{}, nil }, Extensions: []engine.Extension{src.Register}})
	if err != nil {
		t.Fatal(err)
	}
	previous := calls.Load()
	if result := live.Execute(ctx, strings.TrimPrefix(doc, "subscription"), "", nil); len(result.Errors) == 0 {
		t.Fatal("follow accepted on query")
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for _, arg := range []string{"limit:0", `limit:1,before:"invalid"`, "limit:1,offset:0"} {
		stream, err := live.Subscribe(ctx, strings.Replace(doc, "limit:1", arg, 1), "", nil)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-stream:
			if result == nil || len(result.Errors) != 1 || calls.Load() != previous {
				t.Fatal(arg, result, calls.Load())
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	bad, err := live.Subscribe(ctx, strings.Replace(doc, "fullName", "countRows", 1), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-bad:
		if result == nil || len(result.Errors) != 1 || calls.Load() != previous {
			t.Fatal(result, calls.Load())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stream, err := live.Subscribe(ctx, doc, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	// No cursor projection is required for the worker to advance.
	for _, want := range []string{"a", "c", "d", "e", "z"} {
		select {
		case result := <-stream:
			if result == nil || len(result.Errors) != 0 {
				t.Fatal(result)
			}
			got, _ := json.Marshal(result.Data)
			if string(got) != `{"labels":[{"fullName":"`+want+`"}]}` {
				t.Fatal(string(got), want)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	cancel()
	if _, ok := <-stream; ok {
		t.Fatal("unexpected frame")
	}

}
