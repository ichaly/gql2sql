package gql2sql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/catalog"
	gql "github.com/gql-go/graphql"
	"github.com/jinzhu/inflection"
)

// Discovery applies exceptions to resources inferred from the live database.
// Exclude accepts physical table names and table.column paths. Overrides use
// physical table names; nil slices inherit the discovered defaults.
type Discovery struct {
	// CompositeReads publishes read-only collections for composite primary keys.
	CompositeReads bool
	// TableRelationNames names unambiguous discovered foreign keys after the target table.
	TableRelationNames bool
	Exclude            []string
	Overrides          []Resource
}

func resourcesFor(ctx context.Context, db *sql.DB, d catalog.Dialect, c Config) ([]Resource, map[string]map[string]bool, error) {
	if c.Resources != nil {
		if c.Discovery != nil {
			return nil, nil, errors.New("choose discovery or explicit resources")
		}
		for _, r := range c.Resources {
			if catalog.Internal(r.Table) {
				return nil, nil, errors.New("reserved internal table")
			}
		}
		return c.Resources, nil, nil
	}
	names, err := c.CatalogTables(ctx, db, d)
	if err != nil {
		return nil, nil, err
	}
	options := c.Discovery
	if options == nil {
		options = &Discovery{}
	}
	hidden := map[string]map[string]bool{}
	for _, path := range options.Exclude {
		table, field, hasField := strings.Cut(path, ".")
		if !slices.Contains(names, table) || hasField && field == "" {
			return nil, nil, fmt.Errorf("unknown exclusion %q", path)
		}
		if hidden[table] == nil {
			hidden[table] = map[string]bool{}
		}
		hidden[table][field] = true
	}
	overrides := map[string]Resource{}
	for _, r := range options.Overrides {
		if !slices.Contains(names, r.Table) || (hidden[r.Table][""] && r.View == nil) || overrides[r.Table].Table != "" {
			return nil, nil, fmt.Errorf("invalid override %q", r.Table)
		}
		overrides[r.Table] = r
	}
	var resources []Resource
	for _, table := range names {
		if hidden[table][""] || catalog.Internal(table) {
			continue
		}
		r := overrides[table]
		r.Table = table
		if r.Name == "" {
			r.Name = resourceName(table)
		}
		resources = append(resources, r)
	}
	if len(resources) == 0 && c.Management == nil {
		return nil, nil, errors.New("no discoverable tables")
	}
	return resources, hidden, nil
}

func (my *Resource) checkView(cols []catalog.Column) error {
	view := len(cols) > 0 && cols[0].View
	if view != (my.View != nil) {
		return fmt.Errorf("%s: SQL view declaration does not match catalog", my.Table)
	}
	if !view {
		return nil
	}
	if len(my.Fields) == 0 || len(my.Writable) > 0 || my.Delete || len(my.Presets) > 0 || len(my.Derived) > 0 || len(my.TextInputs) > 0 {
		return fmt.Errorf("%s: a view requires explicit fields and is read-only", my.Table)
	}
	for _, op := range my.Operations {
		if op == "create" || op == "update" || op == "delete" || op == "get" && my.View.Key == "" {
			return fmt.Errorf("%s: unsupported view operation %s", my.Table, op)
		}
	}
	key := my.View.Key
	if key != "" && !slices.Contains(my.Fields, key) {
		return fmt.Errorf("%s: view key must be a public field", my.Table)
	}
	for i, c := range cols {
		cols[i].Primary = c.Name == key
		if cols[i].Primary && (scalar(c.Type) == nil || scalar(c.Type) == jsonColumn) {
			return fmt.Errorf("%s: invalid view key %s", my.Table, key)
		}
	}
	return nil
}

func discoverable(table string, columns []catalog.Column, composite bool) bool {
	keys := 0
	for _, c := range columns {
		if c.Primary {
			if !identifier.MatchString(c.Name) || scalar(c.Type) == nil || scalar(c.Type) == jsonColumn {
				return false
			}
			keys++
		}
	}
	return identifier.MatchString(table) && (keys == 1 || composite && keys > 1)
}
func numeric(c catalog.Column) bool {
	t := scalar(c.Type)
	return c.Type == "money" || t == gql.Int || t == gql.Float || c.Type == "int8" || c.Type == "bigint" || strings.HasPrefix(c.Type, "decimal") || strings.HasPrefix(c.Type, "numeric")
}
func infer(r *Resource, cols []catalog.Column, hidden map[string]bool) error {
	var fields, groups, writes, sums []string
	for field, col := range r.References {
		if hidden[col] {
			return fmt.Errorf("excluded column %s.%s used by reference %s", r.Table, col, field)
		}
	}
	for f := range hidden {
		if !slices.ContainsFunc(cols, func(c catalog.Column) bool { return c.Name == f }) {
			return fmt.Errorf("unknown excluded column %s.%s", r.Table, f)
		}
	}
	if r.Tenant == "" && slices.ContainsFunc(cols, func(c catalog.Column) bool { return c.Name == "tenant_id" }) {
		r.Tenant = "tenant_id"
	}
	for _, c := range cols {
		if hidden[c.Name] || c.Name == r.Tenant || r.Fields != nil && !slices.Contains(r.Fields, c.Name) {
			continue
		}
		if !identifier.MatchString(c.Name) || scalar(c.Type) == nil && !c.Primary {
			continue
		}
		fields = append(fields, c.Name)
		if scalar(c.Type) != jsonColumn && r.TextInputs[c.Name].Key == nil {
			groups = append(groups, c.Name)
		}
		if r.derivedSource(c.Name) == "" && !c.Primary && !c.Generated && !slices.Contains(r.Presets, c.Name) {
			writes = append(writes, c.Name)
		}
		if !c.Primary && numeric(c) {
			sums = append(sums, c.Name)
		}
	}
	if r.Fields == nil {
		r.Fields = fields
	}
	for _, f := range r.Fields {
		if hidden[f] {
			return fmt.Errorf("%s.%s is excluded", r.Table, f)
		}
	}
	if r.View == nil {
		if r.Writable == nil {
			r.Writable = writes
		}
		r.Delete = true
	}
	if r.Groups == nil {
		r.Groups = groups
	}
	if r.Sums == nil {
		r.Sums = sums
	}
	return nil
}

func resourceName(table string) string {
	var name string
	for _, word := range strings.Split(inflection.Singular(table), "_") {
		if word != "" {
			name += strings.ToUpper(word[:1]) + word[1:]
		}
	}
	return name
}

// CatalogTables lists physical tables and only the views registered by the host.
// The engine and configuration console use the same set of eligible sources.
func (my Config) CatalogTables(ctx context.Context, db *sql.DB, d catalog.Dialect) ([]string, error) {
	reader, ok := d.(catalog.Tables)
	if !ok {
		return nil, errors.New("dialect cannot list tables")
	}
	names, err := reader.Tables(ctx, db)
	if err != nil {
		return nil, err
	}
	rules := my.Resources
	if my.Discovery != nil {
		rules = my.Discovery.Overrides
	}
	for _, r := range rules {
		if r.View == nil {
			continue
		}
		if catalog.Internal(r.Table) || !identifier.MatchString(r.Table) || slices.Contains(names, r.Table) {
			return nil, fmt.Errorf("invalid or conflicting view %q", r.Table)
		}
		names = append(names, r.Table)
	}
	return names, nil
}
