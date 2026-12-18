package gateway

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/internal/querylimit"
	collect "github.com/99designs/gqlgen/graphql"
	"github.com/nautilus/graphql"

	"github.com/vektah/gqlparser/v2/ast"
)

type backend struct {
	schema *ast.Schema
	raw    graphql.Queryer
	links  map[string]edge
}

const joinBatch = 200

var errOversizedBatch = errors.New("joined query exceeds document budget")

type edge struct {
	many        bool
	pageFloor   int
	root        *ast.FieldDefinition
	target, key string
	to          *backend
}

// Coordinates use service.Type.field. The target filter exposes the physical
// primary key as ID; computed ID fields are never part of that filter.
func coordinate(s string) (service, resource, field string, ok bool) {
	service, rest, _ := strings.Cut(s, ".")
	resource, field, ok = strings.Cut(rest, ".")
	return service, resource, field, ok && !strings.Contains(field, ".") && field != ""
}
func (my *backend) listRoot(entity *ast.Definition, key string, many bool) *ast.FieldDefinition {
	field := entity.Fields.ForName(key)
	if field == nil || field.Type.Elem != nil || (!many && field.Type.Name() != "ID") {
		return nil
	}
	expected := "[" + entity.Name + "!]!"
	for _, root := range my.schema.Query.Fields {
		if root.Type.String() != expected || root.Arguments.ForName("limit") == nil {
			continue
		}
		where := root.Arguments.ForName("where")
		if where == nil {
			continue
		}
		filter := my.schema.Types[where.Type.Name()]
		if filter == nil {
			continue
		}
		pk := filter.Fields.ForName(key)
		if pk == nil {
			continue
		}
		comparison := my.schema.Types[pk.Type.Name()]
		if comparison == nil {
			continue
		}
		if many {
			if eq := comparison.Fields.ForName("eq"); eq != nil && eq.Type.Elem == nil && slices.Contains([]string{"Int", "String", "ID"}, eq.Type.Name()) {
				return root
			}
		} else if in := comparison.Fields.ForName("in"); in != nil && in.Type.String() == "[ID!]" {
			return root
		}
	}
	return nil
}
func connect(services map[string]*backend, relations map[string]string) error {
	for from, to := range relations {
		srcName, resource, field, ok := coordinate(from)
		coord, many := strings.CutSuffix(to, "[]")
		dstName, target, key, valid := coordinate(coord)
		src, dst := services[srcName], services[dstName]
		if !ok || !valid || src == nil || dst == nil {
			return fmt.Errorf("invalid relation %s -> %s", from, to)
		}
		parent, entity := src.schema.Types[resource], dst.schema.Types[target]
		if parent == nil || parent.Kind != ast.Object || entity == nil || entity.Kind != ast.Object {
			return fmt.Errorf("unknown resource in %s -> %s", from, to)
		}
		for _, other := range services {
			if other != src && other.schema.Types[resource] != nil || other != dst && other.schema.Types[target] != nil {
				return fmt.Errorf("ambiguous type ownership in %s -> %s", from, to)
			}
		}
		ref := parent.Fields.ForName(field + "Key")
		if parent.Fields.ForName(field) != nil || ref == nil || ref.Type.String() != "ID" {
			return fmt.Errorf("missing reference or duplicate field %s", from)
		}
		root := dst.listRoot(entity, key, many)
		if root == nil {
			return fmt.Errorf("missing batch lookup for %s", to)
		}
		relation := &ast.FieldDefinition{Name: field, Type: ast.NamedType(target, nil)}
		where := root.Arguments.ForName("where")
		if and := dst.schema.Types[where.Type.Name()].Fields.ForName("and"); and != nil && and.Type.Elem != nil && and.Type.Name() == where.Type.Name() {
			relation.Arguments = append(relation.Arguments, where)
		}
		for _, pair := range [][2]string{{"unrestricted", "Boolean"}, {"search", "String"}} {
			if arg := root.Arguments.ForName(pair[0]); arg != nil && arg.Type.Elem == nil && arg.Type.Name() == pair[1] {
				relation.Arguments = append(relation.Arguments, arg)
			}
		}
		if many {
			if relation.Arguments.ForName("where") == nil {
				return fmt.Errorf("missing and filter for %s", to)
			}
			relation.Type = root.Type
			for _, name := range []string{"limit", "offset", "after", "before", "orderBy", "distinct", "bucket", "timeZone"} {
				if arg := root.Arguments.ForName(name); arg != nil {
					relation.Arguments = append(relation.Arguments, arg)
				}
			}
		}
		parent.Fields = append(parent.Fields, relation)
		// An ordinary engine advertises a default no larger than its cap.
		// Analytics engines omit the default and always accept a full batch.
		floor := joinBatch
		if v := root.Arguments.ForName("limit").DefaultValue; v != nil {
			n, _ := strconv.Atoi(v.Raw)
			floor = min(joinBatch, max(1, n))
		}
		src.links[resource+"."+field] = edge{many, floor, root, target, key, dst}
	}
	// A delegated source resolves the full selection through its batch edges.
	// Advertise reachable target objects to the existing same-location planner.
	for _, b := range services {
		seen := map[*ast.Definition]bool{}
		var expose func(*backend, *ast.Definition) error
		expose = func(owner *backend, t *ast.Definition) error {
			if t == nil || seen[t] || t.Kind != ast.Object {
				return nil
			}
			seen[t] = true
			if current := b.schema.Types[t.Name]; current != nil && current != t {
				return fmt.Errorf("ambiguous object %s", t.Name)
			}
			b.schema.Types[t.Name] = t
			for _, f := range t.Fields {
				next := owner
				if e, ok := owner.links[t.Name+"."+f.Name]; ok {
					next = e.to
				}
				if err := expose(next, next.schema.Types[f.Type.Name()]); err != nil {
					return err
				}
			}
			return nil
		}
		for _, e := range b.links {
			if err := expose(e.to, e.to.schema.Types[e.target]); err != nil {
				return err
			}
		}
	}
	return nil
}

type join struct {
	path      []string
	edge      edge
	selection ast.SelectionSet
	args      ast.ArgumentList
}
type projection struct {
	selections int
	filters    ast.VariableDefinitionList
	fields     ast.SelectionSet
	joins      []join
	used       map[string]bool
}

func (my *backend) project(op *collect.OperationContext, parent string, set ast.SelectionSet, path []string, p *projection) (ast.SelectionSet, error) {
	if len(path) > 24 {
		return nil, errors.New("selection depth exceeds 24")
	}
	t := my.schema.Types[parent]
	if t == nil || t.Kind != ast.Object {
		return nil, fmt.Errorf("expected concrete GraphQL object %s in joined query", parent)
	}
	fields := collect.CollectFields(op, set, append(slices.Clip(t.Interfaces), parent, ""))
	result := make(ast.SelectionSet, 0, max(1, len(fields)))
	path = slices.Clip(path)
	for _, f := range fields {
		field := *f.Field
		field.Directives = nil // CollectFields evaluated skip/include.
		if e, ok := my.links[parent+"."+field.Name]; ok {
			p.joins = append(p.joins, join{append(path, field.Alias), e, f.Selections, field.Arguments})
			field.Arguments = nil
			field.Name += "Key"
			field.SelectionSet = nil
		} else if len(f.Selections) > 0 {
			def := t.Fields.ForName(field.Name)
			if def == nil {
				return nil, fmt.Errorf("unknown field %s.%s", parent, field.Name)
			}
			var err error
			field.SelectionSet, err = my.project(op, def.Type.Name(), f.Selections, append(path, field.Alias), p)
			if err != nil {
				return nil, err
			}
		}
		for _, v := range graphql.ExtractVariables(field.Arguments) {
			p.used[v] = true
		}
		p.selections++
		result = append(result, &field)
	}
	// When all selected children are skipped, preserve the object and strip the
	// temporary field before returning its value.
	if len(result) == 0 {
		result = append(result, &ast.Field{Name: "__typename", Alias: "__empty"})
		p.joins = append(p.joins, join{path: append(path, "__empty")})
	}
	return result, nil
}

type joined struct {
	*backend
	composed *ast.Schema
	service  string
}

// Inspect named fragments separately, once each. A field with the same alias
// or a matching string argument must not change ordinary delegation.
func (my joined) needs(doc *ast.QueryDocument) bool {
	var visit func(ast.SelectionSet) bool
	visit = func(set ast.SelectionSet) bool {
		for _, s := range set {
			switch n := s.(type) {
			case *ast.Field:
				if n.ObjectDefinition != nil && my.links[n.ObjectDefinition.Name+"."+n.Name].to != nil || visit(n.SelectionSet) {
					return true
				}
			case *ast.InlineFragment:
				if visit(n.SelectionSet) {
					return true
				}
			}
		}
		return false
	}
	for _, f := range doc.Fragments {
		if visit(f.SelectionSet) {
			return true
		}
	}
	return visit(doc.Operations[0].SelectionSet)
}
func (my joined) Query(ctx context.Context, in *graphql.QueryInput, out any) error {
	doc := in.QueryDocument
	var failed unavailable
	if doc == nil || len(my.links) == 0 || !my.needs(doc) {
		err := my.raw.Query(ctx, in, out)
		var ok bool
		if failed, ok = err.(unavailable); !ok || doc == nil {
			return err
		}
	}
	operation := doc.Operations.ForName(in.OperationName)
	if operation == nil {
		return errors.New("operation missing")
	}
	op := &collect.OperationContext{Doc: doc, Operation: operation, Variables: in.Variables}
	if failed.cause != nil {
		return failed.roots(op, out)
	}
	root := my.schema.Query
	if operation.Operation == ast.Mutation {
		root = my.schema.Mutation
	}
	p := projection{used: map[string]bool{}}
	var err error
	p.fields, err = my.project(op, root.Name, operation.SelectionSet, nil, &p)
	if err != nil {
		return err
	}
	data, err := my.fetch(ctx, op, p, nil)
	if failed, ok := err.(unavailable); ok {
		return failed.roots(op, out)
	}
	if err != nil {
		return err
	}
	var failures joinFailures
	if err := failures.fill(ctx, op, data, p.joins); err != nil {
		return err
	}
	*out.(*map[string]any) = data
	if failures {
		return my.report(op, data)
	}
	return nil
}
func (my *backend) fetch(ctx context.Context, op *collect.OperationContext, p projection, vars map[string]any) (map[string]any, error) {
	sub := *op.Operation
	sub.SelectionSet = p.fields
	sub.VariableDefinitions = nil
	if vars == nil {
		vars = map[string]any{}
	}
	for _, v := range op.Operation.VariableDefinitions {
		if p.used[v.Variable] {
			sub.VariableDefinitions = append(sub.VariableDefinitions, v)
			if x, ok := op.Variables[v.Variable]; ok {
				vars[v.Variable] = x
			}
		}
	}
	if len(p.filters) > 0 {
		sub.Operation = ast.Query
		sub.VariableDefinitions = append(sub.VariableDefinitions, p.filters...)
	}
	query, err := graphql.PrintQuery(&ast.QueryDocument{Operations: ast.OperationList{&sub}})
	if err != nil {
		return nil, err
	}
	if len(p.filters) > 1 && (len(query) > querylimit.Bytes || len(query) >= querylimit.Tokens && querylimit.CheckTokens(query) != nil) {
		return nil, errOversizedBatch
	}
	var data map[string]any
	if err = my.raw.Query(ctx, &graphql.QueryInput{Query: query, OperationName: sub.Name, Variables: vars}, &data); err != nil {
		return nil, err
	}
	return data, nil
}

// Only public query roots have response paths. Batch aliases stay internal.
func (my unavailable) roots(op *collect.OperationContext, out any) error {
	if op.Operation.Operation != ast.Query {
		return my
	}
	data := map[string]any{}
	var errs graphql.ErrorList
	for _, f := range collect.CollectFields(op, op.Operation.SelectionSet, nil) {
		data[f.Alias] = nil
		errs = append(errs, my.at([]any{f.Alias}))
	}
	*out.(*map[string]any) = data
	if len(errs) == 0 {
		return nil
	}
	return errs
}

type joinFailures bool

// Shared objects may occur at multiple paths. Defer nulling until every
// occurrence has been reported. A failed non-null branch bubbles up to
// the nearest nullable field or the delegated root.
func (my joined) report(op *collect.OperationContext, data map[string]any) graphql.ErrorList {
	var errs graphql.ErrorList
	var clearFields []func()
	var walk func(any, *ast.Type, ast.SelectionSet, []any) bool
	walk = func(value any, typ *ast.Type, set ast.SelectionSet, path []any) bool {
		bubble := false
		switch node := value.(type) {
		case unavailable:
			errs = append(errs, node.at(path))
			return true
		case []any:
			for i, v := range node {
				if walk(v, typ.Elem, set, append(path, i)) {
					if typ.Elem.NonNull {
						bubble = true
					} else {
						clearFields = append(clearFields, func() { node[i] = nil })
					}
				}
			}
		case map[string]any:
			parent := my.composed.Types[typ.Name()]
			for _, f := range collect.CollectFields(op, set, append(slices.Clip(parent.Interfaces), parent.Name, "")) {
				if len(f.Selections) == 0 {
					continue
				}
				field := parent.Fields.ForName(f.Name)
				if walk(node[f.Alias], field.Type, f.Selections, append(path, f.Alias)) {
					if len(path) > 0 && field.Type.NonNull {
						bubble = true
					} else {
						clearFields = append(clearFields, func() { node[f.Alias] = nil })
					}
				}
			}
		}
		return bubble
	}
	walk(data, ast.NamedType(my.composed.Query.Name, nil), op.Operation.SelectionSet, nil)
	for _, clear := range clearFields {
		clear()
	}
	return errs
}

// Adjacent projections can share a target request even when
// their parents, arguments, variables and nested selections differ.
func (my *joinFailures) fill(ctx context.Context, op *collect.OperationContext, data map[string]any, joins []join) error {
	var lists []batchJoin
	for i := range joins {
		j := &joins[i]
		if err := j.prepare(op, data, &lists); err != nil {
			return err
		}
		if len(lists) > 0 && (i+1 == len(joins) || joins[i+1].edge.to != j.edge.to) {
			if err := my.fillBatch(ctx, op, lists); err != nil {
				return err
			}
			lists = lists[:0]
		}
	}
	return nil
}
func parents(value any, path []string, visit func(map[string]any)) {
	switch v := value.(type) {
	case []any:
		for _, r := range v {
			parents(r, path, visit)
		}
	case map[string]any:
		if len(path) == 0 {
			visit(v)
		} else {
			parents(v[path[0]], path[1:], visit)
		}
	}
}
func (my *join) prepare(op *collect.OperationContext, data map[string]any, lists *[]batchJoin) error {
	field := my.path[len(my.path)-1]
	groups := map[string][]map[string]any{}
	parents(data, my.path[:len(my.path)-1], func(row map[string]any) {
		if my.edge.to == nil {
			delete(row, field)
			return
		}
		id, ok := row[field].(string)
		if ok {
			groups[id] = append(groups[id], row)
		}
		if !my.edge.many {
			row[field] = nil
		} else if !ok {
			row[field] = []any{}
		}
	})
	if len(groups) == 0 {
		return nil
	}
	b := batchJoin{edge: my.edge, field: field, groups: groups}
	b.used = make(map[string]bool)
	b.keys = slices.AppendSeq(make([]string, 0, len(groups)), maps.Keys(groups))
	slices.Sort(b.keys)
	set, err := b.to.project(op, b.target, my.selection, []string{"rows"}, &b.projection)
	if err != nil {
		return err
	}
	b.set = set
	b.args = slices.Clip(my.args)
	if arg := my.args.ForName("where"); arg != nil {
		value, err := arg.Value.Value(op.Variables)
		if err != nil {
			return err
		}
		where, ok := value.(map[string]any)
		if !ok && value != nil {
			return errors.New("invalid relation filter")
		}
		b.where = b.joinFilter(where)
		b.args = slices.DeleteFunc(slices.Clone(my.args), func(a *ast.Argument) bool { return a.Name == "where" })
	}
	for _, v := range graphql.ExtractVariables(b.args) {
		b.used[v] = true
	}
	if !b.many {
		b.alias = "joinKey"
		for slices.ContainsFunc(set, func(s ast.Selection) bool { return s.(*ast.Field).Alias == b.alias }) {
			b.alias += "_"
		}
		b.set = append(set, &ast.Field{Name: b.key, Alias: b.alias})
		b.args = append(b.args, &ast.Argument{Name: "limit", Value: &ast.Value{Kind: ast.IntValue, Raw: strconv.Itoa(joinBatch)}})
		b.selections++
	}
	*lists = append(*lists, b)
	return nil
}

type batchJoin struct {
	edge
	projection
	set    ast.SelectionSet
	args   ast.ArgumentList
	where  map[string]any
	keys   []string
	groups map[string][]map[string]any
	field  string
	alias  string
}

// Keep calendar bounds at the top level. Move a competing key into AND
// once per selection, without modifying the caller's variables.
func (my edge) joinFilter(where map[string]any) map[string]any {
	v, overlap := where[my.key]
	if !overlap {
		return where
	}
	out := maps.Clone(where)
	delete(out, my.key)
	terms := []any{map[string]any{my.key: v}}
	switch prev := out["and"].(type) {
	case []any:
		terms = append(terms, prev...)
	case nil:
	default:
		terms = append(terms, prev) // GraphQL accepts a single input object.
	}
	out["and"] = terms
	return out
}

func (my *batchJoin) filter(op string, value any) map[string]any {
	f := map[string]any{my.key: map[string]any{op: value}}
	maps.Copy(f, my.where)
	return f
}

func (my *batchJoin) addRoot(p *projection) {
	name := "joinWhere" + strconv.Itoa(len(p.fields))
	alias := name
	if !my.many && len(p.fields) == 0 {
		alias = "rows"
	}
	for p.used[name] {
		name += "_"
	}
	p.filters = append(p.filters, &ast.VariableDefinition{Variable: name, Type: my.root.Arguments.ForName("where").Type})
	args := append(slices.Clip(my.args), &ast.Argument{Name: "where", Value: &ast.Value{Kind: ast.Variable, Raw: name}})
	p.fields = append(p.fields, &ast.Field{Name: my.root.Name, Alias: alias, Arguments: args, SelectionSet: my.set})
}

func (my *batchJoin) assign(key string, value any) {
	for _, parent := range my.groups[key] {
		parent[my.field] = value
	}
}

func (my *batchJoin) roots() int {
	if my.many {
		return len(my.keys)
	}
	return 1
}

// Compact only the processed prefix, backwards so the untouched tail never moves.
func pending[T any](items []T, n int, keep func(*T) bool) []T {
	start := n
	for i := n - 1; i >= 0; i-- {
		if keep(&items[i]) {
			start--
			items[start] = items[i]
		}
	}
	return items[start:]
}

// A single-value relation uses one IN filter per page. Keep unresolved
// keys only for a potentially capped page, independently for each alias.
func (my *batchJoin) attach(rows []any) error {
	n := min(joinBatch, len(my.keys))
	for _, value := range rows {
		row, ok := value.(map[string]any)
		if !ok {
			return errors.New("invalid joined row")
		}
		id, _ := row[my.alias].(string)
		delete(row, my.alias)
		my.assign(id, row)
	}
	my.pageFloor = max(my.pageFloor, len(rows))
	if len(rows) < my.pageFloor || len(rows) == n {
		my.keys = my.keys[n:]
		return nil
	}
	rest := pending(my.keys, n, func(key *string) bool { return my.groups[*key][0][my.field] == nil })
	if len(rest) == len(my.keys) {
		return errors.New("joined page made no progress")
	}
	my.keys = rest
	return nil
}

// Plan only the pages that fit. A split must omit variables used by
// later projections. Repeated chunks of one projection reuse its roots.
func batchPlan(lists []batchJoin, width int) (projection, map[string]any, error) {
	budget := querylimit.Selections
	size, n := 0, 0
	for i := range lists {
		l := &lists[i]
		count := min(width-size, l.roots(), budget/(l.selections+1))
		if count <= 0 && i > 0 {
			break
		}
		count = max(1, count)
		size += count
		budget -= count * (l.selections + 1)
		n++
		if count < l.roots() || size == width {
			break
		}
	}
	lists = lists[:n]
	first := &lists[0]
	p := projection{used: first.used}
	if n == 1 {
		reuse := min(size, len(first.fields))
		p.fields, p.filters = first.fields[:reuse], first.filters[:reuse]
	} else {
		p.used = maps.Clone(first.used)
		for i := 1; i < n; i++ {
			maps.Copy(p.used, lists[i].used)
		}
	}
	if cap(p.fields) < size {
		p.fields = make(ast.SelectionSet, 0, size)
		p.filters = make(ast.VariableDefinitionList, 0, size)
	}
	vars := make(map[string]any, size)
	i := 0
	for k := range lists {
		l := &lists[k]
		integer := l.many && l.to.schema.Types[l.target].Fields.ForName(l.key).Type.Name() == "Int"
		for j := range min(l.roots(), size-i) {
			if i == len(p.fields) {
				l.addRoot(&p)
			}
			variable := p.filters[i].Variable
			if l.many {
				var value any = l.keys[j]
				if integer {
					num, err := strconv.ParseInt(l.keys[j], 10, 32)
					if err != nil {
						return p, nil, errors.New("invalid integer relation key")
					}
					value = int(num)
				}
				vars[variable] = l.filter("eq", value)
			} else {
				vars[variable] = l.filter("in", l.keys[:min(joinBatch, len(l.keys))])
			}
			i++
		}
	}
	if n == 1 {
		first.fields, first.filters = p.fields, p.filters
	}
	return p, vars, nil
}

func (my *joinFailures) fillBatch(ctx context.Context, op *collect.OperationContext, lists []batchJoin) error {
	width := 50
	for len(lists) > 0 {
		p, vars, err := batchPlan(lists, width)
		if err != nil {
			return err
		}
		data, err := lists[0].to.fetch(ctx, op, p, vars)
		if err == errOversizedBatch {
			width = len(p.fields) / 2
			continue
		}
		if failure, offline := err.(unavailable); offline && op.Operation.Operation == ast.Query && ctx.Err() == nil {
			*my = true
			for i := range lists {
				l := &lists[i]
				for _, id := range l.keys {
					l.assign(id, failure)
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		consumed := 0
		for len(p.fields) > 0 {
			l := &lists[consumed]
			consumed++
			count := min(len(p.fields), l.roots())
			var pages []any
			if len(l.joins) > 0 {
				pages = make([]any, count)
			}
			for i := range count {
				rows, ok := data[p.fields[i].(*ast.Field).Alias].([]any)
				if !ok {
					return errors.New("missing joined page")
				}
				if pages != nil {
					pages[i] = rows
				}
				if l.many {
					l.assign(l.keys[i], rows)
				} else if err := l.attach(rows); err != nil {
					return err
				}
			}
			if pages != nil {
				if err := my.fill(ctx, op, map[string]any{"rows": pages}, l.joins); err != nil {
					return err
				}
			}
			p.fields = p.fields[count:]
			if l.many {
				l.keys = l.keys[count:]
			}
		}
		lists = pending(lists, consumed, func(l *batchJoin) bool { return len(l.keys) > 0 })
	}
	return nil
}
