package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
)

type joinKey struct{ parent, child string }

func usesParent(keys []joinKey, name string) bool {
	return slices.ContainsFunc(keys, func(k joinKey) bool { return k.parent == name })
}

type link struct {
	keys   []joinKey
	target *model
}

func (my *model) link(ctx context.Context, db *sql.DB, d catalog.ColumnReader, tables map[string]*model, discovery *Discovery) error {
	if !my.discovered && len(my.Relations) == 0 && len(my.Joins) == 0 {
		return nil
	}
	my.links = map[string]link{}
	add := func(field string, target *model, keys ...joinKey) error {
		refName, refKey := strings.CutSuffix(field, "Key")
		for _, key := range keys {
			if target == nil || target.columns[key.child].Name == "" || my.columns[key.parent].Name == "" {
				return fmt.Errorf("%s.%s: unknown join column or target table", my.Name, field)
			}
			if my.discovered && (my.types[key.parent] == nil || target.types[key.child] == nil) {
				return fmt.Errorf("%s.%s: join key is excluded", my.Name, field)
			}
		}

		occupied := my.columns[field].Name != "" || my.Loaders[field].Load != nil || my.links[field].target != nil ||
			my.References[field] != "" || refKey && my.References[refName] != ""
		if occupied || !identifier.MatchString(field) {
			return fmt.Errorf("%s.%s: invalid or conflicting relation name", my.Name, field)
		}
		// A scalar foreign key to an ID uses the same input type, even inside a composite primary key.
		if len(keys) == 1 && keys[0].child == target.key && my.types[keys[0].parent] != nil {
			my.types[keys[0].parent] = gql.ID
		}
		my.links[field] = link{keys, target}
		return nil
	}
	for field, j := range my.Joins {
		target := tables[j.Table]
		if target == nil || target.key == "" {
			return fmt.Errorf("%s.%s: join requires a single primary key", my.Name, field)
		}
		if err := add(field, target, joinKey{j.Column, target.key}); err != nil {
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
	refs, groups, err := reader.Relations(ctx, db, my.Table)
	if err != nil {
		return err
	}
	my.foreign = refs
	counts := map[string]int{}
	for _, ref := range refs {
		counts[ref.Table]++
	}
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
			if err := add(field, target, joinKey{col, target.key}); err != nil {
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
		if discovery != nil && discovery.TableRelationNames && counts[ref.Table] == 1 && my.columns[ref.Table].Name == "" && ref.Table != my.Table {
			field = target.PublicName
		}
		if my.Joins[field].Column != "" || my.References[field] != "" {
			continue
		}
		if err := add(field, target, joinKey{ref.Column, target.key}); err != nil {
			return err
		}
	}
	if discovery != nil && discovery.CompositeReads {
		for _, refs := range groups {
			if len(refs) > 0 {
				counts[refs[0].Table]++
			}
		}
		for _, refs := range groups {
			if len(refs) < 2 {
				return fmt.Errorf("%s: incomplete composite foreign key", my.Table)
			}
			target := tables[refs[0].Table]
			if target == nil {
				continue
			}
			keys := make([]joinKey, 0, len(refs))
			for _, ref := range refs {
				if my.types[ref.Column] == nil || target.types[ref.Target] == nil {
					break
				}
				keys = append(keys, joinKey{ref.Column, ref.Target})
			}
			if len(keys) != len(refs) {
				continue
			}
			field := target.PublicName
			if counts[target.Table] > 1 || my.columns[field].Name != "" || my.links[field].target != nil {
				parts := mapSlice(keys, func(key joinKey) string { return key.parent })
				field += "_by_" + strings.Join(parts, "_")
			}
			if err := add(field, target, keys...); err != nil {
				return err
			}
		}
	}
	for field := range my.Relations {
		if !handled[field] {
			return fmt.Errorf("missing foreign key for %s.%s", my.Name, field)
		}
	}
	return nil
}
