// Package gqlname contains GraphQL naming rules shared by schema producers.
package gqlname

import "strings"

// ReservedEnum reports names that pass the GraphQL identifier check but
// cannot be used as enum values. Field names have different rules.
func ReservedEnum(name string) bool {
	return name == "true" || name == "false" || name == "null" || strings.HasPrefix(name, "__")
}
