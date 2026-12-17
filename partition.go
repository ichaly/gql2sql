package gql2sql

import (
	"fmt"
	"slices"
	"strings"
)

// TemporalPartition selects the first exposed temporal candidate at schema build time.
// Missing candidates are configuration errors to avoid silently allowing unbounded reads.
const TemporalPartition = "$time"

// NoPartition disables temporal partition inference for a reporting dimension.
const NoPartition = "$none"

func temporalColumn(kind string) bool {
	switch kind {
	case "date", "timestamp", "datetime", "timestamptz":
		return true
	}
	return false
}

func (my *model) temporalPartition() string {
	for _, candidate := range []string{"created_at", "event_time", "updated_at", "timestamp", "ingested_at"} {
		for _, f := range my.Fields {
			if strings.EqualFold(f, candidate) && temporalColumn(my.columns[f].Type) {
				return f
			}
		}
	}
	return ""
}

// Each bit is a bound guaranteed on every path through the filter.
// AND combines bounds, OR keeps only those common to every alternative.
const (
	lowerBound = 1 << iota
	upperBound
	bounded = lowerBound | upperBound
)

func partitionBounds(field string, input map[string]any, analytics bool) int {
	result := 0
	for op, v := range input {
		if v == nil {
			continue
		}
		switch {
		case op == "and" || op == "or":
			list, _ := v.([]any)
			if len(list) == 0 {
				continue
			}
			bounds := 0
			if op == "or" {
				bounds = bounded
			}
			for _, child := range list {
				obj, _ := child.(map[string]any)
				b := partitionBounds(field, obj, analytics)
				if op == "or" {
					bounds &= b
				} else {
					bounds |= b
				}
			}
			result |= bounds
		case field != "":
			if op == field {
				obj, _ := v.(map[string]any)
				result |= partitionBounds("", obj, analytics)
			}
		case op == "eq":
			return bounded
		case op == "in":
			if list, _ := v.([]any); len(list) > 0 {
				return bounded
			}
		case op == "gte" || op == "gt":
			result |= lowerBound
		case op == "lte" || op == "lt":
			result |= upperBound
		}
		if result == bounded || analytics && result != 0 {
			return bounded
		}
	}
	return result
}

func (my Grant) coversPartition(key string) bool {
	// A role interval can span the entire table. It cannot exempt a partition filter.
	if key == "" || my.AllowUnboundedRead {
		return true
	}
	switch my.Match[key].(type) {
	case nil, ReadRanges, ReadComparison, memberScope:
		return false
	default:
		return true
	}
}

func (my *tableSchema) requirePartition(g Grant, where map[string]any, constrained bool) error {
	key := my.model.PartitionKey
	if constrained || g.coversPartition(key) {
		return nil
	}
	name := my.names[key]
	if partitionBounds(name, where, my.model.analytics) != bounded {
		if my.model.analytics {
			return fmt.Errorf("%s requires a partition filter on %s (%s)", my.model.PublicName, name, key)
		}
		return fmt.Errorf("%s requires equality, nonempty in or both bounds on %s", my.model.PublicName, name)
	}
	return nil
}

func (my tableRelation) checkPartition(g Grant, where map[string]any) error {
	key := my.target.model.PartitionKey
	if key == "" {
		return nil
	}
	return my.target.requirePartition(g, where, slices.ContainsFunc(my.keys, func(k joinKey) bool { return k.child == key }))
}
