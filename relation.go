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
	if !my.discovered && len(my.Relations) == 0 && len(my.Joins) == 0 {
		return nil
	}
	my.links = map[string]link{}
	add := func(field, column string, target *model) error {
		refName, refKey := strings.CutSuffix(field, "Key")
		if target == nil || my.columns[column].Name == "" {
			return fmt.Errorf("%s.%s: unknown join column or target table", my.Name, field)
		}
		if my.discovered && (my.types[column] == nil || target.types[target.key] == nil) {
			return fmt.Errorf("%s.%s: join key is excluded", my.Name, field)
		}
		occupied := my.columns[field].Name != "" || my.Loaders[field].Load != nil || my.links[field].target != nil ||
			my.References[field] != "" || refKey && my.References[refName] != ""
		if occupied || !identifier.MatchString(field) {
			return fmt.Errorf("%s.%s: invalid or conflicting relation name", my.Name, field)
		}
		my.links[field] = link{column, target}
		return nil
	}
	for field, j := range my.Joins {
		if err := add(field, j.Column, tables[j.Table]); err != nil {
			return err
		}
	}
	if !my.discovered && len(my.Relations) == 0 {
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
	my.foreign = refs
	handled := map[string]bool{}
	for _, ref := range refs {
		target := tables[ref.Table]
		if target == nil || ref.Target != "" && ref.Target != target.key {
			continue
		}
		named := false
		for field, col := range my.Relations {
			if col != ref.Column {
				continue
			}
			if err := add(field, col, target); err != nil {
				return err
			}
			handled[field] = true
			named = true
		}
		if !my.discovered || named || my.types[ref.Column] == nil || target.types[target.key] == nil {
			continue
		}
		field, ok := strings.CutSuffix(ref.Column, "_id")
		if !ok || field == "" {
			field = ref.Column + "Ref"
		}
		if my.Joins[field].Column != "" || my.References[field] != "" {
			continue
		}
		if err := add(field, ref.Column, target); err != nil {
			return err
		}
	}
	for field := range my.Relations {
		if !handled[field] {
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
	for f, l := range my.many {
		out[f] = l.field(f)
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
		case my.many[f].target != nil:
			cols[my.key] = true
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
