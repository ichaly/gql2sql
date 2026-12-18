package gql2sql

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/language/ast"
)

// PageInfo describes one table selection in a successful query. Path uses
// response names (including aliases). Rows is the largest page at that path
// across all parents. An unlimited page and an explicit zero limit differ.
type PageInfo struct {
	Path                               string
	Rows, Limit                        int
	NoLimit, Aggregate, Singular, TopN bool
}

// MayBeTruncated signals a full page, not proof of another row. An explicit
// ordered top-N request is complete unless the server lowered its limit.
func (my PageInfo) MayBeTruncated() bool {
	return !my.NoLimit && !my.Singular && !my.TopN && my.Limit > 0 && my.Rows >= my.Limit
}

// QueryObserver receives optional, synchronous diagnostics after successful
// queries. Callbacks shared between requests must be concurrency-safe.
type QueryObserver struct {
	Page        func(PageInfo)
	MissingName func(NameHint)
}

type observerKey struct{}

type observedPage struct {
	PageInfo
	label *nameCheck
}
type queryReport struct {
	QueryObserver
	mapped  map[*tableSchema]*tableProjection
	columns []ResultColumn
}

func (my *readBatch) report(ctx context.Context) {
	observer := my.compiler.observer
	if observer.MissingName != nil && len(my.roots) > 1 {
		for _, root := range my.roots {
			p := root.projection
			if len(p.rows) > 0 && p.selected[p.display] != nil && p.selectedKey() != "" {
				ensureMap(&observer.mapped)[p.tableSchema] = p
			}
		}
	}
	for _, root := range my.roots {
		root.projection.page.Rows = len(root.projection.rows)
		root.projection.report(ctx, &my.compiler, "", nil)
	}
}

// WithQueryObserver scopes query diagnostics to the supplied context.
func WithQueryObserver(ctx context.Context, observer QueryObserver) context.Context {
	return context.WithValue(ctx, observerKey{}, observer)
}

func responseName(field *ast.Field) string {
	if field.Alias != nil {
		return field.Alias.Value
	}
	return field.Name.Value
}

func (my *tableProjection) report(ctx context.Context, c *tableCompiler, prefix string, parent *tableProjection) {
	page := my.page.PageInfo
	page.Path = prefix + page.Path
	if c.observer.columns != nil {
		c.observer.columns = my.resultColumns(c.observer.columns, page.Path)
	}
	if c.observer.Page != nil {
		c.observer.Page(page)
	}
	if my.page.label != nil && page.Rows > 0 {
		my.reportNames(ctx, c, page.Path, parent)
	}
	for _, slot := range my.slots {
		if slot.child != nil {
			slot.child.page.Singular = slot.child.page.Singular || !slot.list
			slot.child.report(ctx, c, page.Path+".", my)
		}
	}
}

func explicitLimit(f *ast.Field, vars map[string]any) bool {
	return slices.ContainsFunc(f.Arguments, func(a *ast.Argument) bool {
		if a.Name.Value != "limit" {
			return false
		}
		if _, ok := a.Value.(*ast.NullValue); ok {
			return false
		}
		if v, ok := a.Value.(*ast.Variable); ok {
			return vars[v.Name.Value] != nil
		}
		return true
	})
}

// NameHint suggests a public field for a selected key. Relationship is
// empty for the selected row's own key. Path uses response aliases.
type NameHint struct {
	Path, Table, Key, Name, Relationship string
}

// Display registers the physical label column during schema construction
// and returns its public field name. A missing label is never inferred.
func (my *Schema) Display(table, column string) (string, error) {
	t := my.tables[table]
	if t == nil || t.names[column] == "" || t.display != "" {
		return "", fmt.Errorf("invalid or repeated display column on %s", table)
	}
	t.display = column
	return t.names[column], nil
}

func (my *tableProjection) selectedKey() string {
	for _, key := range my.model.keys {
		if my.selected[key] != nil {
			return key
		}
	}
	return ""
}

// Only inspect predicates on this row, never another table's columns.
func filtersBy(input any, field string) bool {
	switch v := input.(type) {
	case map[string]any:
		if _, ok := v[field]; ok {
			return true
		}
		return filtersBy(v["and"], field) || filtersBy(v["or"], field) || filtersBy(v["not"], field)
	case []any:
		return slices.ContainsFunc(v, func(item any) bool { return filtersBy(item, field) })
	}
	return false
}

type nameCheck struct {
	access Access
	field  string
	lookup bool
}

func (my *tableProjection) reportNames(ctx context.Context, c *tableCompiler, path string, parent *tableProjection) {
	allowed := func(field string) bool {
		a := my.page.label.access
		a.Reads = slices.Concat(a.Reads, []string{field})
		a.Fields = slices.Concat(a.Fields, []string{field})
		_, err := c.engine.authorize(ctx, my.model, a)
		return err == nil
	}
	if my.display != "" && my.selected[my.display] == nil && !my.page.label.lookup {
		if key := my.selectedKey(); key != "" && allowed(my.display) {
			c.observer.MissingName(NameHint{Path: path, Table: my.model.PublicName, Key: my.names[key], Name: my.names[my.display]})
		}
	}
	for _, name := range my.displayLinks {
		rel := my.relations[name]
		t := rel.target
		mapped := c.observer.mapped[t]
		joined := parent != nil && parent.tableSchema == t && my.page.label.field == rel.reverse && parent.selected[t.display] != nil
		if joined || mapped != nil && mapped != my && mapped != parent {
			continue
		}
		for _, key := range rel.keys {
			if my.selected[key.parent] == nil {
				continue
			}
			if slices.ContainsFunc(my.slots, func(s querySlot) bool {
				return s.child != nil && s.child.page.label != nil && s.child.page.label.field == name && s.child.selected[t.display] != nil
			}) || !allowed(name) {
				break
			}
			if _, err := rel.joinGrant(ctx, c.engine, Access{Reads: []string{t.display}}); err == nil {
				c.observer.MissingName(NameHint{Path: path, Table: t.model.PublicName, Key: my.names[key.parent], Name: t.names[t.display], Relationship: name})
			}
			break
		}
	}
}

var columnsDirective = gql.NewDirective(gql.DirectiveConfig{
	Name: "columns", Locations: []string{gql.DirectiveLocationQuery},
	Description: "在 extensions.columns 返回已授权表查询的结果列。path、root 和 name 使用响应别名，role 为 key、reference、measure、time 或 text，type 和 aggregate 仅在适用时返回。",
})

// ResultColumn describes a projected table field, independent of returned rows.
// Type is the catalog type of the source column when available.
type ResultColumn struct {
	Path      string `json:"path"`
	Root      string `json:"root"`
	Name      string `json:"name"`
	Type      string `json:"type,omitempty"`
	Role      string `json:"role"`
	Aggregate string `json:"aggregate,omitempty"`
}

func (my *queryReport) publishColumns(result *gql.Result) {
	// The same leaf may occur in several fragments or union branches.
	slices.SortFunc(my.columns, func(a, b ResultColumn) int {
		if a.Path != b.Path {
			return strings.Compare(a.Path, b.Path)
		}
		return cmp.Or(strings.Compare(a.Role, b.Role), strings.Compare(a.Type, b.Type), strings.Compare(a.Aggregate, b.Aggregate))
	})
	ensureMap(&result.Extensions)["columns"] = slices.Compact(my.columns)
}

func (my *tableProjection) resultColumns(out []ResultColumn, path string) []ResultColumn {
	root, _, _ := strings.Cut(path, ".")
	for name, fields := range my.selected {
		col := my.resultColumn(name)
		if col.Role == "" {
			continue
		}
		col.Root = root
		for _, field := range fields {
			col.Name = responseName(field)
			col.Path = path + "." + col.Name
			out = append(out, col)
		}
	}
	return out
}

func (my *tableProjection) resultColumn(name string) ResultColumn {
	m := my.model
	if metric, ok := my.measures[name]; ok {
		return ResultColumn{Role: "measure", Aggregate: strcase.ToCamel(metric.function), Type: m.columns[metric.column].Type}
	}
	if name == "aggregate" && my.expr != nil {
		return ResultColumn{Role: "measure", Aggregate: "expression"}
	}
	if calc := my.computed[name]; calc != nil {
		if calc.Type == gql.Int || calc.Type == gql.Float || calc.Window != nil {
			return ResultColumn{Role: "measure"}
		}
		return ResultColumn{Role: "text"}
	}
	if _, key := m.reference(name); key != "" {
		return ResultColumn{Role: "reference", Type: m.columns[key].Type}
	}
	c, ok := m.columns[name]
	if !ok || my.relations[name].target != nil {
		return ResultColumn{}
	}
	col := ResultColumn{Type: c.Type, Role: "text"}
	switch {
	case slices.Contains(m.keys, name):
		col.Role = "key"
	case m.isReferenceColumn(name):
		col.Role = "reference"
	case temporalColumn(c.Type) || c.Type == "time":
		col.Role = "time"
	case numeric(c):
		col.Role = "measure"
	}
	return col
}

func (my *model) isReferenceColumn(name string) bool {
	for _, link := range my.links {
		if usesParent(link.keys, name) {
			return true
		}
	}
	return slices.ContainsFunc(my.foreign, func(fk catalog.Relation) bool { return fk.Column == name })
}
