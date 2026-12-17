package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
)

// FullText matches literal phrases against one declared FULLTEXT index.
func (my Dialect) FullText(ctx context.Context, db *sql.DB, table string, _ catalog.Column, sources []catalog.Column, index string) (*catalog.TextSearch, error) {
	names := make([]string, len(sources))
	for i, c := range sources {
		names[i] = c.Name
	}
	var valid int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM information_schema.statistics
 WHERE table_schema=DATABASE() AND table_name=? AND index_name=? AND index_type='FULLTEXT' AND is_visible='YES'
 GROUP BY index_name HAVING COUNT(*)=? AND GROUP_CONCAT(column_name ORDER BY seq_in_index)=?`, table, index, len(names), strings.Join(names, ",")).Scan(&valid)
	if err != nil {
		return nil, fmt.Errorf("%s: invalid FULLTEXT index %s: %w", table, index, err)
	}
	for i, name := range names {
		names[i] = my.Quote(name)
	}
	score := "MATCH(" + strings.Join(names, ",") + ") AGAINST(? IN BOOLEAN MODE)"
	// Filtering on a projected score causes a full table scan. Keep MATCH
	// directly in WHERE so the optimizer can select the full-text index.
	from := " FROM " + my.Quote(table) + " _doc WHERE " + score
	return catalog.IndexedSearch("按全文索引匹配连续、同序的短语", from, score, func(text string, ranked bool) []any {
		phrase := `"` + strings.ReplaceAll(strings.ReplaceAll(text, `\`, " "), `"`, " ") + `"`
		if ranked {
			return []any{phrase, phrase}
		}
		return []any{phrase}
	}), nil
}
