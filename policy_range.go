package gql2sql

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/ettle/strcase"
)

// ReadRanges in Grant.Match grants the union of inclusive integer intervals.
// No intervals means no rows. Each interval must allow every requested field.
type ReadRanges []ReadRange

type ReadRange struct {
	Min, Max int64
	// Physical names. Nil allows all columns, an empty list allows none.
	Columns []string
}

// Validate every contributing rule before merging, even if its rows are
// contained in a broader interval. Never mutate the host's role definitions.
func (my ReadRanges) normalize(m *model, access Access) (ReadRanges, error) {
	ranges := make(ReadRanges, len(my))
	var fields []string
	for i, r := range my {
		if r.Min > r.Max {
			return nil, errors.New("invalid read range")
		}
		if r.Columns != nil {
			if fields == nil {
				fields = access.Fields()
			}
			for _, f := range fields {
				if f != "*" && !slices.Contains(r.Columns, f) {
					if m.exposed[f].scalar != nil {
						return nil, fmt.Errorf("access denied to field %s", strcase.ToCamel(f))
					}
					return nil, errors.New("access denied")
				}
			}
		}
		ranges[i] = ReadRange{Min: r.Min, Max: r.Max}
	}
	slices.SortFunc(ranges, func(a, b ReadRange) int { return cmp.Compare(a.Min, b.Min) })
	out := ranges[:0]
	for _, r := range ranges {
		if n := len(out); n > 0 {
			last := &out[n-1]
			if r.Min <= last.Max || r.Min == last.Max+1 {
				last.Max = max(last.Max, r.Max)
				continue
			}
		}
		out = append(out, r)
	}
	return out, nil
}

func (my ReadRanges) predicate(s *statement, col string) string {
	if len(my) == 0 {
		return "1=0"
	}
	parts := make([]string, len(my))
	for i, r := range my {
		switch {
		case r.Min == r.Max:
			parts[i] = col + "=" + s.bind(r.Min)
		case r.Min == math.MinInt64 && r.Max == math.MaxInt64:
			parts[i] = col + " IS NOT NULL"
		case r.Min == math.MinInt64:
			parts[i] = col + "<=" + s.bind(r.Max)
		case r.Max == math.MaxInt64:
			parts[i] = col + ">=" + s.bind(r.Min)
		default:
			parts[i] = col + " BETWEEN " + s.bind(r.Min) + " AND " + s.bind(r.Max)
		}
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}
