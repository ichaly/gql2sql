package gql2sql

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/ettle/strcase"
	gql "github.com/gql-go/graphql"
)

// Polymorphic links a discriminator and a local key to one of the registered
// physical tables. The host owns writes to this pair of columns.
type Polymorphic struct {
	Kind, ID string
	Targets  map[string]string
}

type unionBranch struct {
	tag    string
	target *tableSchema
}
type unionField struct {
	kind, id string
	typ      *gql.Union
	branches []unionBranch
}

func unionKeyType(name string) string {
	typ, _, _ := strings.Cut(name, "(")
	switch typ {
	case "smallint", "bigint", "int", "integer", "int2", "int4", "int8", "tinyint", "mediumint":
		return "int"
	case "varchar", "text", "character varying", "char", "bpchar", "character":
		return "text"
	case "uuid":
		return "uuid"
	}
	return ""
}

func (my *tableSchema) linkUnions(tables map[string]*tableSchema) error {
	m := my.model
	if len(m.Polymorphic) == 0 {
		return nil
	}
	my.unions = make(map[string]unionField, len(m.Polymorphic))
	for name, spec := range m.Polymorphic {
		id, kind := spec.ID, spec.Kind
		if !my.available(name) {
			return fmt.Errorf("invalid or conflicting union field %s.%s", m.Table, name)
		}
		if id == kind || !identifier.MatchString(id) || !identifier.MatchString(kind) || m.types[kind] != gql.String || unionKeyType(m.columns[kind].Type) != "text" || m.types[id] == nil || len(spec.Targets) == 0 || slices.Contains(m.Writable, id) || slices.Contains(m.Writable, kind) {
			return fmt.Errorf("%s.%s requires read-only discriminator and key columns and registered targets", m.Table, name)
		}
		u := unionField{kind: kind, id: id}
		var types []*gql.Object
		for _, tag := range slices.Sorted(maps.Keys(spec.Targets)) {
			target := tables[spec.Targets[tag]]
			if tag == "" || target == nil || target.model.key == "" || target.model.types[target.model.key] == nil || !target.model.allows("list") || slices.Contains(types, target.row) {
				return fmt.Errorf("invalid union target %s.%s[%q]", m.Table, name, tag)
			}
			key := target.model.columns[target.model.key]
			if unionKeyType(key.Type) == "" || unionKeyType(m.columns[id].Type) != unionKeyType(key.Type) {
				return fmt.Errorf("incompatible union key %s.%s", m.Table, id)
			}
			u.branches = append(u.branches, unionBranch{tag, target})
			types = append(types, target.row)
		}
		u.typ = gql.NewUnion(gql.UnionConfig{Name: m.typeName + strcase.ToPascal(name), Types: types, ResolveType: func(p gql.ResolveTypeParams) *gql.Object {
			row, _ := p.Value.(map[string]any)
			typ, _ := row["\x00type"].(*gql.Object)
			return typ
		}})
		my.unions[name] = u
	}
	return nil
}

// CASE prevents evaluation of unrelated target subqueries. Each branch goes
// through the usual field selection, row policy, nested SQL and loader paths.
func (my *tableCompiler) selectUnion(u unionField, name, alias string, p gql.ResolveParams, depth int, add func(querySlot, string, bool)) error {
	my.branches += len(u.branches)
	if my.branches > 128 {
		return errors.New("too many polymorphic branches")
	}
	kind := my.json.Discriminator(alias + "." + my.dialect.Quote(u.kind))
	p.Info.ReturnType = u.typ
	for _, b := range u.branches {
		dest := b.target.model
		test := kind + "=" + my.bind(b.tag)
		child, err := my.selectRows(b.target, p, map[string]any{"limit": 1}, depth+1, func(child string, filters map[string]bool) (string, error) {
			filters[dest.key] = true
			return child + "." + my.dialect.Quote(dest.key) + "=" + alias + "." + my.dialect.Quote(u.id), nil
		})
		if err != nil {
			return err
		}
		add(querySlot{name: "\x00" + name, kind: "union", child: child.projection}, "CASE WHEN "+test+" THEN "+child.sql+" END", true)
	}
	return nil
}
