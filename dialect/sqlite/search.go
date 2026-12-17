package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

// FullText requires an external-content FTS5 table whose entire index is
// authorized by the resource. Reject additional or unverified sources.
func (my Dialect) FullText(ctx context.Context, db *sql.DB, table string, key catalog.Column, sources []catalog.Column, index string) (*catalog.TextSearch, error) {
	var ddl string
	if err := db.QueryRowContext(ctx, `SELECT sql FROM main.sqlite_schema WHERE type='table' AND name=? AND sqlite_compileoption_used('ENABLE_FTS5')`, index).Scan(&ddl); err != nil {
		return nil, fmt.Errorf("full-text index %q: %w", index, err)
	}
	columns := make([]string, len(sources))
	for i, c := range sources {
		if kind, _, _ := strings.Cut(c.Type, "("); kind != "text" && kind != "varchar" && kind != "char" {
			return nil, fmt.Errorf("unsupported full-text column %s", c.Name)
		}
		columns[i] = regexp.QuoteMeta(c.Name)
	}
	// Accept the canonical external table definition only. Unindexed or
	// hidden extra fields and a different rowid mapping must fail closed.
	pattern := `(?i)^CREATE\s+VIRTUAL\s+TABLE\s+` + regexp.QuoteMeta(index) + `\s+USING\s+fts5\s*\(\s*` + strings.Join(columns, `\s*,\s*`) + `\s*,\s*content\s*=\s*'` + regexp.QuoteMeta(table) + `'\s*,\s*content_rowid\s*=\s*'` + regexp.QuoteMeta(key.Name) + `'\s*\)$`
	if ok, _ := regexp.MatchString(pattern, ddl); !ok || !key.Primary || key.Type != "bigint" {
		return nil, fmt.Errorf("%s: invalid external FTS5 index %s", table, index)
	}
	from := " FROM main." + my.Quote(table) + " _doc JOIN main." + my.Quote(index) + "(?) _hit ON _hit.rowid=_doc." + my.Quote(key.Name)
	// The cursor binds text. REAL affinity keeps the comparison numeric.
	search := catalog.IndexedSearch("按全文索引匹配全部搜索词", from, "CAST(-_hit.rank AS REAL)", func(text string, _ bool) []any {
		words := strings.Fields(text)
		for i, w := range words {
			words[i] = `"` + strings.ReplaceAll(w, `"`, `""`) + `"`
		}
		return []any{strings.Join(words, " AND ")}
	})
	search.Headline = func(_, _ string, i int) string {
		return "highlight(_hit." + my.Quote(index) + "," + strconv.Itoa(i) + ",'<b>','</b>')"
	}
	return search, nil
}
