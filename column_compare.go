package gql2sql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/internal/gqlname"
	gql "github.com/gql-go/graphql"
)

// Group by SQL comparability, not the GraphQL wire type (IDs may be numeric).
func (my *tableSchema) operandKind(f string) string {
	m := my.model
	c := m.columns[f]
	if c.Name == "" || m.Arrays[f].Type != nil || m.TextInputs[f].Key != nil || strings.Contains(f, ".") {
		return ""
	}
	switch {
	case c.Type == "money":
		return "Money"
	case numeric(c):
		return "Numeric"
	case m.exposed[f].scalar == gql.Boolean:
		return "Boolean"
	case temporalColumn(c.Type):
		return "Date"
	case c.Type == "time":
		return "Time"
	case c.Type == "uuid":
		return "UUID"
	case unionKeyType(c.Type) == "text" || c.Type == "longtext" || c.Type == "mediumtext" || c.Type == "tinytext":
		return "Text"
	}
	return ""
}

type operandGroup struct {
	operators []comparison
	names     gql.EnumValueConfigMap
	ops       gql.InputObjectConfigFieldMap
	peer      *gql.InputObject
}

// Each enum is shared by all local and incoming comparisons of its kind.
func (my *tableSchema) initOperands(textOps []comparison) {
	my.operands = map[string]*operandGroup{}
	for name, f := range my.physical {
		kind := my.operandKind(f)
		if kind == "" || gqlname.ReservedEnum(name) {
			continue
		}
		if my.operands[kind] == nil {
			ops := orderedOps
			switch kind {
			case "Boolean":
				ops = comparableOps
			case "Text":
				ops = textOps
			}
			my.operands[kind] = &operandGroup{names: gql.EnumValueConfigMap{}, operators: ops}
		}
		my.operands[kind].names[name] = &gql.EnumValueConfig{Value: name, Description: "右列 " + name + "。"}
	}
	for kind, group := range my.operands {
		base := my.model.typeName + kind
		enum := gql.NewEnum(gql.EnumConfig{Name: base + "Operand", Values: group.names})
		ops := gql.InputObjectConfigFieldMap{}
		for _, op := range group.operators {
			ops[op.name] = &gql.InputObjectFieldConfig{Type: enum, Description: "左列 " + op.sql + " 右列。"}
		}
		group.ops = ops
		group.peer = gql.NewInputObject(gql.InputObjectConfig{Name: base + "Peer", Fields: ops})
	}
}

// Build after relations are linked. A target exposes only its own columns.
func (my *tableSchema) compareInput() *gql.InputObject {
	fields := gql.InputObjectConfigFieldMap{}
	for kind, local := range my.operands {
		via := gql.InputObjectConfigFieldMap{}
		for name, rel := range my.relations {
			if target := rel.target.operands[kind]; !rel.list && target != nil {
				via[name] = &gql.InputObjectFieldConfig{Type: target.peer, Description: "与 " + name + " 的可见字段比较。"}
			}
		}
		input := local.peer
		if len(via) > 0 {
			base := my.model.typeName + kind
			ops := maps.Clone(local.ops)
			ops["via"] = &gql.InputObjectFieldConfig{Type: gql.NewInputObject(gql.InputObjectConfig{Name: base + "Via", Fields: via}), Description: "从一条可见关联记录取右列。"}
			input = gql.NewInputObject(gql.InputObjectConfig{Name: base + "ComparisonFields", Fields: ops})
		}
		for name := range local.names {
			fields[name] = &gql.InputObjectFieldConfig{Type: input, Description: "左列 " + name + "。"}
		}
	}
	return gql.NewInputObject(gql.InputObjectConfig{Name: my.model.typeName + "Compare", Fields: fields})
}

func singleOperand(v any) (string, any) {
	obj, _ := v.(map[string]any)
	if len(obj) == 1 {
		for name, x := range obj {
			return name, x
		}
	}
	return "", nil
}

func (my *tableCompiler) compareColumns(ctx context.Context, t *tableSchema, alias string, v any, used map[string]bool, depth int, grants *cursorGrants) (string, error) {
	invalid := errors.New("compare requires one left field, one operator and one compatible right field")
	name, x := singleOperand(v)
	left := t.physical[name]
	kind := t.operandKind(left)
	if kind == "" {
		return "", invalid
	}
	op, x := singleOperand(x)
	target := t
	var via string
	var rel tableRelation
	if op == "via" {
		via, x = singleOperand(x)
		rel = t.relations[via]
		if rel.target == nil || rel.list {
			return "", invalid
		}
		target = rel.target
		op, x = singleOperand(x)
	}
	rightName, _ := x.(string)
	right := target.physical[rightName]
	ops := t.operands[kind].operators
	i := slices.IndexFunc(ops, func(c comparison) bool { return c.name == op })
	if i < 0 || target.operandKind(right) != kind {
		return "", invalid
	}
	used[left] = true
	expr := t.value(my.dialect, alias, left)
	if via == "" {
		used[right] = true
		return my.compare(expr, ops[i], t.value(my.dialect, alias, right)), nil
	}
	reads := map[string]bool{right: true}
	rel.filterKeys(via, used, reads)
	g, err := my.filterGrant(ctx, rel, reads, nil, grants)
	if err != nil {
		return "", err
	}
	child := fmt.Sprintf("_f%d", depth)
	link, err := my.join(ctx, rel, alias, child, grants)
	if err != nil {
		return "", err
	}
	terms := my.appendScope([]string{link}, child+".", g.Match)
	// An absent or invisible target is SQL NULL, including under NOT.
	rhs := "(SELECT " + target.value(my.dialect, child, right) + " FROM " + target.source(my.dialect, alias) + " " + child + " WHERE " + strings.Join(terms, " AND ") + ")"
	return my.compare(expr, ops[i], rhs), nil
}
