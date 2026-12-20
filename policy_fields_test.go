package gql2sql

import (
	"slices"
	"testing"
)

func TestAccessFields(t *testing.T) {
	a := Access{Reads: []string{"title", "id"}, Filters: []string{"id", "status"}, Inputs: []string{"title", "stock"}, Measures: []string{"price", "stock"}}
	fields := a.Fields()
	if !slices.Equal(fields, []string{"id", "price", "status", "stock", "title"}) {
		t.Fatal(fields)
	}
	fields[0] = "other"
	if !slices.Equal(a.Reads, []string{"title", "id"}) || a.Filters[0] != "id" || a.Fields()[0] != "id" {
		t.Fatal("field union changed purpose-specific permissions")
	}
}

func TestCoversFields(t *testing.T) {
	a := Access{publicFields: map[string]rowField{"id": {name: "id"}, "unit_price": {name: "unitPrice"}}}
	id := map[string]bool{"id": true}
	price := map[string]bool{"unitPrice": true}
	columns := []string{"id", "unit_price"}
	if a.CoversFields(nil) || a.CoversFields(nil, nil, map[string]bool{}) || !a.CoversFields(nil, id) {
		t.Fatal("an applicable grant is required even for a fieldless access")
	}
	if !a.CoversFields(columns, id, price) || !a.CoversFields(columns, price, nil, id) {
		t.Fatal("missing grant union")
	}
	for _, partial := range []map[string]bool{nil, {"unit_price": true}, {"unitPrice": false}, {"*": true}} {
		if a.CoversFields(columns, id, partial) {
			t.Fatal(partial)
		}
	}
}

func BenchmarkCoversFields(b *testing.B) {
	a := Access{publicFields: map[string]rowField{"id": {name: "id"}, "unit_price": {name: "unitPrice"}, "name": {name: "name"}, "stock": {name: "stock"}}}
	columns := []string{"id", "name", "unit_price", "stock"}
	global := map[string]bool{"id": true}
	category := map[string]bool{"name": true, "stock": true}
	author := map[string]bool{"unitPrice": true}
	b.ReportAllocs()
	for b.Loop() {
		if !a.CoversFields(columns, global, nil, category, author) {
			b.Fatal("missing grant")
		}
	}
}
