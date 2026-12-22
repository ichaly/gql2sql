package gql2sql

import (
	"context"
	"database/sql/driver"
	"errors"
	"fmt"
	"gitee.com/ichaly/gql2sql/catalog"
	"iter"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
)

// ErrResourceNotFound lets a policy report that a resource is unavailable
// to the caller. It does not change the shared introspection schema.
var ErrResourceNotFound = errors.New("resource not found")

// ErrFieldDenied excludes a candidate from cross-field search. Explicit
// selections, filters and indexed search still reject the entire operation.
var ErrFieldDenied = errors.New("access denied")

// ReadComparison scopes a standard read by a numeric inequality or a text
// pattern. Operator is a GraphQL comparison name, never a SQL fragment.
type ReadComparison struct {
	Operator string
	Value    any
	sql      string
}

// OneOf matches a text column against a trusted set in Grant.Match.
// An empty set grants no rows. Only standard read actions accept sets.
type OneOf []string

// IDSet scopes standard reads, updates and deletes to integer values.
// Empty sets match no rows. Scoped columns cannot be changed. For creation
// use a single, trusted preset instead of a set.
type IDSet []int64

// Fields returns the sorted distinct names used by this access. Policies that
// distinguish reads, filters, measures and inputs can use those slices directly.
func (my Access) Fields() []string {
	return sortedSet(slices.Concat(my.Reads, my.Filters, my.Measures, my.Inputs))
}

// PublicField resolves a physical column or a registered JSON path using the
// compiled schema. It returns an empty string for unexposed names.
func (my Access) PublicField(column string) string { return my.publicFields[column].name }

// PublicFields yields the public names in one access list, including an empty
// string for each unmapped dependency. A typed JSON member accounts for its
// storage column unless the query also requests the complete JSON document.
func (my Access) PublicFields(columns []string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for _, col := range columns {
			if len(my.jsonPaths[col]) != 0 && !slices.Contains(my.wholeJSON, col) &&
				slices.ContainsFunc(columns, func(name string) bool {
					source, _, member := strings.Cut(name, ".")
					return member && source == col
				}) {
				continue
			}
			if !yield(my.PublicField(col)) {
				return
			}
		}
	}
}

// CoversFields checks whether the union of applicable public field sets
// covers all uses in columns. Pass only grants valid for the same rows.
// Unmapped dependencies and absent grants are denied. Wildcards and implicit
// fields are host decisions, not special names in these sets.
func (my Access) CoversFields(columns []string, grants ...map[string]bool) bool {
	if !slices.ContainsFunc(grants, func(set map[string]bool) bool { return len(set) > 0 }) {
		return false
	}
	for field := range my.PublicFields(columns) {
		if field == "" || !slices.ContainsFunc(grants, func(set map[string]bool) bool { return set[field] }) {
			return false
		}
	}
	return true
}

// Batch updates authorize the union of every patch, including nested JSON members.
func (my *model) changeAccess(op string, filters []string, patch map[string]any, batch *changeSet) Access {
	var inputs []string
	if batch != nil {
		inputs = my.inputNames(batch.inputs, batch.patches...)
	} else {
		inputs = my.inputNames(sortedKeys(patch), patch)
	}
	return Access{Action: op, Inputs: inputs, Filters: filters}
}

func (my *Engine) authorize(ctx context.Context, m *model, a Access) (Grant, error) {
	if len(m.jsonPaths) != 0 {
		a.Inputs = jsonSources(a.Inputs)
	}
	if a.Custom {
		_, a.conditional = m.transitions[a.Action]
	}
	g, err := my.grant(ctx, m, a)
	if err != nil {
		return Grant{}, err
	}
	if g.Inherit && a.matchesExistingRows() && len(m.parents) > 0 {
		budget := 200
		if err = my.inherit(ctx, m, &g, []*model{m}, 1, &budget); err != nil {
			return Grant{}, err
		}
	}
	// Check before resolving any staged inputs. Item metadata uses this same grant.
	if !a.Custom && len(g.Match) > 0 && (a.Action == "create" || a.Action == "update") {
		for _, col := range a.Inputs {
			if fixedColumn(g.Match, col) {
				return Grant{}, fmt.Errorf("cannot assign scoped field %s", col)
			}
			if fixesDerived(g.Match, m.Derived[col].Columns) {
				return Grant{}, errors.New("derived column conflicts with scope")
			}
		}
	}
	return g, nil
}

func (my *Engine) grant(ctx context.Context, m *model, a Access) (Grant, error) {
	a.Resource, a.PublicName, a.publicFields = m.Name, m.PublicName, m.exposed
	if len(m.jsonPaths) != 0 {
		a.jsonPaths = m.jsonPaths
		// Reading a complete object reveals every configured member.
		for _, f := range a.Reads {
			if paths := m.jsonPaths[f]; len(paths) > 0 {
				a.wholeJSON = append(a.wholeJSON, f)
				a.Reads = slices.Concat(a.Reads, paths)
			}
		}
		a.Reads = jsonSources(a.Reads)
		a.Measures = jsonSources(a.Measures)
		a.Filters = jsonSources(a.Filters)
	}
	g, err := my.policy(ctx, a)
	switch {
	case errors.Is(err, ErrResourceNotFound):
		return Grant{}, ErrResourceNotFound
	case errors.Is(err, ErrFieldDenied):
		return Grant{}, ErrFieldDenied
	case err != nil || m.Tenant != "" && g.Tenant == "" || a.Unrestricted && !g.AllowUnboundedRead:
		return Grant{}, errors.New("access denied")
	}
	if a.Action == "create" {
		for _, f := range m.Presets {
			if g.Match[f] == nil {
				return Grant{}, errors.New("missing insert preset")
			}
		}
	}
	g.Match, err = a.normalizeMatch(ctx, my, m, g.Tenant, g.Match)
	if err != nil {
		return Grant{}, err
	}
	if g.MatchAny != nil {
		if !a.matchesExistingRows() || len(g.MatchAny) > 200 {
			return Grant{}, errors.New("invalid scope alternatives")
		}
		branches := make([]map[string]any, len(g.MatchAny))
		for i, branch := range g.MatchAny {
			if len(branch) == 0 {
				return Grant{}, errors.New("empty scope alternative")
			}
			branches[i], err = a.normalizeMatch(ctx, my, m, g.Tenant, branch)
			if err != nil {
				return Grant{}, err
			}
		}
		ensureMap(&g.Match)[alternativesKey] = branches
		g.MatchAny = nil
	}
	if h := m.guard; h != nil {
		if !a.Custom && (a.Action == "create" || a.Action == "update" || a.Action == "delete" || a.Action == "restore" || a.Action == "purge") && fixesDerived(g.Match, h.Managed) {
			return Grant{}, errors.New("managed column conflicts with scope")
		}
		if col := h.Hidden; col != "" {
			if g.Match[col] != nil {
				return Grant{}, errors.New("invalid visibility scope")
			}
			var match any
			if !a.Custom && (a.Action == "restore" || a.Action == "purge") {
				match = notNull{}
			}
			ensureMap(&g.Match)[col] = match
		}
	}
	if m.Tenant != "" {
		ensureMap(&g.Match)[m.Tenant] = g.Tenant
	}
	// External session settings can affect visibility beyond SQL and arguments.
	if g.Partition != "" {
		if scope := executionFrom(ctx); scope != nil && scope.position != nil && scope.batch.rebind != nil {
			scope.batch.compiler.unsafeCache = true
		}
	}
	if my.results != nil {
		if plan, ok := ctx.Value(resultKey{}).(*resultPlan); ok {
			plan.add(m, g)
		}
	}
	return g, nil
}

// Like parentScopeKey this cannot collide with a validated column. Store
// the normalized branches once for SQL, inherited scopes, cursors and caches.
const alternativesKey = "|"

func (my Access) normalizeMatch(ctx context.Context, e *Engine, m *model, tenant string, match map[string]any) (map[string]any, error) {
	match = maps.Clone(match)
	for col, value := range match {
		if !identifier.MatchString(col) || m.columns[col].Name == "" || col == m.Tenant {
			return nil, errors.New("invalid access scope")
		}
		switch set := value.(type) {
		case MemberOf:
			if !my.standardRead() || col != m.key {
				return nil, errors.New("membership requires a primary key read")
			}
			scope, err := set.scope(ctx, e, m, tenant)
			if err != nil {
				return nil, err
			}
			match[col] = scope
		case IDSet:
			if !my.matchesExistingRows() || len(set) > 200 || catalog.KeyType(m.columns[col].Type) != "int" {
				return nil, errors.New("invalid integer scope")
			}
			match[col] = sortedSet(append(IDSet{}, set...))
		case OneOf:
			if !my.readSet(m.columns[col].Type, "text", len(set)) {
				return nil, errors.New("invalid read set")
			}
			match[col] = sortedSet(append(OneOf{}, set...))
		case ReadComparison:
			if !my.standardRead() {
				return nil, errors.New("invalid read comparison")
			}
			column := m.columns[col]
			ops := inequalityOps
			switch value := set.Value.(type) {
			case string:
				if catalog.KeyType(column.Type) != "text" {
					return nil, errors.New("invalid text scope")
				}
				ops = patternOps
			case int, int64, float64:
				if n, ok := value.(float64); !numeric(column) || ok && (math.IsNaN(n) || math.IsInf(n, 0)) {
					return nil, errors.New("invalid numeric scope")
				}
			default:
				return nil, errors.New("invalid comparison value")
			}
			i := slices.IndexFunc(ops, func(op comparison) bool { return op.name == set.Operator })
			if i < 0 {
				return nil, errors.New("invalid comparison operator")
			}
			set.sql = ops[i].sql
			match[col] = set
		case ReadRanges:
			if !my.readSet(m.columns[col].Type, "int", len(set)) {
				return nil, errors.New("invalid read ranges")
			}
			var err error
			match[col], err = set.normalize(m, my)
			if err != nil {
				return nil, err
			}
		case nil, driver.Valuer:
			// Leave custom scalars to database/sql without invoking Value twice.
		default:
			// Collections require a typed scope above. Byte slices are SQL scalars.
			typ := reflect.TypeOf(value)
			for typ.Kind() == reflect.Pointer {
				typ = typ.Elem()
			}
			if k := typ.Kind(); k == reflect.Map || k == reflect.Array || k == reflect.Slice && typ.Elem().Kind() != reflect.Uint8 {
				return nil, errors.New("invalid access scope")
			}
		}
	}

	return match, nil
}

func (my Access) matchesExistingRows() bool {
	return my.conditional || my.standardRead() || !my.Custom && (my.Action == "update" || my.Action == "delete" || my.Action == "restore" || my.Action == "purge")
}

func fixesDerived(scope map[string]any, columns []string) bool {
	return slices.ContainsFunc(columns, func(column string) bool { return fixedColumn(scope, column) })
}

func fixedColumn(scope map[string]any, name string) bool {
	if _, ok := scope[name]; ok {
		return true
	}
	branches, _ := scope[alternativesKey].([]map[string]any)
	for _, branch := range branches {
		if _, ok := branch[name]; ok {
			return true
		}
	}
	parents, _ := scope[parentScopeKey].([]parentScope)
	for _, parent := range parents {
		for _, link := range parent.Links {
			if usesParent(link.keys, name) {
				return true
			}
		}
	}
	return false
}

func (my Access) standardRead() bool {
	return !my.Custom && (my.Action == "list" || my.Action == "get" || my.Action == "stats" || my.Action == "count")
}

func (my Access) readSet(column, kind string, n int) bool {
	return my.standardRead() && n <= 200 && catalog.KeyType(column) == kind
}

type notNull struct{}

func (my *statement) restrict(match map[string]any) {
	my.conditions = my.appendScope(my.conditions, "", match)
}

func (my *statement) appendScope(out []string, prefix string, match map[string]any) []string {
	for _, f := range sortedKeys(match) {
		if f == alternativesKey {
			branches := match[f].([]map[string]any)
			if len(branches) == 0 {
				out = append(out, "1=0")
				continue
			}
			terms := make([]string, len(branches))
			for i, branch := range branches {
				terms[i] = strings.Join(my.appendScope(nil, prefix, branch), " AND ")
			}
			out = append(out, "("+strings.Join(terms, " OR ")+")")
			continue
		}
		if f == parentScopeKey {
			my.related = true
			for _, parent := range match[f].([]parentScope) {
				out = append(out, parent.predicate(my, prefix))
			}
			continue
		}
		col := prefix + my.dialect.Quote(f)
		switch values := match[f].(type) {
		case memberScope:
			my.related = true
			out = append(out, values.predicate(my, col))
		case ReadComparison:
			if values.sql == "LIKE" {
				out = append(out, my.textMatch(col, values.Operator, values.Value.(string)))
			} else {
				out = append(out, col+" "+values.sql+" "+my.bind(values.Value))
			}
		case ReadRanges:
			out = append(out, values.predicate(my, col))
		case IDSet:
			out = append(out, my.inList(col, values))
		case OneOf:
			out = append(out, my.inList(col, values))
		case notNull:
			out = append(out, col+" IS NOT NULL")
		case nil:
			out = append(out, col+" IS NULL")
		default:
			out = append(out, col+"="+my.bind(values))
		}
	}
	return out
}

func jsonSources(fields []string) []string {
	for _, f := range fields {
		if source, _, ok := strings.Cut(f, "."); ok && !slices.Contains(fields, source) {
			fields = append(slices.Clone(fields), source)
		}
	}
	return fields
}
