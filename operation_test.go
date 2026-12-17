package gql2sql

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"gitee.com/ichaly/gql2sql/internal/querylimit"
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
			_, err := parseDocument(b.String())
			if (err == nil) != (n == 22) || err != nil && len(err.Error()) > 256 {
				t.Fatalf("reverse=%t depth=%d: %v", reverse, n, err)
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
