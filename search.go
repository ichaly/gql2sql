package gql2sql

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/internal/quicksearch"
	"github.com/gql-go/graphql/language/ast"
)

func (my *tableSchema) searchOutput(name string) bool {
	return my.model.fullText != nil && (name == "searchRank" || slices.Contains(my.headlines, name))
}

type indexedSearch struct {
	catalog.SearchSQL
	joinAlias string
	headlines map[string]string
}

func (my *tableCompiler) compileSearch(t *tableSchema, alias string, args map[string]any, selected map[string][]*ast.Field, orders []string, grouped bool) (indexedSearch, error) {
	var search indexedSearch
	ft := t.model.fullText
	text, searching := args["search"].(string)
	ranked := selected["searchRank"] != nil || slices.Contains(orders, "searchRank")
	if !searching || grouped {
		if ranked || slices.ContainsFunc(t.headlines, func(name string) bool { return selected[name] != nil }) {
			return search, errors.New("search rank and headlines require search on ungrouped rows")
		}
		if !searching {
			return search, nil
		}
	}
	// A locking read must join the hits back to the physical rows.
	if my.targets != nil && ft.Derived && t.model.View == nil && my.targetLock(alias) != "" {
		search.joinAlias = "_hits"
		alias = search.joinAlias
	}
	param := my.dialect.Bind(len(my.args) + 1)
	var extra strings.Builder
	for i, name := range t.headlines {
		if selected[name] == nil {
			continue
		}
		if search.headlines == nil {
			search.headlines = make(map[string]string)
		}
		expr := ft.Headline(alias, param, i)
		if ft.Derived {
			key := "_gql_headline_" + strconv.Itoa(i)
			extra.WriteString("," + expr + " AS " + key)
			expr = alias + "." + key
		}
		search.headlines[name] = expr
	}
	search.SearchSQL = ft.Compile(alias, param, text, ranked, extra.String())
	if ranked && search.Rank == "" {
		return search, errors.New("search rank unavailable")
	}
	if search.Source == "" {
		my.args = append(my.args, search.Args...)
	}
	return search, nil
}

// Authorize each alternative separately. A row can match a field only
// inside that field's grant, in addition to the query's own row scope.
func (my *tableCompiler) crossFieldMatch(ctx context.Context, t *tableSchema, alias, text string, checks []Access, base Grant, cursors map[string]Grant) (string, error) {
	terms := make([]string, 0, len(t.searchKinds))
fields:
	for i, kind := range t.searchKinds {
		name := t.model.Search.Columns[i]
		field := []string{name}
		var extra []Grant
		for _, candidate := range checks {
			candidate.Reads = slices.Concat(candidate.Reads, field)
			candidate.Filters = slices.Concat(candidate.Filters, field)
			candidate.Fields = slices.Concat(candidate.Fields, field)
			grant, err := my.engine.authorize(ctx, t.model, candidate)
			if err == ErrFieldDenied {
				continue fields
			}
			if err != nil {
				return "", err
			}
			if grant.Tenant != base.Tenant {
				return "", errors.New("access denied")
			}
			if grant.Partition != base.Partition {
				my.related = true
			}
			if cursors != nil {
				cursors["search:"+name] = grant
			}
			if len(grant.Match) > 0 && !reflect.DeepEqual(grant.Match, base.Match) && (len(extra) == 0 || !reflect.DeepEqual(grant.Match, extra[0].Match)) {
				extra = append(extra, grant)
			}
		}
		value, ok := quicksearch.Exact(kind, text)
		if kind != "text" && !ok {
			continue
		}
		column := t.value(my.dialect, alias, name)
		var match string
		if kind == "text" {
			match = my.textMatch(column, "iContains", text)
		} else {
			match = column + "=" + my.bind(value)
		}
		for _, grant := range extra {
			match = "(" + match + " AND " + strings.Join(my.scope(alias, grant), " AND ") + ")"
		}
		terms = append(terms, match)
	}
	if len(terms) == 0 {
		return "1=0", nil
	}
	return "(" + strings.Join(terms, " OR ") + ")", nil
}
