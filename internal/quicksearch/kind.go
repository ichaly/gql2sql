// Package quicksearch classifies searchable scalar columns for the engine and its extensions.
package quicksearch

import (
	"encoding/json"
	"iter"
	"maps"
	"regexp"
	"strconv"
	"strings"
)

var types = map[string]string{
	"tinyint": "int8", "int2": "int16", "smallint": "int16", "mediumint": "int24",
	"int": "int32", "int4": "int32", "integer": "int32", "int8": "int64", "bigint": "int64",
	"numeric": "decimal", "decimal": "decimal", "uuid": "uuid",
	"float": "float32", "real": "float32", "float4": "float32", "float8": "float64", "double": "float64", "double precision": "float64",
}

func StorageKinds() iter.Seq[string] { return maps.Values(types) }

func Kind(storage string, text, id bool) string {
	if kind := types[storage]; kind != "" {
		return kind
	}
	if text {
		return "text"
	}
	if id {
		return "exact"
	}
	return ""
}

var uuid = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)
var whole = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

// Exact returns a bind value only when the literal belongs to the column's domain.
func Exact(kind, term string) (any, bool) {
	if size, ok := strings.CutPrefix(kind, "int"); ok {
		bits, _ := strconv.Atoi(size)
		n, err := strconv.ParseInt(term, 10, bits)
		return n, err == nil && strconv.FormatInt(n, 10) == term
	}
	switch kind {
	case "uuid":
		return term, uuid.MatchString(term)
	case "exact":
		return term, true
	case "decimal", "float32", "float64":
		n, err := strconv.ParseFloat(term, 64)
		if err != nil || term == "-0" {
			return nil, false
		}
		// JSON and the browser use the same decimal/exponent cutovers.
		if n > 1<<53-1 || n < -(1<<53-1) {
			if !whole.MatchString(term) {
				return nil, false
			}
		} else if raw, err := json.Marshal(n); err != nil || string(raw) != term {
			return nil, false
		}
		if kind == "decimal" {
			return term, true
		}
		if kind == "float32" {
			n, err = strconv.ParseFloat(term, 32)
		}
		return n, err == nil
	}
	return nil, false
}
