package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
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
