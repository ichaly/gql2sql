package graphjintest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
	"github.com/gql-go/graphql/language/printer"
	"github.com/jinzhu/inflection"
)

type typeRef struct {
	Kind, Name string
	OfType     *typeRef
}

func (my typeRef) base() string {
	if my.OfType != nil {
		return my.OfType.base()
	}
	return my.Name
}
func (my typeRef) String() string {
	switch my.Kind {
	case "LIST":
		return "[" + my.OfType.String() + "]"
	case "NON_NULL":
		return my.OfType.String() + "!"
	}
	return my.Name
}

type schemaField struct {
	Name string
	Type typeRef
	Args []schemaField
}
type schemaType struct {
	Name                            string
	Fields, InputFields, EnumValues []schemaField
}
type clientSchema map[string]schemaType

func discover(ctx context.Context, e *engine.Engine) (clientSchema, error) {
	ref := "kind name ofType{kind name ofType{kind name ofType{kind name ofType{kind name}}}}"
	q := "{__schema{types{name enumValues{name} fields{name type{" + ref + "} args{name type{" + ref + "}}} inputFields{name type{" + ref + "}}}}}"
	r := e.Execute(ctx, q, "", nil)
	if len(r.Errors) > 0 {
		return nil, r.Errors[0]
	}
	var result struct {
		Schema struct{ Types []schemaType } `json:"__schema"`
	}
	b, err := json.Marshal(r.Data)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(b, &result); err != nil {
		return nil, err
	}
	out := clientSchema{}
	for _, typ := range result.Schema.Types {
		out[typ.Name] = typ
	}
	return out, nil
}

func findField(fields []schemaField, name string) (schemaField, bool) {
	i := slices.IndexFunc(fields, func(f schemaField) bool { return f.Name == name })
	if i == -1 {
		return schemaField{}, false
	}
	return fields[i], true
}

// Only map a spelling when the target input is declared by the live schema.
var names = map[string]string{"equals": "eq", "not_equals": "neq", "greater_than": "gt", "greater_or_equals": "gte", "lesser_than": "lt", "less_than": "lt", "lesser_or_equals": "lte", "less_or_equals": "lte", "not_in": "nin"}

func (my clientSchema) explicit(doc string) (string, error) {
	d, err := parser.Parse(parser.ParseParams{Source: doc})
	if err != nil {
		return "", err
	}
	if len(d.Definitions) == 0 {
		return "", fmt.Errorf("no operation")
	}
	fragments := map[string]*ast.FragmentDefinition{}
	condition := func(t *ast.Named) string {
		name := t.Name.Value
		if _, exists := my[name]; !exists && name != "" {
			title := strings.ToUpper(name[:1]) + name[1:]
			if _, found := my[title]; found {
				t.Name = ast.NewName(&ast.Name{Value: title})
			}
		}
		return t.Name.Value
	}
	for _, def := range d.Definitions {
		if f, ok := def.(*ast.FragmentDefinition); ok {
			fragments[f.Name.Value] = f
			condition(f.TypeCondition)
		}
	}
	for _, def := range d.Definitions {
		op, ok := def.(*ast.OperationDefinition)
		if !ok {
			continue
		}
		vars := map[string]string{}
		var input func(ast.Value, typeRef) error
		input = func(value ast.Value, typ typeRef) error {
			switch v := value.(type) {
			case *ast.Variable:
				name := v.Name.Value
				if old := vars[name]; old != "" && old != typ.String() {
					return fmt.Errorf("conflicting variable types for %s", name)
				}
				vars[name] = typ.String()
			case *ast.ObjectValue:
				fields := my[typ.base()].InputFields
				for _, item := range v.Fields {
					if _, null := item.Value.(*ast.NullValue); null && strings.HasSuffix(typ.base(), "Comparison") {
						switch item.Name.Value {
						case "eq", "equals", "neq", "not_equals", "notEquals":
							if _, ok := findField(fields, "is_null"); ok {
								item.Value = ast.NewBooleanValue(&ast.BooleanValue{Value: item.Name.Value == "eq" || item.Name.Value == "equals"})
								item.Name = ast.NewName(&ast.Name{Value: "is_null"})
							}
						}
					}
					f, ok := findField(fields, item.Name.Value)
					if !ok {
						if f, ok = findField(fields, names[item.Name.Value]); ok {
							item.Name = ast.NewName(&ast.Name{Value: f.Name})
						}
					}
					if ok {
						if child, one := item.Value.(*ast.ObjectValue); one && (f.Name == "and" || f.Name == "or") && f.Type.Kind == "LIST" {
							// Upstream permits repeated keys in a boolean object. Preserve every
							// branch in a list before standard GraphQL validation.
							values := make([]ast.Value, len(child.Fields))
							for i, entry := range child.Fields {
								values[i] = ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{entry}})
							}
							item.Value = ast.NewListValue(&ast.ListValue{Values: values})
						}
						if strings.HasSuffix(f.Type.base(), "Comparison") && f.Type.Kind != "LIST" && f.Name != "not" {
							op := ""
							switch item.Value.(type) {
							case *ast.ListValue:
								op = "in"
							case *ast.NullValue:
								op = "is_null"
								item.Value = ast.NewBooleanValue(&ast.BooleanValue{Value: true})
							case *ast.IntValue, *ast.FloatValue, *ast.BooleanValue, *ast.StringValue:
								op = "eq"
							}
							if _, ok := findField(my[f.Type.base()].InputFields, op); ok {
								item.Value = ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: op}), Value: item.Value})}})
							}
						}
						if err := input(item.Value, f.Type); err != nil {
							return err
						}
					}
				}
			case *ast.ListValue:
				for typ.Kind == "NON_NULL" {
					typ = *typ.OfType
				}
				if typ.Kind == "LIST" {
					for _, item := range v.Values {
						if err := input(item, *typ.OfType); err != nil {
							return err
						}
					}
				}
			}
			return nil
		}
		visited := map[string]bool{}
		var walk func(*ast.SelectionSet, string) error
		walk = func(set *ast.SelectionSet, parent string) error {
			if set == nil {
				return nil
			}
			for _, selection := range set.Selections {
				switch f := selection.(type) {
				case *ast.FragmentSpread:
					name := f.Name.Value
					if frag := fragments[name]; frag != nil && !visited[name] {
						visited[name] = true
						if err := walk(frag.SelectionSet, frag.TypeCondition.Name.Value); err != nil {
							return err
						}
					}
				case *ast.InlineFragment:
					next := parent
					if f.TypeCondition != nil {
						next = condition(f.TypeCondition)
					}
					if err := walk(f.SelectionSet, next); err != nil {
						return err
					}
				case *ast.Field:
					key := f.Name.Value
					byID := len(f.Arguments) == 1 && f.Arguments[0].Name.Value == "id" && (parent == "Query" || parent == "Subscription")
					if parent == "Mutation" && slices.ContainsFunc(f.Arguments, func(a *ast.Argument) bool { return a.Name.Value == "id" }) {
						byID = slices.ContainsFunc(f.Arguments, func(a *ast.Argument) bool { return a.Name.Value == "update" || a.Name.Value == "delete" })
					}
					if byID {
						want := key + "_by_id"
						if _, ok := findField(my[parent].Fields, want); !ok {
							want = inflection.Plural(key) + "_by_id"
						}
						if _, ok := findField(my[parent].Fields, want); ok {
							if f.Alias == nil {
								f.Alias = ast.NewName(&ast.Name{Value: key})
							}
							f.Name = ast.NewName(&ast.Name{Value: want})
						}
					}
					field, ok := findField(my[parent].Fields, f.Name.Value)
					if !ok && parent != "Query" && parent != "Subscription" && parent != "Mutation" && f.SelectionSet != nil {
						// A physical table name can identify one advertised relationship.
						// Leave multiple foreign keys ambiguous.
						var matches []schemaField
						for _, rel := range my[parent].Fields {
							if strings.EqualFold(rel.Type.base(), inflection.Singular(key)) {
								matches = append(matches, rel)
							}
						}
						if len(matches) == 1 {
							if f.Alias == nil {
								f.Alias = ast.NewName(&ast.Name{Value: key})
							}
							field, ok = matches[0], true
							f.Name = ast.NewName(&ast.Name{Value: field.Name})
						}
					}
					if !ok {
						continue
					}
					if groupArg, exists := findField(field.Args, "distinct"); exists && f.SelectionSet != nil && !slices.ContainsFunc(f.Arguments, func(a *ast.Argument) bool { return a.Name.Value == "distinct" }) {
						if grouping := my.grouping(f.SelectionSet, field.Type.base(), groupArg.Type.base()); grouping != nil {
							f.Arguments = append(f.Arguments, grouping)
						}
					}
					for _, arg := range f.Arguments {
						if a, ok := findField(field.Args, arg.Name.Value); ok {
							if obj, ok := arg.Value.(*ast.ObjectValue); ok && arg.Name.Value == "order_by" && a.Type.Kind == "LIST" && len(obj.Fields) > 1 {
								items := make([]ast.Value, len(obj.Fields))
								for i, entry := range obj.Fields {
									items[i] = ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{entry}})
								}
								arg.Value = ast.NewListValue(&ast.ListValue{Values: items})
							}
							if err := input(arg.Value, a.Type); err != nil {
								return err
							}
						}
					}
					if err := walk(f.SelectionSet, field.Type.base()); err != nil {
						return err
					}
				}
			}
			return nil
		}
		root := map[string]string{"query": "Query", "mutation": "Mutation", "subscription": "Subscription"}[op.Operation]
		if err := walk(op.SelectionSet, root); err != nil {
			return "", err
		}
		for _, decl := range op.VariableDefinitions {
			delete(vars, decl.Variable.Name.Value)
		}
		for _, name := range slices.Sorted(maps.Keys(vars)) {
			v, err := parser.Parse(parser.ParseParams{Source: "query T($" + name + ":" + vars[name] + "){__typename}"})
			if err != nil {
				return "", err
			}
			op.VariableDefinitions = append(op.VariableDefinitions, v.Definitions[0].(*ast.OperationDefinition).VariableDefinitions[0])
		}
	}
	return strings.TrimSpace(printer.Print(d).(string)), nil
}

// GraphJin groups a mixed aggregate projection by its plain columns. Spell
// the grouping out only for simple selections and published enum values.
func (my clientSchema) grouping(set *ast.SelectionSet, row, distinct string) *ast.Argument {
	var keys []ast.Value
	aggregate := false
	seen := map[string]bool{}
	for _, sel := range set.Selections {
		field, ok := sel.(*ast.Field)
		if !ok || field.SelectionSet != nil || len(field.Directives) > 0 {
			return nil
		}
		name := field.Name.Value
		if _, ok := findField(my[distinct].EnumValues, name); ok {
			if !seen[name] {
				keys = append(keys, ast.NewEnumValue(&ast.EnumValue{Value: name}))
				seen[name] = true
			}
			continue
		}
		if _, ok := findField(my[row].Fields, name); !ok {
			return nil
		}
		prefix, _, _ := strings.Cut(name, "_")
		switch prefix {
		case "count", "sum", "avg", "min", "max":
			aggregate = true
		default:
			return nil
		}
	}
	if !aggregate || len(keys) == 0 {
		return nil
	}
	return ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: "distinct"}), Value: ast.NewListValue(&ast.ListValue{Values: keys})})
}
