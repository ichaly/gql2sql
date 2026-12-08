package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/graphql-go/graphql"
	"github.com/graphql-go/graphql/language/ast"
)

type link struct {
	column string
	target *model
}

func (my *model) link(ctx context.Context, db *sql.DB, d catalog.Dialect, tables map[string]*model) error {
	if len(my.Relations) == 0 {
		return nil
	}
	reader, ok := d.(catalog.Relations)
	if !ok {
		return errors.New("dialect cannot read relations")
	}
	refs, err := reader.Relations(ctx, db, my.Table)
	if err != nil {
		return err
	}
	my.links = map[string]link{}
	for field, column := range my.Relations {
		if !identifier.MatchString(field) || !identifier.MatchString(column) || my.columns[field].Name != "" || my.Loaders[field].Load != nil {
			return fmt.Errorf("invalid relation %s.%s", my.Name, field)
		}
		for _, ref := range refs {
			if ref.Column != column {
				continue
			}
			target := tables[ref.Table]
			if target == nil || ref.Target != "" && target.key != ref.Target || my.links[field].target != nil {
				return fmt.Errorf("ambiguous or unsupported relation %s.%s", my.Name, field)
			}
			my.links[field] = link{column, target}
		}
		if my.links[field].target == nil {
			return fmt.Errorf("missing foreign key for %s.%s", my.Name, field)
		}
	}
	return nil
}
func (my *model) output() gql.Fields {
	out := gql.Fields{}
	for _, f := range my.Fields {
		var t gql.Output = my.types[f]
		if my.columns[f].Required {
			t = required(t)
		}
		out[f] = &gql.Field{Type: t}
	}
	for name, column := range my.References {
		out[name+"Key"] = &gql.Field{Type: gql.ID, Resolve: func(p gql.ResolveParams) (any, error) {
			return p.Source.(map[string]any)[column], nil
		}}
	}
	for f, l := range my.Loaders {
		t := l.Type
		if t == nil {
			t = gql.String
		}
		out[f] = &gql.Field{Type: t}
	}
	for f, l := range my.links {
		out[f] = &gql.Field{Type: l.target.object}
	}
	return out
}
func (my *model) project(selected map[string][]*ast.Field) (map[string]bool, []string) {
	cols := map[string]bool{}
	var access []string
	for f := range selected {
		name, ref := strings.CutSuffix(f, "Key")
		switch {
		case my.types[f] != nil:
			cols[f] = true
		case ref && my.References[name] != "":
			column := my.References[name]
			cols[column] = true
			access = append(access, name, column)
		case my.links[f].target != nil:
			cols[my.links[f].column] = true
		case my.Loaders[f].Load != nil:
			k := my.Loaders[f].Key
			cols[k] = true
			access = append(access, k)
		default:
			continue
		}
		access = append(access, f)
	}
	return cols, access
}

// A page of parents causes one parameterized IN query per relation projection.
func (my *Engine) join(p gql.ResolveParams, run execution, rows []map[string]any, field string, l link) error {
	target := l.target
	selected := selectedFields(p.Info)
	cols, fields := target.project(selected)
	cols[target.key] = true
	slices.Sort(fields)
	fields = slices.Compact(fields)
	grant, err := my.authorize(p.Context, target, Access{Action: "list", Fields: fields, Reads: fields})
	if err != nil {
		return errors.New("access denied")
	}
	keys := map[string]bool{}
	for _, row := range rows {
		if value := row[l.column]; value != nil {
			keys[fmt.Sprint(value)] = true
		}
	}
	if len(keys) == 0 {
		return nil
	}
	stmt := statement{dialect: my.dialect}
	matchIDs(&stmt, target.key, slices.Sorted(maps.Keys(keys)))
	p.Args = map[string]any{"first": len(keys)}
	loaded, err := my.read(p, target, run, &stmt, "list", grant, nil, cols, selected)
	if err != nil {
		return err
	}
	index := map[string]map[string]any{}
	for _, record := range loaded.([]map[string]any) {
		index[fmt.Sprint(record[target.key])] = record
	}
	for _, row := range rows {
		if v := row[l.column]; v != nil {
			if record, ok := index[fmt.Sprint(v)]; ok {
				row[field] = record
			}
		}
	}
	return nil
}
