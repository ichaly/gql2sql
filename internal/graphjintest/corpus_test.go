// The corpus stays in its upstream checkout. Source coordinates identify every
// occurrence, including duplicates used by different tests or dialects.
package graphjintest

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const upstreamCommit = "555f86664021dddbe0a325486127c8ff4c97d71e"

type sample struct {
	path, function, query, missing string
	line                           int
	vars                           map[string]any
	want                           json.RawMessage
}

func (my sample) location() string { return fmt.Sprintf("%s:%d", my.path, my.line) }

type bulkRejection struct{ name, query, data string }

type inventory struct {
	contracts      map[string]string
	bulkRejections []bulkRejection
	samples        []sample
	functions      []string
}

var operationStart = regexp.MustCompile(`^(?:(?:query|mutation|subscription|fragment)\b[^{;]*\{|\{\s*(?:[A-Za-z_][A-Za-z_0-9]*|\.\.\.))`)
var dbCall = map[string]int{"GraphQL": 1, "GraphQLTx": 2, "Subscribe": 1}

func looksLikeDocument(s string) bool {
	s = strings.TrimSpace(strings.TrimPrefix(s, "\uFEFF"))
	for strings.HasPrefix(s, "#") {
		_, s, _ = strings.Cut(s, "\n")
		s = strings.TrimSpace(s)
	}
	return operationStart.MatchString(s) && strings.Contains(s, "}")
}

func expressionString(x ast.Expr, bindings map[string]ast.Expr, depth int) (string, bool) {
	if depth > 12 {
		return "", false
	}
	switch v := x.(type) {
	case *ast.BasicLit:
		if v.Kind == token.STRING {
			s, err := strconv.Unquote(v.Value)
			return s, err == nil
		}
	case *ast.Ident:
		if a := bindings[v.Name]; a != nil {
			return expressionString(a, bindings, depth+1)
		}
	case *ast.BinaryExpr:
		if v.Op == token.ADD {
			a, ok := expressionString(v.X, bindings, depth+1)
			b, bok := expressionString(v.Y, bindings, depth+1)
			return a + b, ok && bok
		}
	case *ast.CallExpr:
		if len(v.Args) == 1 {
			sel, ok := v.Fun.(*ast.SelectorExpr)
			if ok && sel.Sel.Name == "RawMessage" {
				return expressionString(v.Args[0], bindings, depth+1)
			}
		}
	}
	return "", false
}

func scanGo(path string, data []byte, out *inventory) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, data, parser.ParseComments)
	if err != nil {
		return err
	}
	output := map[string]string{}
	for _, example := range doc.Examples(file) {
		output["Example"+example.Name] = strings.TrimSpace(example.Output)
	}
	position := func(pos token.Pos) int { return fset.Position(pos).Line }
	for _, decl := range file.Decls {
		if global, ok := decl.(*ast.GenDecl); ok && (global.Tok == token.VAR || global.Tok == token.CONST) {
			ast.Inspect(global, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if ok && lit.Kind == token.STRING {
					q, err := strconv.Unquote(lit.Value)
					if err == nil && looksLikeDocument(q) {
						out.samples = append(out.samples, sample{path: path, function: "(package)", query: q, line: position(lit.Pos())})
					}
				}
				return true
			})
		}
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		name := fn.Name.Name
		if strings.HasPrefix(path, "tests/") && (strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Example")) {
			out.functions = append(out.functions, path+"#"+name)
		}
		bindings := map[string]ast.Expr{}
		local := map[string][]sample{}
		var unresolved []sample
		calls := 0
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.CompositeLit:
				// Keep all variable sets for the same document without changing
				// the corpus's per-document inventory or upstream assertion counts.
				if name == "TestBulkUpdateRejectsUnmatchableRows" && n.Type == nil {
					var tc bulkRejection
					for _, item := range n.Elts {
						pair, ok := item.(*ast.KeyValueExpr)
						if !ok {
							continue
						}
						key, ok := pair.Key.(*ast.Ident)
						if !ok {
							continue
						}
						value, _ := expressionString(pair.Value, bindings, 0)
						switch key.Name {
						case "name":
							tc.name = value
						case "gql":
							tc.query = value
						case "data":
							tc.data = value
						}
					}
					out.bulkRejections = append(out.bulkRejections, tc)
				}
			case *ast.AssignStmt:
				if len(n.Lhs) == len(n.Rhs) {
					for i, lhs := range n.Lhs {
						if id, ok := lhs.(*ast.Ident); ok {
							bindings[id.Name] = n.Rhs[i]
						}
					}
				}
			case *ast.ValueSpec:
				for i, id := range n.Names {
					if i < len(n.Values) {
						bindings[id.Name] = n.Values[i]
					}
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					break
				}
				i, ok := dbCall[sel.Sel.Name]
				if !ok || len(n.Args) <= i+1 {
					break
				}
				calls++
				s := sample{path: path, function: name, line: position(n.Pos())}
				q, found := expressionString(n.Args[i], bindings, 0)
				if !found {
					s.missing = "dynamic operation or helper argument"
					unresolved = append(unresolved, s)
					break
				}
				if !looksLikeDocument(q) {
					break
				}
				s.query = q
				if raw, ok := expressionString(n.Args[i+1], bindings, 0); ok {
					if json.Unmarshal([]byte(raw), &s.vars) != nil {
						s.missing = "dynamic variables"
					}
				} else if id, ok := n.Args[i+1].(*ast.Ident); !ok || id.Name != "nil" {
					s.missing = "dynamic variables"
				}
				local[q] = append(local[q], s)
			}
			return true
		})
		// Compile-only tests, tables of queries and helper calls often carry the
		// operation as a literal instead of passing it straight to GraphQL.
		literals := map[string]bool{}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			lit, ok := node.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			q, err := strconv.Unquote(lit.Value)
			if err != nil || !looksLikeDocument(q) {
				return true
			}
			literals[q] = true
			if len(local[q]) == 0 {
				local[q] = []sample{{path: path, function: name, query: q, line: position(lit.Pos())}}
			}
			return true
		})
		body := string(data[fileOffset(fset, fn.Body.Pos()):fileOffset(fset, fn.Body.End())])
		for _, samples := range local {
			for _, s := range samples {
				// Accept a printed complete response only. A projected JSON fragment,
				// multiple messages or a Go assertion needs its own executable oracle.
				golden := output[name]
				if calls == 1 && len(literals) == 1 && len(samples) == 1 && strings.Contains(body, "printJSON(res.Data)") && strings.HasPrefix(golden, "{") && json.Valid([]byte(golden)) {
					s.want = json.RawMessage(golden)
				}
				out.samples = append(out.samples, s)
			}
		}
		out.samples = append(out.samples, unresolved...)
	}
	return nil
}

func fileOffset(fset *token.FileSet, pos token.Pos) int { return fset.Position(pos).Offset }

func readInventory(root string) (inventory, error) {
	var out inventory
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" || entry.Name() == "vendor" || entry.Name() == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		goTest := strings.HasSuffix(rel, "_test.go")
		if !goTest && filepath.Ext(rel) != ".gql" && filepath.Ext(rel) != ".graphql" && !strings.Contains("/"+rel, "/corpus/") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if goTest {
			return scanGo(rel, data, &out)
		}
		if looksLikeDocument(string(data)) {
			out.samples = append(out.samples, sample{path: rel, line: 1, query: string(data)})
		}
		return nil
	})
	slices.SortFunc(out.samples, func(a, b sample) int {
		if a.path != b.path {
			return strings.Compare(a.path, b.path)
		}
		if a.line != b.line {
			return a.line - b.line
		}
		return strings.Compare(a.query, b.query)
	})
	return out, err
}
