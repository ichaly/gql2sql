package gql2sql

import (
	"cmp"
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
// Exclude accepts physical table names, table.column and *.column paths. Overrides use
// physical table names; nil slices inherit the discovered defaults.
type Discovery struct {
	// CompositeReads publishes read-only collections for composite primary keys.
	CompositeReads bool
	// TableRelationNames names unambiguous discovered foreign keys after the target table.
	TableRelationNames bool
	Exclude            []string
	Overrides          []Resource
}

func resourcesFor(ctx context.Context, db *sql.DB, metadata catalog.ColumnReader, c Config) ([]Resource, map[string]map[string]bool, error) {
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
	names, err := c.catalogTables(ctx, db, metadata)
	if err != nil {
		return nil, nil, err
	}
	options := cmp.Or(c.Discovery, &Discovery{})
	hidden := map[string]map[string]bool{}
	for _, path := range options.Exclude {
		table, field, hasField := strings.Cut(path, ".")
		valid := identifier.MatchString(field)
		if table != "*" {
			valid = slices.Contains(names, table) && (!hasField || field != "")
		}
		if !valid {
			return nil, nil, fmt.Errorf("unknown exclusion %q", path)
		}
		fieldSet(hidden, table)[field] = true
	}
	overrides := make(map[string]*Resource, len(options.Overrides))
	for i := range options.Overrides {
		r := &options.Overrides[i]
		if !slices.Contains(names, r.Table) || (hidden[r.Table][""] && r.View == nil) || overrides[r.Table] != nil {
			return nil, nil, fmt.Errorf("invalid override %q", r.Table)
		}
		overrides[r.Table] = r
	}
	resources := make([]Resource, 0, len(names))
	for _, table := range names {
		if hidden[table][""] || catalog.Internal(table) {
			continue
		}
		r := Resource{Table: table}
		if override := overrides[table]; override != nil {
			r = *override
		}
		resources = append(resources, r)
	}
	if len(resources) == 0 && c.Management == nil {
		return nil, nil, errors.New("no discoverable tables")
	}
	return resources, hidden, nil
}

// Expand wildcard exclusions on the same catalog pass as inference, including
// junctions without public roots. Exact table.column rules still reject typos.
func excludeColumns(hidden map[string]map[string]bool, r Resource, cols []catalog.Column) error {
	global := hidden["*"]
	if len(global) == 0 {
		return nil
	}
	for _, c := range cols {
		if global[c.Name] {
			fieldSet(hidden, r.Table)[c.Name] = true
		}
	}
	for _, fn := range r.Functions {
		for _, field := range fn.Fields {
			if global[field] {
				return fmt.Errorf("excluded function column %s.%s", fn.Name, field)
			}
		}
	}
	return nil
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
	// Preserve explicit empty allowlists. Populate only unspecified capabilities.
	fields, groups, sums := r.Fields == nil, r.Groups == nil, r.Sums == nil
	writes := r.View == nil && r.Writable == nil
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
		if hidden[c.Name] || c.Name == r.Tenant || !fields && !slices.Contains(r.Fields, c.Name) {
			continue
		}
		typ := scalar(r.fieldKind(c))
		if !identifier.MatchString(c.Name) || typ == nil && !c.Primary {
			continue
		}
		if fields {
			r.Fields = append(r.Fields, c.Name)
		}
		if groups && typ != jsonColumn && r.Arrays[c.Name].Table == "" && r.TextInputs[c.Name].Key == nil {
			r.Groups = append(r.Groups, c.Name)
		}
		if _, embedded := r.JSONRows[c.Name]; writes && !embedded && r.derivedSource(c.Name) == "" && !c.Primary && !c.Generated && !slices.Contains(r.Presets, c.Name) {
			r.Writable = append(r.Writable, c.Name)
		}
		if sums && !c.Primary && numeric(c) {
			r.Sums = append(r.Sums, c.Name)
		}
	}
	r.Delete = r.Delete || r.View == nil
	for _, f := range r.Fields {
		if hidden[f] {
			return fmt.Errorf("%s.%s is excluded", r.Table, f)
		}
	}
	return nil
}

func resourceName(table string) string {
	var name strings.Builder
	for word := range strings.SplitSeq(inflection.Singular(table), "_") {
		if word != "" {
			name.WriteString(strings.ToUpper(word[:1]) + word[1:])
		}
	}
	return name.String()
}

// CatalogTables lists physical tables and only the views registered by the host.
// The engine and configuration console use the same set of eligible sources.
func (my Config) CatalogTables(ctx context.Context, db *sql.DB, d catalog.Dialect) ([]string, error) {
	metadata, err := my.Catalog.Reader(db, d)
	if err != nil {
		return nil, err
	}
	return my.catalogTables(ctx, db, metadata)
}

func (my Config) catalogTables(ctx context.Context, db *sql.DB, metadata catalog.ColumnReader) ([]string, error) {
	reader, ok := metadata.(catalog.Tables)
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
