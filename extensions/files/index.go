package files

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// Entry is an authorized regular file's listing metadata.
type Entry struct {
	Key        string
	Size       int64
	ModifiedAt time.Time
}

// Index is an immutable snapshot. Its scope identifies the source and
// visibility policy, not the data revision, so a deleted key remains seekable.
type Index struct {
	scope   string
	entries []Entry
}

// NewIndex copies and sorts the visible metadata once for binary searches.
func NewIndex(scope string, entries []Entry) (*Index, error) {
	if scope == "" || !utf8.ValidString(scope) {
		return nil, errors.New("missing file visibility scope")
	}
	entries = slices.Clone(entries)
	slices.SortFunc(entries, func(a, b Entry) int { return cmp.Compare(a.Key, b.Key) })
	for i, e := range entries {
		if !validKey(e.Key) || e.Size < 0 || i > 0 && entries[i-1].Key == e.Key {
			return nil, errors.New("invalid or duplicate file entry")
		}
	}
	return &Index{scope, entries}, nil
}

var orderType = gql.NewInputObject(gql.InputObjectConfig{Name: "FileOrderBy", Fields: gql.InputObjectConfigFieldMap{
	"key": {Type: gql.NewNonNull(gql.NewEnum(gql.EnumConfig{Name: "FileDirection", Values: gql.EnumValueConfigMap{
		"asc": {Value: "asc"}, "desc": {Value: "desc"},
	}}))},
}})

func (my Source) listArgs() gql.FieldConfigArgument {
	return gql.FieldConfigArgument{
		"key":     {Type: gql.String, Description: "精确文件键，不能与列表参数组合。"},
		"prefix":  {Type: gql.String, Description: "文件键的字面前缀。"},
		"orderBy": {Type: orderType, Description: "默认按文件键升序。"},
		"limit":   {Type: gql.Int, Description: fmt.Sprintf("每页最多 %d 个文件，默认 %d。", my.MaxLimit, min(50, my.MaxLimit))},
		"after":   {Type: gql.String, Description: "从行游标之后继续。"},
		"before":  {Type: gql.String, Description: "取行游标之前最近一页。"},
	}
}

func (my Source) page(p gql.ResolveParams, view *projection) (any, error) {
	limit, ok := p.Args["limit"].(int)
	if !ok {
		limit = min(50, my.MaxLimit)
	}
	after, before := p.Args["after"], p.Args["before"]
	if limit < 0 || limit > my.MaxLimit || after != nil && before != nil {
		return nil, errors.New("invalid file page")
	}
	prefix, _ := p.Args["prefix"].(string)
	order, _ := p.Args["orderBy"].(map[string]any)
	desc := order["key"] == "desc"
	index, err := my.Index(p.Context)
	if err != nil {
		return nil, err
	}
	if index == nil || index.scope == "" {
		return nil, errors.New("missing file index")
	}
	items := index.entries
	if prefix != "" {
		items = items[sort.Search(len(items), func(i int) bool { return items[i].Key >= prefix }):]
		items = items[:sort.Search(len(items), func(i int) bool { return !strings.HasPrefix(items[i].Key, prefix) })]
	}
	var cursor *engine.Cursor
	wantCursor := view.selected("cursor")
	if wantCursor || after != nil || before != nil {
		cursor, err = my.cursors([]any{index.scope, prefix, desc})
		if err != nil {
			return nil, err
		}
	}
	if token := cmp.Or(after, before); token != nil {
		values, err := cursor.Decode(token.(string), 1)
		if err != nil {
			return nil, err
		}
		key, ok := values[0].(string)
		if !ok {
			return nil, errors.New("invalid file position")
		}
		// Keep only keys strictly beyond the boundary in traversal order.
		if (after != nil) != desc {
			items = items[sort.Search(len(items), func(i int) bool { return items[i].Key > key }):]
		} else {
			items = items[:sort.Search(len(items), func(i int) bool { return items[i].Key >= key })]
		}
	}
	n := min(len(items), limit)
	// A previous page takes the nearest keys, preserving display order.
	if (before != nil) != desc {
		items = items[len(items)-n:]
	} else {
		items = items[:n]
	}
	open := view.content || view.selected("url")
	rows := make([]map[string]any, n)
	for i := range n {
		j := i
		if desc {
			j = n - 1 - i
		}
		entry := items[j]
		if err := p.Context.Err(); err != nil {
			return nil, err
		}
		if entry.Size > view.remaining {
			return nil, errors.New("file too large")
		}
		var row map[string]any
		if !open {
			row = metadata(entry, view.selected)
		} else {
			row, err = my.open(p.Context, entry.Key, view)
			if err != nil {
				return nil, err
			}
		}
		if wantCursor {
			row["cursor"], err = cursor.Encode([]any{entry.Key})
			if err != nil {
				return nil, err
			}
		}
		rows[i] = row
	}
	return rows, nil
}
