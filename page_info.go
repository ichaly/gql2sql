package gql2sql

import (
	"context"
	"slices"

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
				if observer.mapped == nil {
					observer.mapped = make(map[*tableSchema]*tableProjection)
				}
				observer.mapped[p.tableSchema] = p
			}
		}
	}
	for _, root := range my.roots {
		root.projection.page.Rows = len(root.projection.rows)
		root.projection.report(ctx, my.compiler, "", nil)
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
