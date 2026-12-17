package extended

import (
	"errors"
	"strings"
)

// Welford's recurrence avoids subtracting two large sums of squares.
type variance struct {
	n        int64
	mean, m2 float64
}

func (my *variance) Step(value any) error {
	var x float64
	switch v := value.(type) {
	case int64:
		x = float64(v)
	case float64:
		x = v
	default:
		// go-sqlite3 represents NULL as a nil byte slice.
		if b, ok := v.([]byte); ok && b == nil {
			return nil
		}
		return errors.New("expected a numeric value")
	}
	my.n++
	delta := x - my.mean
	my.mean += delta / float64(my.n)
	my.m2 += delta * (x - my.mean)
	return nil
}

func (my *variance) Done() any {
	if my.n == 0 {
		return nil
	}
	return my.m2
}

// SQLite shares identical aggregates across projections and sort keys.
// NULLIF handles a single sample. Done handles groups without values.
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
