package gql2sql

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"gitee.com/ichaly/gql2sql/internal/querylimit"
	"github.com/gql-go/graphql/gqlerrors"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
)

func TestDocumentLimitsAndSelection(t *testing.T) {
	for _, tc := range []struct {
		doc, name string
		valid     bool
	}{{"query A{x} query B{y}", "A", true}, {"query A{x} query B{y}", "", false}, {"query A{x}", "B", false}, {"{x}", "", true}} {
		doc, err := parser.Parse(parser.ParseParams{Source: tc.doc})
		if err != nil {
			t.Fatal(err)
		}
		_, err = operation(doc, tc.name)
		if (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
	}
	if err := querylimit.CheckTokens(strings.Repeat("[", 65)); err == nil {
		t.Fatal("nesting budget")
	}
	doc, err := parser.Parse(parser.ParseParams{Source: "{a{...F}} fragment F on Test{a{...F}}"})
	if err != nil {
		t.Fatal(err)
	}
	if err := budget(doc); err == nil {
		t.Fatal("unbounded fragment traversal")
	}
}

func TestSubscriptionRoot(t *testing.T) {
	for _, tc := range []struct {
		doc   string
		valid bool
	}{
		{`subscription{products{id} products{name}}`, true},
		{`subscription{products{name @include(if:true)}}`, true},
		{`subscription{a:products{id} ...More} fragment More on Subscription{b:products{id}}`, false},
		{`subscription{__typename}`, false},
		{`subscription{...More @skip(if:false)} fragment More on Subscription{products{id}}`, false},
	} {
		doc, err := parser.Parse(parser.ParseParams{Source: tc.doc})
		if err != nil {
			t.Fatal(err)
		}
		if err := budget(doc); (err == nil) != tc.valid {
			t.Errorf("%s: %v", tc.doc, err)
		}
	}
}

func TestSubscriptionVariableSnapshot(t *testing.T) {
	doc, err := parser.Parse(parser.ParseParams{Source: `subscription Watch($ids:[ID!],$after:ID){items(where:{id:{in:$ids}},after:$after){id}}`})
	if err != nil {
		t.Fatal(err)
	}
	op, err := operation(doc, "Watch")
	if err != nil {
		t.Fatal(err)
	}
	input := map[string]any{"after": "token", "unused": make(chan int)}
	scalar, err := subscriptionVariables(op, input)
	if err != nil || len(scalar) != 1 {
		t.Fatal(scalar, err)
	}
	input["after"] = nil
	if scalar["after"] != "token" {
		t.Fatal("caller changed subscription cursor")
	}
	ids := []int64{9007199254740993}
	input["ids"] = ids
	snapshot, err := subscriptionVariables(op, input)
	if err != nil {
		t.Fatal(err)
	}
	ids[0] = 0
	if after, ok := snapshot["after"]; !ok || after != nil || snapshot["ids"].([]any)[0] != json.Number("9007199254740993") {
		t.Fatal(snapshot)
	}
	input["ids"] = input["unused"]
	if _, err := subscriptionVariables(op, input); err == nil {
		t.Fatal("accepted non-JSON variable")
	}
}

func BenchmarkSubscriptionVariables(b *testing.B) {
	doc, err := parser.Parse(parser.ParseParams{Source: `subscription Watch($after:ID,$where:ProductsWhere){products(after:$after,where:$where){id}}`})
	if err != nil {
		b.Fatal(err)
	}
	op, err := operation(doc, "Watch")
	if err != nil {
		b.Fatal(err)
	}
	for name, vars := range map[string]map[string]any{
		"cursor": {"after": "token"},
		"filter": {"where": map[string]any{"id": map[string]any{"in": []any{"1", "2", "3"}}}},
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				if _, err := subscriptionVariables(op, vars); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// GraphJin graph/fragment_forward_test.go. Our depth budget includes the
// operation root, the field and every expanded spread.
func TestFragmentBudgets(t *testing.T) {
	for _, reverse := range []bool{false, true} {
		for _, n := range []int{22, 23, 100, 101, 3000} {
			var b strings.Builder
			for i := range n {
				if reverse {
					i = n - 1 - i
				}
				fmt.Fprintf(&b, "fragment F%d on Products {", i)
				if i+1 < n {
					fmt.Fprintf(&b, "...F%d", i+1)
				} else {
					b.WriteString("id")
				}
				b.WriteString("} ")
			}
			b.WriteString("{products{...F0}}")
			doc := b.String()
			for cycle, query := range []string{doc, strings.Replace(doc, "id}", "...F0}", 1)} {
				_, err := parseDocument(query)
				if (err == nil) != (cycle == 0 && n == 22) || err != nil && len(err.Error()) > 256 {
					t.Fatalf("reverse=%t depth=%d cycle=%d: %v", reverse, n, cycle, err)
				}
			}
		}
	}
	for _, n := range []int{681, 682, 700} {
		// Definition plus two uses cost 3*n+3 selections.
		_, err := parseDocument("fragment A on Products {" + strings.Repeat("id ", n) + "} query {products {...A ...A}}")
		if (err == nil) != (n == 681) {
			t.Fatal(n, err)
		}
	}
}

// GraphJin agent/agent_test.go:593-600 tests syntax, independent of schema.
func TestMutationOperation(t *testing.T) {
	for _, tc := range []struct{ doc, kind string }{
		{`mutation { createUser { id } }`, "mutation"},
		{`fragment userBits on users { id }
mutation CreateUser { users(insert: { id: 1 }) { id } }`, "mutation"},
		{`{ users { id } }`, "query"},
		{`query GetUsers($input: MutationInput) { users { id } }`, "query"},
		{`query mutation { users { id } }`, "query"},
		{`query { logs(where: { message: { eq: "mutation { unsafe }" } }) { id } }`, "query"},
		{`query { logs(where: { message: { eq: """mutation { unsafe }""" } }) { id } }`, "query"},
	} {
		doc, err := parseDocument(tc.doc)
		if err != nil {
			t.Fatal(tc.doc, err)
		}
		op, err := operation(doc, "")
		if err != nil || op.Operation != tc.kind {
			t.Fatal(tc.doc, op, err)
		}
	}
}

func TestRepeatedFieldError(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT, private_note TEXT, engine_config TEXT)"); err != nil {
		t.Fatal(err)
	}
	api, err := New(t.Context(), db, sqlite.Dialect{}, Config{Resources: []Resource{{Table: "items", Fields: []string{"id", "label", "engine_config"}}}, Policy: func(context.Context, Access) (Grant, error) { t.Error("unexpected authorization"); return Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	const allowed = "{items{id}}"
	limited, err := api.WithDocuments([]string{allowed})
	if err != nil {
		t.Fatal(err)
	}
	const doc = "query Q{items{...Part}}\nfragment Part on Items {\n alias:missingValue\n}"
	first := api.Execute(t.Context(), doc, "Q", nil)
	if len(first.Errors) != 1 || first.Data != nil || api.rejected.Len() != 1 || api.parsed.Contains(documentKey(doc)) {
		t.Fatal(first.Errors)
	}
	want, _ := json.Marshal(first)
	if strings.Contains(string(want), "privateNote") || !strings.Contains(string(want), `"availableFields":["countEngineConfig","countId","countLabel","countRows","cursor","engineConfig","id","label"]`) {
		t.Fatal(string(want))
	}
	check := func() {
		r := api.Execute(t.Context(), doc, "Q", nil)
		if got, _ := json.Marshal(r); string(got) != string(want) {
			t.Error(string(got))
			return
		}
		issue := r.Errors[0]
		original := issue.OriginalError().(*gqlerrors.Error)
		field := original.Nodes[0].(*ast.Field)
		if field.Name.Value != "missingValue" || field.Alias.Value != "alias" || issue.Locations[0].Line != 3 || string(original.Source.Body) != doc {
			t.Error(issue)
			return
		}
		issue.Extensions["availableFields"].([]string)[0] = "changed"
		issue.Extensions["remaining"] = 42
		field.Name.Value = "changed"
		original.Source.Body[0] = 'x'
		issue.Locations[0].Line = 99
	}
	var group sync.WaitGroup
	for range 16 {
		group.Go(check)
	}
	group.Wait()
	check()
	if r := limited.Execute(t.Context(), doc, "Q", nil); len(r.Errors) != 1 || r.Errors[0].Message != "unregistered document" || r.Errors[0].Extensions != nil {
		t.Fatal(r.Errors)
	}
	for _, q := range []string{"{items{missingA missingB}}", "{items(unknown:1){id}}", "{items{"} {
		if r := api.Execute(t.Context(), q, "", nil); len(r.Errors) == 0 || api.rejected.Len() != 1 {
			t.Fatal(q, r.Errors)
		}
	}
	for i := range 65 {
		api.Execute(t.Context(), fmt.Sprintf("{items{unknown%d}}", i), "", nil)
	}
	if api.rejected.Len() != 64 || !api.parsed.Contains(documentKey(allowed)) {
		t.Fatal(api.rejected.Len(), api.parsed.Len())
	}
	check()
}

func TestInputChoices(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE receipts(id INTEGER PRIMARY KEY, reference TEXT, recorded_at TEXT, approved TEXT, private_note TEXT)"); err != nil {
		t.Fatal(err)
	}
	api, err := New(t.Context(), db, sqlite.Dialect{}, Config{Resources: []Resource{{Table: "receipts", Fields: []string{"id", "reference", "recorded_at", "approved"}, Writable: []string{"reference", "recorded_at"}}}, Policy: func(context.Context, Access) (Grant, error) { t.Fatal("unexpected authorization"); return Grant{}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	for doc, want := range map[string]string{
		`mutation{receipts(insert:{paymentReference:"a",paidAt:"x"}){id}}`:                          "id,recordedAt,reference",
		`mutation{receipts(insert:[{reference:"a"},{paidAt:"x"}]){id}}`:                             "id,recordedAt,reference",
		`mutation{...Edit} fragment Edit on Mutation{a:receipts(id:1,update:{approved:"yes"}){id}}`: "recordedAt,reference",
		`mutation{receipts(changes:[{id:1,patch:{approved:"yes"}}]){id}}`:                           "recordedAt,reference",
	} {
		r := api.Execute(t.Context(), doc, "", nil)
		if len(r.Errors) != 1 || r.Data != nil || !strings.Contains(r.Errors[0].Message, "Unknown field.") || len(r.Errors[0].Locations) != 1 {
			t.Fatal(doc, r.Errors)
		}
		e := r.Errors[0].Extensions
		fields, _ := e["availableFields"].([]string)
		if strings.Join(fields, ",") != want || e["remaining"] != 0 {
			t.Fatal(doc, e)
		}
	}
}

// A socket selects the operation before deciding how to send its result.
// Evicting the shared cache between these steps must not trigger a second lookup.
func TestSelectedOperationDispatch(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY); INSERT INTO items VALUES(1)"); err != nil {
		t.Fatal(err)
	}
	const doc = "query Read{items{id}} subscription Watch{items{id}}"
	api, err := New(t.Context(), db, sqlite.Dialect{}, Config{
		Refresh: time.Hour, Documents: []string{doc},
		Policy: func(context.Context, Access) (Grant, error) { return Grant{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer api.Retire()
	for _, name := range []string{"Read", "Watch"} {
		req := request{operationRequest: operationRequest{Operation: name}}
		if result := api.selectOperation(&req.operationRequest, ""); result != nil {
			t.Fatal(result.Errors)
		}
		key := documentKey(doc)
		if !api.parsed.Contains(key) {
			t.Fatal("missing selected document")
		}
		api.parsed.Remove(key)
		if api.parsed.Contains(key) {
			t.Fatal("document still cached")
		}
		if name == "Read" {
			result := api.executeRequest(t.Context(), &req)
			data, err := json.Marshal(result.Data)
			if err != nil || len(result.Errors) != 0 || string(data) != `{"items":[{"id":"1"}]}` {
				t.Fatal(string(data), err, result.Errors)
			}
		} else {
			plan, err := api.planSubscription(&req.operationRequest)
			if err != nil || plan.doc != req.doc || plan.name != name {
				t.Fatal(plan, err)
			}
		}
		if api.parsed.Contains(key) {
			t.Fatalf("%s loaded the document twice", name)
		}
	}
}

func TestOperationPlanIsolation(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO items VALUES(1,'A'),(2,'B')"); err != nil {
		t.Fatal(err)
	}
	type identity struct{}
	const doc = `query Read($show:Boolean!){items{id value:label @include(if:$show)}}
	query Other($id:ID=1){matched:items(id:$id){id}}`
	api, err := New(t.Context(), db, sqlite.Dialect{}, Config{
		Documents: []string{doc},
		Policy: func(ctx context.Context, a Access) (Grant, error) {
			return Grant{Match: map[string]any{"label": ctx.Value(identity{})}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer api.Retire()
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			tenant := []string{"A", "B"}[i%2]
			ctx := context.WithValue(t.Context(), identity{}, tenant)
			id := fmt.Sprint(1 + i%2)
			show := i%4 < 2
			want := `{"items":[{"id":"` + id + `"`
			if show {
				want += `,"value":"` + tenant + `"`
			}
			for _, tc := range []struct {
				name string
				vars map[string]any
				want string
			}{
				{"Read", map[string]any{"show": show}, want + `}]}`},
				{"Other", map[string]any{"id": id}, `{"matched":[{"id":"` + id + `"}]}`},
			} {
				got := api.Execute(ctx, "", tc.name, tc.vars)
				data, err := json.Marshal(got.Data)
				if err != nil || len(got.Errors) > 0 || string(data) != tc.want {
					t.Errorf("%s: %s want %s, %v %v", tc.name, data, tc.want, err, got.Errors)
				}
			}
		})
	}
	wg.Wait()
	cached, ok := api.parsed.Get(documentKey(doc))
	if !ok {
		t.Fatal("document not cached")
	}
	first, ok := cached.plans.Load("Read")
	second, exists := cached.plans.Load("Other")
	if !ok || !exists || first == second {
		t.Fatal("operation plan not isolated")
	}
	ctx := context.WithValue(t.Context(), identity{}, "A")
	if len(api.Execute(ctx, "", "Other", map[string]any{"id": nil}).Errors) == 0 {
		t.Fatal("explicit null used the cached default")
	}
	got := api.Execute(ctx, "", "Other", nil)
	data, err := json.Marshal(got.Data)
	again, _ := cached.plans.Load("Other")
	if err != nil || len(got.Errors) != 0 || string(data) != `{"matched":[{"id":"1"}]}` || again != second {
		t.Fatal(string(data), got.Errors, err, again == second)
	}
}

// A scan of unique literal IDs must not evict the recurring query or retain
// the caller's variables, tenant scope or previous result.
func TestDocumentCacheChurn(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("CREATE TABLE items(id INTEGER PRIMARY KEY, label TEXT); INSERT INTO items VALUES(1,'A'),(2,'B')"); err != nil {
		t.Fatal(err)
	}
	type identity struct{}
	api, err := New(t.Context(), db, sqlite.Dialect{}, Config{
		Policy: func(ctx context.Context, a Access) (Grant, error) {
			return Grant{Match: map[string]any{"label": ctx.Value(identity{})}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer api.Retire()
	const doc = `query Item($id:ID!){items(id:$id){id label}}`
	check := func(tenant string, id int, want string) {
		t.Helper()
		r := api.Execute(context.WithValue(t.Context(), identity{}, tenant), doc, "", map[string]any{"id": id})
		data, err := json.Marshal(r.Data)
		if len(r.Errors) != 0 || err != nil || string(data) != want {
			t.Fatal(string(data), err, r.Errors)
		}
	}
	check("A", 1, `{"items":[{"id":"1","label":"A"}]}`)
	check("A", 2, `{"items":[]}`)
	key := documentKey(doc)
	before, ok := api.parsed.Peek(key)
	if !ok {
		t.Fatal("missing prepared query")
	}
	for id := range 512 {
		if _, errs := api.prepare(fmt.Sprintf("{items(id:%d){id}}", id)); len(errs) > 0 {
			t.Fatal(errs)
		}
	}
	if after, ok := api.parsed.Peek(key); !ok || before != after || api.parsed.Len() != 256 || api.parsed.Contains(documentKey("{items(id:0){id}}")) {
		t.Fatal("unexpected document eviction", api.parsed.Len())
	}
	check("B", 1, `{"items":[]}`)
	check("B", 2, `{"items":[{"id":"2","label":"B"}]}`)

	// A hash hit with different text must never select a different operation.
	const other = "{items(id:2){id}}"
	api.parsed.Add(documentKey(other), before)
	parsed, errs := api.prepare(other)
	if len(errs) != 0 || parsed == before || parsed.text != other {
		t.Fatal("different document reused", errs)
	}
}
