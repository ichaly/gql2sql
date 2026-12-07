package gql2sql

import (
	"strings"
	"testing"

	"github.com/graphql-go/graphql/language/parser"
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
	if err := checkTokens(strings.Repeat("[", 65)); err == nil {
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
