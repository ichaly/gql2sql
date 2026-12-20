package extended

import (
	"database/sql/driver"
	"errors"
	"strings"

	db "modernc.org/sqlite"
)

// Welford's recurrence avoids subtracting two large sums of squares.
type variance struct {
	n        int64
	mean, m2 float64
}

func (my *variance) Step(_ *db.FunctionContext, args []driver.Value) error {
	var x float64
	switch v := args[0].(type) {
	case nil:
		return nil
	case int64:
		x = float64(v)
	case float64:
		x = v
	default:
		return errors.New("expected a numeric value")
	}
	my.n++
	delta := x - my.mean
	my.mean += delta / float64(my.n)
	my.m2 += delta * (x - my.mean)
	return nil
}

func (my *variance) WindowValue(_ *db.FunctionContext) (driver.Value, error) {
	if my.n == 0 {
		return nil, nil
	}
	return my.m2, nil
}

func (my *variance) Final(_ *db.FunctionContext) {}

// gql_m2 is an ordinary aggregate. Moving frames are not emitted by the dialect.
func (my *variance) WindowInverse(_ *db.FunctionContext, _ []driver.Value) error {
	return errors.New("gql_m2 does not support sliding windows")
}

// SQLite shares identical aggregates across projections and sort keys.
// NULLIF handles a single sample. WindowValue handles groups without values.
func (my Dialect) Statistic(fn, column string) (string, int) {
	count := "COUNT(" + column + ")"
	if strings.HasSuffix(fn, "_SAMP") {
		count += "-1"
	}
	value := "gql_m2(" + column + ")/NULLIF(" + count + ",0)"
	if strings.HasPrefix(fn, "STDDEV") {
		return "gql_sqrt(" + value + ")", 2
	}
	return "(" + value + ")", 2
}
