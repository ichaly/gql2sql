package openapi

import (
	"strconv"
	"testing"

	gql "github.com/gql-go/graphql"
)

// Measure local work on a decoded response without transport or schema setup.
func BenchmarkResponseCount(b *testing.B) {
	title := column{"title", gql.String}
	for _, size := range []int{100, 10000} {
		rows := make([]any, size)
		for i := range rows {
			row := map[string]any{}
			if i%2 == 0 {
				row["title"] = ""
			}
			rows[i] = row
		}
		for _, filtered := range []bool{false, true} {
			p := page{}
			want := size
			if filtered {
				p.tests = []condition{{col: title, accept: comparisons["neq"]}}
				want /= 2
			}
			b.Run(strconv.Itoa(size)+"/filtered="+strconv.FormatBool(filtered), func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					metrics := []countMetric{{name: "countRows"}}
					if filtered {
						metrics = append(metrics, countMetric{name: "countTitle", col: title})
					}
					got := p.count(rows, metrics)[0].(map[string]any)
					if got["countRows"] != want || filtered && got["countTitle"] != want {
						b.Fatal(got)
					}
				}
			})
		}
	}
}
