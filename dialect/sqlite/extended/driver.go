// Package extended adds regular expressions, spatial filters and statistical aggregates to SQLite.
package extended

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"math"
	"regexp"
	"strings"

	"gitee.com/ichaly/gql2sql/dialect/sqlite"
	lru "github.com/hashicorp/golang-lru/v2"
	db "modernc.org/sqlite"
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
	// Keep the extended functions off the ordinary SQLite driver.
	d := new(db.Driver)
	d.MustRegisterDeterministicScalarFunction("gql_polygon", 4, polygon)
	d.MustRegisterDeterministicScalarFunction("gql_wgs84_distance", 4, func(_ *db.FunctionContext, args []driver.Value) (driver.Value, error) {
		var v [4]float64
		for i, arg := range args {
			n, ok := arg.(float64)
			if !ok {
				return nil, nil
			}
			v[i] = n
		}
		return distance(v[0], v[1], v[2], v[3]), nil
	})
	d.MustRegisterDeterministicScalarFunction("gql_sqrt", 1, func(_ *db.FunctionContext, args []driver.Value) (driver.Value, error) {
		if v, ok := args[0].(float64); ok {
			return math.Sqrt(v), nil
		}
		return nil, nil
	})
	d.MustRegisterFunction("gql_m2", &db.FunctionImpl{NArgs: 1, Deterministic: true,
		MakeAggregate: func(db.FunctionContext) (db.AggregateFunction, error) { return new(variance), nil },
	})
	d.MustRegisterFunction("gql_regexp", &db.FunctionImpl{NArgs: 2, Deterministic: true, VolatileArgs: true, Scalar: match})
	sql.Register(Driver, d)
}

var patterns, _ = lru.New[string, *regexp.Regexp](8)

func match(_ *db.FunctionContext, args []driver.Value) (driver.Value, error) {
	if args[0] == nil || args[1] == nil {
		return nil, nil
	}
	pattern, ok := args[0].(string)
	text, valid := args[1].(string)
	if !ok || !valid {
		return nil, errors.New("expected text")
	}
	if len(pattern) > 4096 {
		return nil, errors.New("pattern too long")
	}
	re, ok := patterns.Get(pattern)
	if !ok {
		// Volatile arguments belong to SQLite. Only a cached pattern outlives this call.
		pattern = strings.Clone(pattern)
		var err error
		re, err = regexp.Compile(pattern)
		if err != nil {
			return nil, err
		}
		patterns.Add(pattern, re)
	}
	return re.MatchString(text), nil
}
