package gql2sql

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
)

// A projection describes how to attach each SQL-produced JSON value to the
// GraphQL source. Distinct pages of the same collection have separate slots.
type projection struct {
	model    *model
	selected map[string][]*ast.Field
	dates    catalog.JSONDates
	columns  []string
	edges    []nestedEdge
}
type nestedEdge struct {
	field, slot string
	page        *page
	child       projection
}

type nestedQuery struct {
	engine *Engine
	sql    catalog.NestedSQL
	stmt   *statement
	probe  string
}

func (my *Engine) readNested(p gql.ResolveParams, m *model, run execution, s *statement, root, order string, columns []string, selected map[string][]*ast.Field) (any, error) {
	d, ok := my.dialect.(catalog.NestedSQL)
	if !ok {
		return nil, errors.New("dialect does not support nested projections")
	}
	compiler := nestedQuery{engine: my, sql: d, stmt: s}
	tree := projection{model: m, selected: selected}
	fields, err := compiler.edges(p, &tree, "_root", 1)
	if err != nil {
		return nil, err
	}
	// The CTE places all root placeholders before the child projections on
	// positional-parameter dialects. Repeat the root ordering outside the CTE.
	query := "WITH _root AS (" + root + ") SELECT _root.*"
	for i, expr := range fields {
		query += "," + expr + " AS _r" + strconv.Itoa(i)
		columns = append(columns, tree.edges[i].slot)
	}
	var probe any
	var extra []any
	if compiler.probe != "" {
		query += "," + compiler.probe
		extra = append(extra, &probe)
	}
	query += " FROM _root ORDER BY " + order
	// A root revision cannot cover changes to joined targets or pivot tables.
	rows, err := readRows(p.Context, run.runner, query, s.args, columns, extra...)
	if err != nil {
		return nil, my.failed(p.Context, err)
	}
	for _, r := range rows {
		for _, e := range tree.edges {
			if raw, ok := r[e.slot].(string); ok {
				dec := json.NewDecoder(strings.NewReader(raw))
				dec.UseNumber()
				var value any
				if err := dec.Decode(&value); err != nil {
					return nil, my.failed(p.Context, err)
				}
				r[e.slot] = value
			}
		}
	}
	return rows, tree.complete(my, p, run, rows, probe)
}

func (my *nestedQuery) edges(p gql.ResolveParams, node *projection, parent string, depth int) ([]string, error) {
	var expressions []string
	for _, field := range slices.Sorted(maps.Keys(node.selected)) {
		l, object := node.model.links[field]
		c, many := node.model.many[field]
		if !object && !many {
			continue
		}
		p.Info.FieldASTs = node.selected[field]
		groups := []pageSelection{{fields: p.Info.FieldASTs}}
		var pivot Grant
		if many {
			keys := []string{c.from, c.to}
			var err error
			pivot, err = my.engine.authorize(p.Context, c.pivot, Access{Action: "list", Fields: keys, Reads: keys, Filters: []string{c.from}})
			if err != nil {
				return nil, err
			}
			groups = pages(p.Info)
		}
		for _, group := range groups {
			paging := group.paging
			p.Info.FieldASTs = group.fields
			target := l.target
			edge := nestedEdge{field: field, slot: "\x00r" + strconv.Itoa(len(node.edges))}
			if many {
				if paging.first < 0 || paging.first > 200 {
					return nil, errors.New("first must be between 0 and 200")
				}
				target = c.target
				edge.page = &paging
			}
			edge.child = projection{model: target, selected: selectedFields(p.Info)}
			alias := "_t" + strconv.Itoa(depth)
			row, grant, err := my.row(p, &edge.child, alias, depth, many)
			if err != nil {
				return nil, err
			}
			q := my.stmt.dialect.Quote
			key := alias + "." + q(target.key)
			from := " FROM " + q(target.Table) + " " + alias
			var expr string
			if many {
				expr = my.collection(row, key, from, parent+"."+q(node.model.key), c, pivot, grant, paging)
			} else {
				my.stmt.conditions = []string{key + "=" + parent + "." + q(l.column)}
				my.stmt.restrict(grant.Match)
				expr = "(SELECT " + row + from + my.stmt.where() + ")"
			}
			node.edges = append(node.edges, edge)
			expressions = append(expressions, expr)
		}
	}
	return expressions, nil
}

// Compile the immediate scalar projection, then recurse into local relations.
// Bind nested SELECT expressions before their enclosing WHERE predicates.
func (my *nestedQuery) row(p gql.ResolveParams, node *projection, alias string, depth int, many bool) (string, Grant, error) {
	target := node.model
	node.dates, _ = my.sql.(catalog.JSONDates)
	cols, reads := target.project(node.selected)
	slices.Sort(reads)
	reads = slices.Compact(reads)
	access := Access{Action: "list", Fields: reads, Reads: reads}
	if many {
		access.Filters = []string{target.key}
		access.Fields = append(slices.Clip(reads), target.key)
	}
	grant, err := my.engine.authorize(p.Context, target, access)
	if err != nil {
		return "", Grant{}, err
	}
	cols[target.key] = true

	q := my.stmt.dialect.Quote
	node.columns = slices.Sorted(maps.Keys(cols))
	values := make([]string, 0, len(cols))
	for _, col := range node.columns {
		if my.probe == "" && node.dates != nil {
			kind := target.columns[col]
			switch kind.Type {
			case "date", "timestamp", "datetime", "timestamptz":
				my.probe = node.dates.DateProbe(target.Table, kind)
			}
		}
		values = append(values, my.sql.JSONScalar(target.columns[col], alias+"."+q(col)))
	}
	nested, err := my.edges(p, node, alias, depth+1)
	if err != nil {
		return "", Grant{}, err
	}
	for _, expr := range nested {
		values = append(values, my.sql.JSONValue(expr))
	}
	return my.sql.JSONRow(values), grant, nil
}

func (my *nestedQuery) collection(row, key, from, parentKey string, c collection, pivot, grant Grant, paging page) string {
	s := my.stmt
	q := s.dialect.Quote
	// Membership is a semijoin: duplicate pivot rows never duplicate a target.
	s.conditions = []string{parentKey + "=_b." + q(c.from)}
	s.restrict(pivot.Match)
	bridge := "SELECT _b." + q(c.to) + " FROM " + q(c.pivot.Table) + " _b" + s.where()
	s.conditions = []string{key + " IN (" + bridge + ")"}
	if paging.hasAfter {
		s.match(c.target.key, ">", paging.after)
	}
	s.restrict(grant.Match)
	return my.sql.JSONList("SELECT " + row + " AS _value," + key + " AS _key" + from + s.where() + " ORDER BY " + key + " LIMIT " + s.bind(paging.first))
}

func (my *projection) complete(engine *Engine, p gql.ResolveParams, run execution, rows []map[string]any, probe any) error {
	if len(rows) == 0 {
		return nil
	}
	for _, edge := range my.edges {
		var targets []map[string]any
		for _, r := range rows {
			value := r[edge.slot]
			delete(r, edge.slot)
			if edge.page == nil {
				if value != nil {
					child, err := edge.child.unpack(value, probe)
					if err != nil {
						return engine.failed(p.Context, err)
					}
					r[edge.field] = child
					targets = append(targets, child)
				}
				continue
			}
			key := "\x00" + edge.field
			group, ok := r[key].(children)
			if !ok {
				group = children{}
				r[key] = group
			}
			items, ok := value.([]any)
			if !ok {
				return engine.failed(p.Context, fmt.Errorf("invalid collection %s", edge.field))
			}
			list := make([]map[string]any, 0, len(items))
			for _, item := range items {
				child, err := edge.child.unpack(item, probe)
				if err != nil {
					return engine.failed(p.Context, err)
				}
				list = append(list, child)
			}
			group[*edge.page] = list
			targets = append(targets, list...)
		}
		if err := edge.child.complete(engine, p, run, targets, probe); err != nil {
			return err
		}
	}
	return engine.loadFields(p, my.model, run, rows, my.selected)
}

// Positional JSON rows keep user column names out of SQL string literals and
// avoid collisions between physical columns and generated relation slots.
func (my *projection) unpack(value, probe any) (map[string]any, error) {
	values, ok := value.([]any)
	if !ok || len(values) != len(my.columns)+len(my.edges) {
		return nil, errors.New("invalid nested row")
	}
	row := make(map[string]any, len(values))
	for i, f := range my.columns {
		v := values[i]
		if my.dates != nil {
			v = my.dates.DecodeDate(my.model.columns[f].Type, v, probe)
		}
		if n, ok := v.(json.Number); ok {
			if my.model.types[f] == gql.Boolean {
				v = n.String() != "0"
			} else {
				v = n.String()
			}
		}
		row[f] = v
	}
	for i, e := range my.edges {
		row[e.slot] = values[len(my.columns)+i]
	}
	return row, nil
}
