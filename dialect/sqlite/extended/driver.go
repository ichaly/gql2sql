// Package extended adds regular expressions, spatial filters and statistical aggregates to SQLite.
package extended

import (
	"database/sql"
	"errors"
	"math"
	"regexp"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	"github.com/hashicorp/golang-lru/v2/simplelru"
	"github.com/mattn/go-sqlite3"
)

// Driver registers the functions on every connection.
const Driver = "gql2sql-sqlite-extended"

// Dialect requires connections opened with Driver.
type Dialect struct{ sqlite.Dialect }

func (my Dialect) Regexp(column, param string, fold bool) string {
	if fold {
		param = "'(?i)' || " + param
	}
	return "gql_regexp(" + param + "," + column + ")"
}

func init() {
	sql.Register(Driver, &sqlite3.SQLiteDriver{ConnectHook: register})
}

func register(conn *sqlite3.SQLiteConn) error {
	// database/sql serializes use of a connection. Keep alternating predicates
	// compiled across rows without sharing user patterns across pools.
	cache, err := simplelru.NewLRU[string, *regexp.Regexp](8, nil)
	if err != nil {
		return err
	}
	if err := conn.RegisterFunc("gql_wgs84_distance", distance, true); err != nil {
		return err
	}
	if err := conn.RegisterAggregator("gql_m2", func() *variance { return new(variance) }, true); err != nil {
		return err
	}
	if err := conn.RegisterFunc("gql_sqrt", func(value any) any {
		if v, ok := value.(float64); ok {
			return math.Sqrt(v)
		}
		return nil
	}, true); err != nil {
		return err
	}
	if err := registerPolygon(conn); err != nil {
		return err
	}
	return conn.RegisterFunc("gql_regexp", func(expr, value any) (any, error) {
		pattern, exprOK := expr.(string)
		text, valueOK := value.(string)
		if !exprOK || !valueOK {
			// Either column can be NULL. go-sqlite3 passes a nil byte slice.
			for _, arg := range [...]any{expr, value} {
				if v, ok := arg.([]byte); ok && v == nil {
					return nil, nil
				}
			}
			return nil, errors.New("expected text")
		}
		re, ok := cache.Get(pattern)
		if !ok {
			if len(pattern) > 4096 {
				return nil, errors.New("pattern too long")
			}
			var err error
			re, err = regexp.Compile(pattern)
			if err != nil {
				return nil, err
			}
			cache.Add(pattern, re)
		}
		return re.MatchString(text), nil
	}, true)
}
