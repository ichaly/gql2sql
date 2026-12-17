// Package admin exposes versioned configuration through GraphQL.
package admin

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type directory struct {
	db      *sql.DB
	dialect catalog.Dialect
	base    engine.Config
}

type tableInfo struct {
	Columns     []catalog.Column
	ForeignKeys []catalog.Relation
	UniqueKeys  [][]string
}

type catalogSearch string

func searchTerm(args map[string]any) catalogSearch {
	text, _ := args["search"].(string)
	return catalogSearch(strings.ToLower(strings.TrimSpace(text)))
}

func (my catalogSearch) score(name string) int {
	if my == "" {
		return 0
	}
	name = strings.ToLower(name)
	switch strings.Index(name, string(my)) {
	case -1:
		return 0
	case 0:
		if len(name) == len(my) {
			return 3
		}
		return 2
	default:
		return 1
	}
}

func (my *directory) catalogNames(ctx context.Context, args map[string]any) ([]string, error) {
	offset, _ := args["offset"].(int)
	limit, bounded := args["limit"].(int)
	if offset < 0 || bounded && limit < 1 {
		return nil, errors.New("invalid catalog pagination")
	}
	names, err := my.base.CatalogTables(ctx, my.db, my.dialect)
	if err != nil {
		return nil, err
	}
	names = slices.DeleteFunc(names, catalog.Internal)
	if args == nil {
		return names, nil
	}
	if term := searchTerm(args); term != "" {
		// Group matches before paging. Fetch column and constraint metadata only for the page.
		var groups [3][]string
		for _, name := range names {
			if score := term.score(name); score != 0 {
				groups[3-score] = append(groups[3-score], name)
			}
		}
		names = names[:0]
		for _, group := range groups {
			slices.Sort(group)
			names = append(names, group...)
		}
	} else {
		slices.Sort(names)
	}
	if offset >= len(names) {
		return nil, nil
	}
	names = names[offset:]
	if bounded {
		names = names[:min(limit, len(names))]
	}
	return names, nil
}

func (my *directory) tables(ctx context.Context, tables []string, selected func(string) bool) (map[string]tableInfo, error) {
	metadata, err := my.base.Catalog.Reader(my.db, my.dialect)
	if err != nil {
		return nil, err
	}
	var unique catalog.KeySets
	if keys, ok := metadata.(catalog.UniqueKeys); ok && selected("uniqueKeys") {
		unique, err = keys.UniqueKeys(ctx, my.db, tables)
		if err != nil {
			return nil, err
		}
	}
	result := map[string]tableInfo{}
	for _, table := range tables {
		info := tableInfo{UniqueKeys: unique.Columns(table)}
		if selected("columns") || selected("lockedFields") {
			info.Columns, err = metadata.Columns(ctx, my.db, table)
			if err != nil {
				return nil, err
			}
		}
		if refs, ok := metadata.(catalog.Relations); ok && selected("foreignKeys") {
			info.ForeignKeys, _, err = refs.Relations(ctx, my.db, table)
			if err != nil {
				return nil, err
			}
		}
		result[table] = info
	}
	return result, nil
}
