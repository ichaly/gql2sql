package console

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"strconv"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
)

type directory struct {
	rules     map[string]*engine.Resource
	term      catalogSearch
	estimates map[string]int64
	db        *sql.DB
	dialect   catalog.Dialect
	base      engine.Config
	loaders   map[string]map[string]engine.Loader
}

type columnInfo struct {
	Name, Type, Comment                   string
	Required, Default, Primary, Generated bool
}

type tableInfo struct {
	Name, Comment          string
	ViewKey, EstimatedRows any
	Score                  int
	Locked                 bool
	LockedFields, Loaders  []string
	Columns                []columnInfo
	ForeignKeys            []catalog.Relation
	UniqueKeys             [][]string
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
	my.term = searchTerm(args)
	if term := my.term; term != "" {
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

func (my *Workspace) catalog(ctx context.Context, args map[string]any, selected func(string) bool) (any, error) {
	dir := directory{db: my.store.db, dialect: my.store.d, base: my.options.Base, loaders: my.options.Registry.Loaders, rules: my.rules}
	dir.base.Catalog = my.live.Load().catalog
	names, err := dir.catalogNames(ctx, args)
	if err != nil {
		return nil, err
	}
	if args != nil && len(names) == 0 {
		return []tableInfo{}, nil
	}
	metadata, err := dir.base.Catalog.Reader(dir.db, dir.dialect)
	if err != nil {
		return nil, err
	}
	if reader, ok := metadata.(catalog.Estimates); ok && (selected("estimatedRows") || selected("estimatedTables")) {
		dir.estimates, err = reader.RowEstimates(ctx, dir.db)
		if err != nil {
			return nil, err
		}
	}
	if args == nil {
		count := 0
		for _, table := range names {
			if _, ok := dir.estimates[table]; ok {
				count++
			}
		}
		return map[string]any{"module": my.options.Module, "tableCount": len(names), "estimatedTables": count}, nil
	}
	return dir.tables(ctx, metadata, names, selected)
}

func (my *directory) tables(ctx context.Context, metadata catalog.ColumnReader, tables []string, selected func(string) bool) ([]tableInfo, error) {
	var err error
	var unique catalog.KeySets
	if keys, ok := metadata.(catalog.UniqueKeys); ok && selected("uniqueKeys") {
		unique, err = keys.UniqueKeys(ctx, my.db, tables)
		if err != nil {
			return nil, err
		}
	}
	columns, locked := selected("columns"), selected("lockedFields")
	var comments catalog.Comments
	if reader, ok := metadata.(catalog.CommentReader); ok && (selected("comment") || columns) {
		comments, err = reader.Comments(ctx, my.db)
		if err != nil {
			return nil, err
		}
	}
	var exclude []string
	if d := my.base.Discovery; d != nil {
		exclude = d.Exclude
	}
	var refs catalog.RelationSets
	if reader, ok := metadata.(catalog.Relations); ok && selected("foreignKeys") {
		refs, err = reader.Relations(ctx, my.db, tables)
		if err != nil {
			return nil, err
		}
	}
	var fields catalog.ColumnSets
	if columns || locked {
		fields, err = metadata.Columns(ctx, my.db, tables)
		if err != nil {
			return nil, err
		}
	}
	loaders := selected("loaders")
	result := make([]tableInfo, len(tables))
	for i, table := range tables {
		info := &result[i]
		info.Name, info.Comment, info.UniqueKeys = table, comments[table][""], unique.Columns(table)
		info.Score = my.term.score(table)
		if n, ok := my.estimates[table]; ok {
			info.EstimatedRows = strconv.FormatInt(n, 10)
		}
		if loaders && len(my.loaders[table]) > 0 {
			info.Loaders = slices.Sorted(maps.Keys(my.loaders[table]))
		}
		info.ForeignKeys = refs[table].Single
		rule := my.rules[table]
		info.Locked = my.base.Resources != nil && rule == nil
		if rule != nil && rule.View != nil {
			info.ViewKey = rule.View.Key
		}
		cols := fields[table]
		if columns {
			info.Columns = make([]columnInfo, len(cols))
		}
		restrict := rule != nil && (rule.Fields != nil || my.base.Resources != nil)
		for j, c := range cols {
			if locked && (restrict && !slices.Contains(rule.Fields, c.Name) || slices.Contains(exclude, "*."+c.Name)) {
				info.LockedFields = append(info.LockedFields, c.Name)
			}
			if columns {
				info.Columns[j] = columnInfo{c.Name, c.Type, comments[table][c.Name], c.Required, c.Default, c.Primary, c.Generated}
			}
		}
	}
	return result, nil
}
