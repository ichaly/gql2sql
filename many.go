package gql2sql

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
	"github.com/jinzhu/inflection"
)

// Many connects the primary keys of two resources through a local table.
// End.Column is in the junction table; End.Field is on End.Table.
type Many struct {
	Table  string `json:"table"`
	Tenant string `json:"tenant,omitempty"`
	// Set names an opt-in mutation replacing memberships from the From end.
	Set  string `json:"set,omitempty"`
	From End    `json:"from"`
	To   End    `json:"to"`
}
type End struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	Field  string `json:"field,omitempty"`
}
type collection struct {
	pivot, target *model
	from, to      string
	set           string
}

func pivotModel(r Resource, cols []catalog.Column) *model {
	m := &model{Resource: r, columns: map[string]catalog.Column{}}
	for _, c := range cols {
		m.columns[c.Name] = c
	}
	if m.Tenant == "" && m.columns["tenant_id"].Name != "" {
		m.Tenant = "tenant_id"
	}
	return m
}

func connectMany(ctx context.Context, db *sql.DB, d catalog.Dialect, c Config, tables, pivots map[string]*model, hidden map[string]map[string]bool) error {
	configured := map[string]bool{}
	names := map[string]*model{}
	for _, m := range tables {
		names[m.Name] = m
	}

	for _, r := range c.Many {
		if catalog.Internal(r.Table) || !identifier.MatchString(r.Table) || hidden[r.Table][""] || configured[r.Table] {
			return fmt.Errorf("invalid or duplicate junction %s", r.Table)
		}
		configured[r.Table] = true
		p := tables[r.Table]
		if p == nil {
			p = pivots[r.Table]
		}
		if p == nil {
			cols, err := d.Columns(ctx, db, r.Table)
			if err != nil {
				return err
			}
			p = pivotModel(Resource{Name: resourceName(r.Table), Table: r.Table}, cols)
		}
		if r.Set != "" {
			if err := editableMany(ctx, db, d, p, r); err != nil {
				return err
			}
		}
		if err := bindMany(p, r, tables, hidden, names); err != nil {
			return err
		}
	}
	keys, hasKeys := d.(catalog.UniqueKeys)
	reader, hasRefs := d.(catalog.Relations)
	if c.Resources == nil && hasKeys && hasRefs {
		all := maps.Clone(pivots)
		maps.Copy(all, tables)
		for _, p := range all {
			if configured[p.Table] {
				continue
			}
			refs := p.foreign
			if tables[p.Table] == nil {
				var err error
				refs, err = reader.Relations(ctx, db, p.Table)
				if err != nil {
					return err
				}
			}
			if len(refs) < 2 {
				continue
			}
			unique, err := keys.UniqueKeys(ctx, db, p.Table)
			if err != nil {
				return err
			}
			if r := inferMany(p, tables, hidden[p.Table], unique, refs); r.Table != "" {
				if err := bindMany(p, r, tables, hidden, names); err != nil {
					return err
				}
			}
		}
	}
	if c.Discovery != nil {
		for _, r := range c.Discovery.Overrides {
			if tables[r.Table] != nil {
				continue
			}
			p := pivots[r.Table]
			if p == nil || names[p.Name] != p {
				return fmt.Errorf("%s: override requires a supported resource or junction", r.Table)
			}
			if r.Operations != nil || r.Writable != nil || r.Delete || r.Groups != nil || r.Sums != nil || len(r.Joins)+len(r.Relations)+len(r.References)+len(r.Loaders) > 0 {
				return fmt.Errorf("%s: junction-only overrides accept Name, Tenant and Fields", r.Table)
			}
		}
	}
	return nil
}

// Only a complete unique key with one unambiguous foreign key per end
// proves membership. Ignore self-links until the caller names both directions.
func inferMany(p *model, tables map[string]*model, hidden map[string]bool, unique [][]string, refs []catalog.Relation) Many {
	ends := map[string]End{}
	for _, ref := range refs {
		t := tables[ref.Table]
		if t == nil || t == p || t.types[t.key] == nil || (ref.Target != "" && ref.Target != t.key) {
			continue
		}
		if !p.columns[ref.Column].Required || hidden[ref.Column] || p.Fields != nil && !slices.Contains(p.Fields, ref.Column) {
			continue
		}
		if _, found := ends[ref.Column]; found {
			ends[ref.Column] = End{}
			continue
		}
		ends[ref.Column] = End{Table: t.Table, Column: ref.Column}
	}
	var chosen Many
	for _, key := range unique {
		if p.Tenant != "" {
			key = slices.DeleteFunc(key, func(col string) bool { return col == p.Tenant })
		}
		if len(key) != 2 {
			continue
		}
		a, b := ends[key[0]], ends[key[1]]
		if a.Table == "" || b.Table == "" || a.Table == b.Table {
			continue
		}
		if a.Column > b.Column {
			a, b = b, a
		}
		r := Many{Table: p.Table, From: a, To: b}
		if chosen.Table != "" && chosen != r {
			return Many{}
		}
		chosen = r
	}
	return chosen
}

func bindMany(p *model, r Many, tables map[string]*model, hidden map[string]map[string]bool, names map[string]*model) error {
	left, right := tables[r.From.Table], tables[r.To.Table]
	if left == nil || right == nil || left == p || right == p || r.From.Column == r.To.Column {
		return fmt.Errorf("%s: invalid junction endpoints", r.Table)
	}
	if r.Tenant != "" {
		if p.columns[r.Tenant].Name == "" || p.Tenant != "" && p.Tenant != r.Tenant {
			return fmt.Errorf("%s: invalid junction tenant", r.Table)
		}
		if tables[r.Table] != nil && p.Tenant != r.Tenant {
			return fmt.Errorf("%s: set Tenant on the registered resource", r.Table)
		}
		p.Tenant = r.Tenant
	}
	if p.Tenant != "" && (!identifier.MatchString(p.Tenant) || p.columns[p.Tenant].Name == "") {
		return fmt.Errorf("%s: invalid tenant column %s", p.Table, p.Tenant)
	}
	for _, end := range []End{r.From, r.To} {
		if !identifier.MatchString(end.Column) || p.columns[end.Column].Name == "" || hidden[r.Table][end.Column] || p.Tenant == end.Column || p.Fields != nil && !slices.Contains(p.Fields, end.Column) {
			return fmt.Errorf("%s: unavailable junction column %s", r.Table, end.Column)
		}
	}
	if existing := names[p.Name]; !identifier.MatchString(p.Name) || existing != nil && existing != p {
		return fmt.Errorf("ambiguous or invalid junction policy resource %q", p.Name)
	}
	names[p.Name] = p
	attach := func(src, dst *model, from, to End, set string) error {
		field := from.Field
		if field == "" {
			name := inflection.Plural(dst.Name)
			field = strings.ToLower(name[:1]) + name[1:]
		}
		ref, _ := strings.CutSuffix(field, "Key")
		if !identifier.MatchString(field) || src.types[src.key] == nil || src.columns[field].Name != "" || src.links[field].target != nil || src.Loaders[field].Load != nil || src.References[ref] != "" || src.References[field] != "" || src.many[field].target != nil {
			return fmt.Errorf("%s.%s: conflicting collection name or hidden primary key; configure Many fields", src.Name, field)
		}
		if src.many == nil {
			src.many = map[string]collection{}
		}
		src.many[field] = collection{p, dst, from.Column, to.Column, set}
		return nil
	}
	if err := attach(left, right, r.From, r.To, r.Set); err != nil {
		return err
	}
	return attach(right, left, r.To, r.From, "")
}

type page struct {
	first    int
	after    string
	hasAfter bool
}

func collectionPage(args map[string]any) page {
	p := page{first: 50}
	if n, ok := args["first"].(int); ok {
		p.first = n
	}
	if v := args["after"]; v != nil {
		p.after = fmt.Sprint(v)
		p.hasAfter = true
	}
	return p
}

type pageSelection struct {
	paging page
	fields []*ast.Field
}

func pages(info gql.ResolveInfo) []pageSelection {
	var groups []pageSelection
	positions := map[page]int{}
	for _, f := range info.FieldASTs {
		args := map[string]any{}
		for _, a := range f.Arguments {
			if v, ok := a.Value.(*ast.Variable); ok {
				args[a.Name.Value] = info.VariableValues[v.Name.Value]
			} else if a.Name.Value == "first" {
				args["first"] = gql.Int.ParseLiteral(a.Value)
			} else {
				args["after"] = gql.ID.ParseLiteral(a.Value)
			}
		}
		p := collectionPage(args)
		i, exists := positions[p]
		if !exists {
			i = len(groups)
			positions[p] = i
			groups = append(groups, pageSelection{paging: p})
		}
		groups[i].fields = append(groups[i].fields, f)
	}
	return groups
}

type children map[page][]map[string]any

func (my collection) field(name string) *gql.Field {
	return &gql.Field{Type: required(gql.NewList(required(my.target.object))), Args: gql.FieldConfigArgument{"first": {Type: gql.Int, DefaultValue: 50}, "after": arg(gql.ID)}, Resolve: func(p gql.ResolveParams) (any, error) {
		rows := p.Source.(map[string]any)["\x00"+name].(children)[collectionPage(p.Args)]
		if rows == nil {
			return []map[string]any{}, nil
		}
		return rows, nil
	}}
}
