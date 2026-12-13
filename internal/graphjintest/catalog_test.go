package graphjintest

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"html/template"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
)

type catalogEntry struct {
	Source, Function, Scope, Document, Missing string
	Kinds                                      []string
	Results                                    []string
}

func documentKinds(q string) []string {
	if q == "" {
		return []string{"dynamic"}
	}
	d, err := parser.Parse(parser.ParseParams{Source: q})
	if err != nil {
		return []string{"unparsed"}
	}
	var kinds []string
	for _, def := range d.Definitions {
		if op, ok := def.(*ast.OperationDefinition); ok && !slices.Contains(kinds, op.Operation) {
			kinds = append(kinds, op.Operation)
		}
	}
	if len(kinds) == 0 {
		return []string{"fragment"}
	}
	return kinds
}

func TestOperationCatalogKinds(t *testing.T) {
	for q, want := range map[string]string{
		"{ users { id } }": "query",
		"fragment F on User { id } mutation M { a } query Q { b }": "mutation,query",
		"fragment F on User { id }":                                "fragment",
		"subscription { users(id:$id) { id } }":                    "subscription",
		"query {":                                                  "unparsed", "": "dynamic",
	} {
		if got := strings.Join(documentKinds(q), ","); got != want {
			t.Errorf("%s: got %q, want %q", q, got, want)
		}
	}
}

// 与执行报告分开生成。一个函数可以含多个文档，断言结果只属于整个函数。
func TestOperationCatalog(t *testing.T) {
	out := os.Getenv("GRAPHJIN_CATALOG")
	if out == "" {
		t.Skip("set GRAPHJIN_CATALOG for offline catalog")
	}
	inv := checkedInventory(t)
	file, err := os.Open("baseline.tsv")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader := csv.NewReader(file)
	reader.Comma = '\t'
	rows, err := reader.ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	baseline := map[string][]string{}
	for _, row := range rows[1:] {
		baseline[row[0]+"#"+row[1]] = row
	}
	if len(baseline) != len(inv.functions) {
		t.Fatal("baseline function count differs from upstream")
	}
	seen := map[string]bool{}
	var entries []catalogEntry
	var lines bytes.Buffer
	encoder := json.NewEncoder(&lines)
	add := func(e catalogEntry, key string) {
		if row := baseline[key]; row != nil {
			e.Scope = row[2]
			e.Results = row[4:]
		} else {
			e.Scope = "other"
		}
		entries = append(entries, e)
		if err := encoder.Encode(e); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range inv.samples {
		key := s.path + "#" + s.function
		seen[key] = true
		add(catalogEntry{Source: s.location(), Function: s.function, Document: s.query, Missing: s.missing, Kinds: documentKinds(s.query)}, key)
	}
	for _, key := range inv.functions {
		if baseline[key] == nil {
			t.Fatal("missing baseline", key)
		}
		if !seen[key] {
			path, name, _ := strings.Cut(key, "#")
			add(catalogEntry{Source: path, Function: name, Kinds: []string{"indirect"}}, key)
		}
	}
	tmpl, err := template.ParseFiles("catalog.html")
	if err != nil {
		t.Fatal(err)
	}
	var page bytes.Buffer
	if err := tmpl.Execute(&page, struct {
		Commit  string
		Entries []catalogEntry
	}{upstreamCommit, entries}); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(out, 0755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"operations.jsonl": lines.Bytes(), "operations.html": page.Bytes()} {
		if err := os.WriteFile(filepath.Join(out, name), data, 0644); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("%d positions, %d additional functions", len(inv.samples), len(entries)-len(inv.samples))
}
