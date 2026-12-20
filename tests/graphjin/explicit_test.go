package graphjintest

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"github.com/ettle/strcase"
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

const schemaRef = "kind name ofType{kind name ofType{kind name ofType{kind name ofType{kind name}}}}"
const schemaQuery = "{__schema{types{name enumValues{name} fields{name type{" + schemaRef + "} args{name type{" + schemaRef + "}}} inputFields{name type{" + schemaRef + "}}}}}"

func discover(ctx context.Context, e *engine.Engine) (clientSchema, error) {
	r := e.Execute(ctx, schemaQuery, "", nil)
	if len(r.Errors) > 0 {
		return nil, r.Errors[0]
	}
	b, err := json.Marshal(r.Data)
	if err != nil {
		return nil, err
	}
	return parseClientSchema(b)
}

func parseClientSchema(b []byte) (clientSchema, error) {
	var result struct {
		Schema struct{ Types []schemaType } `json:"__schema"`
	}
	if err := json.Unmarshal(b, &result); err != nil {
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
var names = map[string]string{
	"equals": "eq", "not_equals": "neq", "greater_than": "gt", "greater_or_equals": "gte",
	"lesser_than": "lt", "less_than": "lt", "lesser_or_equals": "lte", "less_or_equals": "lte",
	"contains": "containsAll", "in": "overlaps", "not_in": "notIn", "nin": "notIn", "gteq": "gte", "lteq": "lte",
	"ilike": "iLike", "iregex": "iRegex", "has_key_any": "hasAny", "has_key_all": "has",
}

func inputField(fields []schemaField, key string) (schemaField, bool) {
	if f, ok := findField(fields, key); ok {
		return f, true
	}
	if mapped := names[key]; mapped != "" {
		if f, ok := findField(fields, mapped); ok {
			return f, true
		}
	}
	return findField(fields, strcase.ToCamel(key))
}

// An ordinary field wins. Only translate to a merge input when its
// key-removal enum identifies a registered object patch.
func (my clientSchema) inputMember(fields []schemaField, key string) (schemaField, bool) {
	if field, ok := inputField(fields, key); ok {
		return field, true
	}
	field, ok := findField(fields, "merge"+strcase.ToPascal(key))
	if !ok || !strings.HasSuffix(field.Type.base(), "Patch") {
		return schemaField{}, false
	}
	keys, ok := findField(my[field.Type.base()].InputFields, "removeKeys")
	return field, ok && len(my[keys.Type.base()].EnumValues) > 0
}

// Translate only schema-declared input fields. JSON scalar contents stay intact.
// An array relation reads objects but writes scalar keys. Do not unwrap
// normal links, raw scalar lists or connect predicates with extra conditions.
func (my clientSchema) connectedKeys(row string, field schemaField, value map[string]any) any {
	match, _ := value["connect"].(map[string]any)
	ids, ok := match["id"].([]any)
	if row == "" || !ok || len(match) != 1 || !strings.HasPrefix(field.Type.String(), "[") || len(my[field.Type.base()].InputFields) > 0 {
		return value
	}
	output, found := findField(my[row].Fields, field.Name)
	if !found || !strings.HasPrefix(output.Type.String(), "[") || len(my[output.Type.base()].Fields) == 0 {
		return value
	}
	return ids
}

// A physical table name can identify a single advertised relationship.
// Reads and writes must resolve to the same field. Never guess between links.
func (my clientSchema) relationField(row, key string) (schemaField, bool) {
	target, plural := strcase.ToPascal(key), inflection.Plural(key)
	var match schemaField
	for _, rel := range my[row].Fields {
		if strings.EqualFold(rel.Type.base(), target) || rel.Name == plural && strings.EqualFold(rel.Type.base(), strcase.ToPascal(rel.Name)) {
			if match.Name != "" {
				return schemaField{}, false
			}
			match = rel
		}
	}
	return match, match.Name != ""
}

func (my clientSchema) insertLink(row, key string, fields []schemaField, values map[string]any, v any) (schemaField, any, bool) {
	rel, foreign := strings.CutSuffix(key, "_id")
	if foreign && !scalarID(v) {
		return schemaField{}, v, false
	}
	if !foreign {
		if _, ok := v.(map[string]any); !ok {
			return schemaField{}, v, false
		}
	}
	link, found := inputField(fields, rel)
	if !found {
		if output, ok := my.relationField(row, rel); ok {
			link, found = findField(fields, output.Name)
		}
	}
	_, collision := values[link.Name]
	_, specified := values[rel]
	if !found || collision || foreign && specified || !my.idLink(link.Type.base()) {
		return schemaField{}, v, false
	}
	if foreign {
		v = map[string]any{"connect": v}
	}
	return link, v, true
}

func (my clientSchema) idLink(name string) bool {
	if !strings.HasSuffix(name, "Link") && !strings.HasSuffix(name, "Connect") {
		return false
	}
	f, ok := findField(my[name].InputFields, "connect")
	return ok && f.Type.base() == "ID"
}

func scalarID(v any) bool {
	switch v.(type) {
	case string, int, json.Number, float64:
		return true
	}
	return false
}

// Resolve nested input rows through the corresponding output relationship.
// A nested row still accepts links other than the implicit parent binding.
func (my clientSchema) insertTypes(name string) (row, parent string) {
	if row, ok := strings.CutSuffix(name, "InsertRow"); ok {
		return row, ""
	}
	parent, _, nested := strings.Cut(name, "Nested")
	if nested {
		for _, child := range my[parent+"InsertRow"].InputFields {
			if child.Type.base() == name {
				if out, ok := findField(my[parent].Fields, child.Name); ok {
					return out.Type.base(), parent
				}
			}
		}
	}
	return "", ""
}

// GraphJin reserves the parent FK before collecting scalar insert columns.
// Drop only the scalar whose link disappears from this nested row's schema.
func (my clientSchema) parentBinding(row, parent, key string, fields []schemaField, values map[string]any) bool {
	rel, foreign := strings.CutSuffix(key, "_id")
	if !foreign || !scalarID(values[key]) {
		return false
	}
	if _, visible := findField(my[row].Fields, strcase.ToCamel(key)); !visible {
		return false
	}
	link, found := findField(my[row+"InsertRow"].InputFields, strcase.ToCamel(rel))
	_, present := findField(fields, link.Name)
	_, collision := values[link.Name]
	return found && !present && !collision && link.Type.base() == parent+"Link" && my.idLink(link.Type.base())
}

func (my clientSchema) inputKeys(value any, name string) any {
	if name == "SortDirection" || strings.HasSuffix(name, "NumberColumn") || strings.HasSuffix(name, "AttributeColumn") || strings.HasSuffix(name, "Distinct") {
		if dir, ok := value.(string); ok {
			if f, ok := findField(my[name].EnumValues, strcase.ToCamel(dir)); ok {
				return f.Name
			}
		}
	}
	fields := my[name].InputFields
	if len(fields) == 0 && len(my[name].EnumValues) == 0 {
		return value
	}
	switch x := value.(type) {
	case []any:
		out := make([]any, len(x))
		for i, v := range x {
			out[i] = my.inputKeys(v, name)
		}
		return out
	case map[string]any:
		if len(x) > 0 && my.idLink(name) {
			if match, ok := x["connect"].(map[string]any); ok && len(x) == 1 && len(match) > 0 {
				link := map[string]any{}
				selector := "where"
				if id, present := match["id"]; present {
					if !scalarID(id) {
						return x
					}
					link["connect"] = id
					selector = "expected"
					if len(match) == 1 {
						return link
					}
				}
				// Keep every condition. Unknown or invalid operands must still fail validation.
				expected, ok := findField(fields, selector)
				if !ok {
					return x
				}
				where := make(map[string]any, len(match))
				for key, value := range match {
					if key == "id" {
						continue
					}
					field, ok := inputField(my[expected.Type.base()].InputFields, key)
					if !ok || where[field.Name] != nil || value == nil {
						return x
					}
					if _, ok = findField(my[field.Type.base()].InputFields, "eq"); !ok {
						return x
					}
					if expr, object := value.(map[string]any); object {
						where[field.Name] = my.inputKeys(expr, field.Type.base())
					} else {
						where[field.Name] = map[string]any{"eq": value}
					}
				}
				link[selector] = where
				return link
			}
			if row, ok := strings.CutSuffix(name, "Link"); ok {
				insert, found := findField(fields, "insert")
				if found && insert.Type.base() == row+"InsertRow" {
					bare := true
					for key := range x {
						switch key {
						case "insert", "connect", "disconnect", "update", "delete", "where":
							bare = false
						}
					}
					if bare {
						return map[string]any{"insert": my.inputKeys(x, insert.Type.base())}
					}
				}
			}
		}
		row, parent := my.insertTypes(name)
		out := make(map[string]any, len(x))
		for key, v := range x {
			f, ok := my.inputMember(fields, key)
			if !ok && parent != "" && my.parentBinding(row, parent, key, fields, x) {
				continue
			}
			if row != "" && !ok {
				f, v, ok = my.insertLink(row, key, fields, x, v)
			}
			if ok {
				if _, conflict := x[f.Name]; !conflict || key == f.Name {
					key = f.Name
					if obj, ok := v.(map[string]any); ok && len(obj) == 1 && obj["connect"] != nil {
						v = my.connectedKeys(row, f, obj)
					}
					v = my.inputKeys(v, f.Type.base())
				}
			}
			out[key] = v
		}
		return out
	}
	return value
}

// Move reverse-edge patches and exact key bindings into advertised root
// arguments. Preserve scalar fields, forward links and unsupported predicates.
func (my clientSchema) relatedUpdate(f *ast.Field, field schemaField, values map[string]any) {
	var variable string
	for _, arg := range f.Arguments {
		switch arg.Name.Value {
		case "related", "attach", "detach":
			return
		case "update":
			if v, ok := arg.Value.(*ast.Variable); ok {
				variable = v.Name.Value
			}
		}
	}
	data, _ := values[variable].(map[string]any)
	if len(data) < 2 {
		return
	}
	patch, changes := my.splitRelated(field, data, 0)
	if len(patch) == 0 {
		return
	}
	for action := range changes {
		if _, conflict := values[variable+strcase.ToPascal(action)]; conflict {
			return
		}
	}
	values[variable] = patch
	for _, action := range slices.Sorted(maps.Keys(changes)) {
		name := variable + strcase.ToPascal(action)
		values[name] = changes[action]
		f.Arguments = append(f.Arguments, variableArgument(action, name))
	}
}

// Descend only through the advertised related input. Nested shapes have
// no attach/detach arguments, so only the root may split off key bindings.
func (my clientSchema) splitRelated(field schemaField, data map[string]any, depth int) (map[string]any, map[string]map[string]any) {
	if depth >= 8 {
		return nil, nil
	}
	patchType, _ := findField(field.Args, "update")
	var patch map[string]any
	changes := map[string]map[string]any{}
	add := func(action, key string, value any) bool {
		arg, ok := findField(field.Args, action)
		if !ok {
			return false
		}
		inputs := my[arg.Type.base()].InputFields
		link, found := inputField(inputs, key)
		if !found {
			if output, ok := my.relationField(field.Type.base(), key); ok {
				link, found = findField(inputs, output.Name)
			}
		}
		if !found || changes[action][link.Name] != nil {
			return false
		}
		if action == "related" {
			change := value.(map[string]any)
			fields := my[link.Type.base()].InputFields
			_, list := findField(fields, "where")
			if _, filtered := change["where"]; filtered != list {
				return false
			}
			target, _ := findField(fields, "update")
			child := change["update"].(map[string]any)
			if row, found := findField(my[field.Type.base()].Fields, link.Name); found && len(child) > 1 {
				row.Args = fields
				if patch, nested := my.splitRelated(row, child, depth+1); len(patch) > 0 {
					change["update"], child = patch, patch
					change["related"] = nested["related"]
				}
			}
			for k := range child {
				if _, ok := my.inputMember(my[target.Type.base()].InputFields, k); !ok {
					return false
				}
			}
		}
		if changes[action] == nil {
			changes[action] = map[string]any{}
		}
		changes[action][link.Name] = value
		return true
	}
	for key, value := range data {
		obj, _ := value.(map[string]any)
		if len(obj) == 0 {
			continue
		}
		_, connect := obj["connect"]
		_, disconnect := obj["disconnect"]
		if member, present := my.inputMember(my[patchType.Type.base()].InputFields, key); present && (connect || disconnect || !my.idLink(member.Type.base())) {
			continue
		}
		if connect || disconnect {
			for op, v := range obj {
				match, _ := v.(map[string]any)
				if len(match) != 1 || !scalarID(match["id"]) {
					return nil, nil
				}
				action := map[string]string{"connect": "attach", "disconnect": "detach"}[op]
				if action == "" || !add(action, key, map[string]any{"ids": []any{match["id"]}}) {
					return nil, nil
				}
			}
		} else {
			change := map[string]any{"update": obj}
			if where, filtered := obj["where"]; filtered {
				child := maps.Clone(obj)
				delete(child, "where")
				change["where"], change["update"] = where, child
			}
			if !add("related", key, change) {
				return nil, nil
			}
		}
		if patch == nil {
			patch = maps.Clone(data)
		}
		delete(patch, key)
	}
	return patch, changes
}

func objectDirective(f *ast.Field) bool {
	return len(f.Directives) == 1 && f.Directives[0].Name.Value == "object" && len(f.Directives[0].Arguments) == 0
}

// GraphJin sets both singular output and a one-row limit. Translate only
// the limit on list roots. The upstream assertion still checks the shape.
func objectLimit(f *ast.Field, field schemaField) {
	if !objectDirective(f) || !strings.HasPrefix(field.Type.String(), "[") {
		return
	}
	if _, ok := findField(field.Args, "limit"); !ok {
		return
	}
	for _, arg := range f.Arguments {
		switch arg.Name.Value {
		case "limit", "id", "first", "last", "before", "after", "follow":
			return
		}
	}
	f.Directives = nil
	f.Arguments = append(f.Arguments, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: "limit"}), Value: ast.NewIntValue(&ast.IntValue{Value: "1"})}))
}

func variableRef(name string) *ast.Variable {
	return ast.NewVariable(&ast.Variable{Name: ast.NewName(&ast.Name{Value: name})})
}

func variableArgument(key, name string) *ast.Argument {
	return ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: key}), Value: variableRef(name)})
}

func (my clientSchema) explicit(doc string, values map[string]any) (string, error) {
	return my.translate(doc, values, nil, "", nil)
}

// Only the upstream assertion runner needs a sibling page cursor. The engine
// exposes the cursor on each row, and the last real row supplies the next token.
type pageBridge map[string]pageBridge

type orderPresets map[string]map[string][]string

// Expand only a configured name. The regular variable translation and
// schema validation check the resulting list against the live OrderBy type.
func (my orderPresets) expand(f *ast.Field, vars map[string]any) error {
	presets := my[f.Name.Value]
	if presets == nil {
		return nil
	}
	for _, arg := range f.Arguments {
		variable, ok := arg.Value.(*ast.Variable)
		if !ok || arg.Name.Value != "order_by" {
			continue
		}
		name := variable.Name.Value
		preset, ok := vars[name].(string)
		if !ok || len(presets[preset]) == 0 {
			return fmt.Errorf("unknown order preset")
		}
		var by []any
		for _, item := range presets[preset] {
			parts := strings.Fields(item)
			if len(parts) != 2 || (parts[1] != "asc" && parts[1] != "desc") {
				return fmt.Errorf("invalid order preset")
			}
			by = append(by, map[string]any{parts[0]: parts[1]})
		}
		vars[name] = by
	}
	return nil
}

const bridgeCursor = "gql2sqlPageCursor"

// GraphJin uses a flat, rectangular input for a variable containing
// updates by id. Reject incomplete rows before converting to sparse patches.
func bulkChanges(rows []any) ([]any, error) {
	var fields []string
	changes := make([]any, len(rows))
	for i, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("bulk update row %d is not an object", i+1)
		}
		if row["id"] == nil {
			return nil, fmt.Errorf("bulk update row %d requires primary key %q", i+1, "id")
		}
		patch := maps.Clone(row)
		delete(patch, "id")
		if i == 0 {
			fields = slices.Sorted(maps.Keys(patch))
		}
		for _, f := range fields {
			if _, ok := patch[f]; !ok {
				return nil, fmt.Errorf("bulk update row %d does not set %q", i+1, f)
			}
		}
		if len(patch) != len(fields) {
			return nil, fmt.Errorf("bulk update row %d has additional fields", i+1)
		}
		changes[i] = map[string]any{"id": row["id"], "patch": patch}
	}
	return changes, nil
}

// Flatten new children only for an exact key set. For an existing child
// retain the selector as a read filter on the two affected rows.
func (my clientSchema) recursiveInsert(f *ast.Field, field schemaField, values map[string]any) {
	var variable *ast.Variable
	var ids *ast.ListValue
	where := -1
	for i, arg := range f.Arguments {
		switch arg.Name.Value {
		case "attach", "returning":
			return
		case "insert":
			variable, _ = arg.Value.(*ast.Variable)
		case "where":
			if where >= 0 {
				return
			}
			where = i
			id := objectValues(arg.Value, "id")["id"]
			ids, _ = objectValues(id, "in")["in"].(*ast.ListValue)
		}
	}
	if variable == nil || where >= 0 && (ids == nil || len(ids.Values) < 2) {
		return
	}
	row, _ := values[variable.Name.Value].(map[string]any)
	if row[field.Name] == nil {
		return
	}
	typ := field.Type.base()
	insert, _ := findField(field.Args, "insert")
	inputs := my[insert.Type.base()].InputFields
	key := ""
	for _, rel := range my[typ].Fields {
		if rel.Type.base() == typ && !strings.Contains(rel.Type.String(), "[") {
			if _, ok := findField(inputs, rel.Name+"Id"); ok {
				if key != "" {
					return
				}
				key = rel.Name + "Id"
			}
		}
	}
	if key == "" {
		return
	}
	for col := range row {
		if strcase.ToCamel(col) == key {
			return
		}
	}
	selected := map[string]bool{}
	if ids != nil {
		for _, raw := range ids.Values {
			id, ok := raw.(*ast.IntValue)
			if !ok {
				return
			}
			selected[id.Value] = true
		}
	}
	child, _ := row[field.Name].(map[string]any)
	if raw, connecting := child["connect"]; connecting {
		match, _ := raw.(map[string]any)
		if len(child) != 2 || child["find"] != "children" || len(match) != 1 || !scalarID(match["id"]) || fmt.Sprint(row["id"]) == fmt.Sprint(match["id"]) {
			return
		}
		attach, _ := findField(field.Args, "attach")
		if _, ok := findField(my[attach.Type.base()].InputFields, field.Name); !ok {
			return
		}
		name := variable.Name.Value + "Attach"
		if _, exists := values[name]; exists {
			return
		}
		if where >= 0 {
			if _, ok := findField(field.Args, "returning"); !ok || len(selected) != 2 || !selected[fmt.Sprint(row["id"])] || !selected[fmt.Sprint(match["id"])] || len(f.Directives) != 0 {
				return
			}
			f.Arguments[where].Name = ast.NewName(&ast.Name{Value: "returning"})
		} else if objectDirective(f) {
			// One inserted parent, still returned as a list. Keep the
			// upstream single-object comparison intact.
			f.Directives = nil
		}
		parent := maps.Clone(row)
		delete(parent, field.Name)
		values[variable.Name.Value] = parent
		values[name] = map[string]any{field.Name: map[string]any{"ids": []any{match["id"]}}}
		f.Arguments = append(f.Arguments, variableArgument("attach", name))
		return
	}
	if where < 0 {
		return
	}
	var parent any
	var rows []any
	for row != nil {
		id := fmt.Sprint(row["id"])
		if !selected[id] || parent != nil && row["find"] != "children" || row["connect"] != nil {
			return
		}
		delete(selected, id)
		for name := range row {
			if strcase.ToCamel(name) == key {
				return
			}
		}
		item := maps.Clone(row)
		if parent != nil {
			delete(item, "find")
		}
		item[key] = parent
		rows = append(rows, item)
		child, more := item[field.Name]
		if !more {
			break
		}
		delete(item, field.Name)
		parent = row["id"]
		var ok bool
		if row, ok = child.(map[string]any); !ok {
			return
		}
	}
	if len(selected) == 0 {
		values[variable.Name.Value] = rows
		f.Arguments = slices.Delete(f.Arguments, where, where+1)
	}
}

func (my *candidate) translate(doc string, values map[string]any, pages pageBridge, role string) (string, error) {
	if my.namespace == "" {
		return my.schema.translate(doc, values, pages, role, my.orders)
	}
	d, err := parser.Parse(parser.ParseParams{Source: doc})
	if err != nil {
		return "", err
	}
	if len(d.Definitions) != 1 {
		return "", fmt.Errorf("expected one scoped operation")
	}
	op, ok := d.Definitions[0].(*ast.OperationDefinition)
	if !ok || op.Operation != "query" || len(op.SelectionSet.Selections) != 1 {
		return "", fmt.Errorf("expected one scoped query")
	}
	f, ok := op.SelectionSet.Selections[0].(*ast.Field)
	if !ok || len(f.Directives) != 1 || f.Directives[0].Name.Value != "schema" {
		return "", fmt.Errorf("expected schema binding")
	}
	args := f.Directives[0].Arguments
	if len(args) != 1 || args[0].Name.Value != "name" {
		return "", fmt.Errorf("expected schema name")
	}
	name, ok := args[0].Value.(*ast.StringValue)
	if !ok || name.Value != my.namespace {
		return "", fmt.Errorf("schema outside role")
	}
	f.Directives = nil
	return my.schema.translateDocument(d, values, pages, role, my.orders)
}

func (my clientSchema) translate(doc string, values map[string]any, pages pageBridge, role string, orders orderPresets) (string, error) {
	d, err := parser.Parse(parser.ParseParams{Source: doc})
	if err != nil && strings.Contains(doc, "expr") && !strings.Contains(doc, `"""`) {
		d, err = parser.Parse(parser.ParseParams{Source: expressionTokens.ReplaceAllStringFunc(doc, func(s string) string {
			if s[0] == '"' || s[0] == '#' {
				return s
			}
			return `"` + s + `"`
		})})
	}
	if err != nil {
		return "", err
	}
	return my.translateDocument(d, values, pages, role, orders)
}

func (my clientSchema) translateDocument(d *ast.Document, values map[string]any, pages pageBridge, role string, orders orderPresets) (string, error) {
	if len(d.Definitions) == 0 {
		return "", fmt.Errorf("no operation")
	}
	fragments := map[string]*ast.FragmentDefinition{}
	condition := func(t *ast.Named) string {
		name := t.Name.Value
		if _, exists := my[name]; !exists && name != "" {
			title := strcase.ToPascal(name)
			if _, found := my[title]; !found {
				title = inflection.Plural(title)
			}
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
			case *ast.EnumValue:
				v.Value = my.inputKeys(v.Value, typ.base()).(string)
			case *ast.Variable:
				name := v.Name.Value
				if old := vars[name]; old != "" && old != typ.String() {
					return fmt.Errorf("conflicting variable types for %s", name)
				}
				if value, ok := values[name]; ok && vars[name] == "" {
					values[name] = my.inputKeys(value, typ.base())
				}
				vars[name] = typ.String()
			case *ast.ObjectValue:
				fields := my[typ.base()].InputFields
				// Multiple comparison operators on one column already form a conjunction.
				if strings.HasSuffix(typ.base(), "Comparison") && len(v.Fields) == 1 && v.Fields[0].Name.Value == "and" {
					if clauses, ok := v.Fields[0].Value.(*ast.ObjectValue); ok && len(clauses.Fields) > 0 {
						v.Fields = clauses.Fields
					}
				}
				for _, item := range v.Fields {
					if row, ok := strings.CutSuffix(typ.base(), "Where"); ok {
						my.columnReference(row, item)
					}
					if typ.base() == "LocationsWhere" && (item.Name.Value == "geom" || item.Name.Value == "boundary") {
						spatialInput(item, fields)
					}
					if pair, ok := item.Value.(*ast.ListValue); ok && len(pair.Values) == 2 && strings.HasSuffix(typ.base(), "OrderBy") {
						direction, _ := pair.Values[1].(*ast.StringValue)
						list, found := inputField(fields, strcase.ToCamel(item.Name.Value)+"List")
						if found && list.Type.Kind == "LIST" && direction != nil && direction.Value == "asc" {
							item.Name = ast.NewName(&ast.Name{Value: list.Name})
							item.Value = pair.Values[0]
						}
					}
					// GraphJin groups JSON sort keys under the JSON column. Flatten
					// only where both the registered member and sort enum exist.
					if child, ok := item.Value.(*ast.ObjectValue); ok && len(child.Fields) == 1 && strings.HasSuffix(typ.base(), "OrderBy") {
						row := strings.TrimSuffix(typ.base(), "OrderBy")
						col, found := inputField(my[row+"Where"].InputFields, item.Name.Value)
						key := child.Fields[0]
						_, registered := inputField(my[col.Type.base()].InputFields, key.Name.Value)
						sort, sortable := inputField(fields, key.Name.Value)
						if found && registered && sortable && sort.Type.base() == "SortDirection" && strings.HasSuffix(col.Type.base(), "Comparison") {
							item.Name = key.Name
							item.Value = key.Value
						}
					}
					if _, null := item.Value.(*ast.NullValue); null && strings.HasSuffix(typ.base(), "Comparison") {
						switch item.Name.Value {
						case "eq", "equals", "neq", "not_equals", "notEquals":
							if _, ok := findField(fields, "isNull"); ok {
								item.Value = ast.NewBooleanValue(&ast.BooleanValue{Value: item.Name.Value == "eq" || item.Name.Value == "equals"})
								item.Name = ast.NewName(&ast.Name{Value: "isNull"})
							}
						}
					}
					f, ok := my.inputMember(fields, item.Name.Value)
					if !ok && strings.HasSuffix(typ.base(), "Where") {
						// An actual column wins. Split only at a registered JSON member.
						for i, ch := range item.Name.Value {
							if ch != '_' {
								continue
							}
							col, found := findField(fields, strcase.ToCamel(item.Name.Value[:i]))
							if !found {
								continue
							}
							members := my[col.Type.base()].InputFields
							key, found := findField(members, strcase.ToCamel(item.Name.Value[i+1:]))
							if _, jsonField := findField(members, "hasAny"); jsonField && found && strings.HasSuffix(key.Type.base(), "Comparison") {
								f, ok = col, true
								item.Value = ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: key.Name}), Value: item.Value})}})
								break
							}
						}
					}
					if !ok && strings.HasSuffix(typ.base(), "OrderBy") {
						name := my.relationInput(strings.TrimSuffix(typ.base(), "OrderBy"), item.Name.Value, fields)
						f, ok = findField(fields, name)
					}
					if ok {
						if (f.Name == "has" || f.Name == "hasAny") && len(my[f.Type.base()].EnumValues) > 0 {
							if list, ok := item.Value.(*ast.ListValue); ok {
								for i, value := range list.Values {
									if key, ok := value.(*ast.StringValue); ok {
										if field, ok := inputField(my[f.Type.base()].EnumValues, key.Value); ok {
											list.Values[i] = ast.NewEnumValue(&ast.EnumValue{Value: field.Name})
										}
									}
								}
							}
						}
						item.Name = ast.NewName(&ast.Name{Value: f.Name})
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
								op = "isNull"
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
					for _, d := range f.Directives {
						conditionDirective(d, role)
						if (d.Name.Value == "include" || d.Name.Value == "skip") && len(d.Arguments) == 1 && d.Arguments[0].Name.Value == "if" {
							if err := input(d.Arguments[0].Value, typeRef{Kind: "NON_NULL", OfType: &typeRef{Name: "Boolean"}}); err != nil {
								return err
							}
						}
					}
					if parent == "Query" {
						my.aggregateFields(f)
					}
					my.hotProduct(parent, f)
					my.recursiveRelation(parent, f)
					my.columnMeasure(parent, f)
					my.expression(parent, f, op.VariableDefinitions)
					key := f.Name.Value
					field, ok := findField(my[parent].Fields, key)
					if !ok {
						if field, ok = findField(my[parent].Fields, strcase.ToCamel(key)); ok {
							if f.Alias == nil {
								f.Alias = f.Name
							}
							f.Name = ast.NewName(&ast.Name{Value: field.Name})
						}
					}
					if !ok && parent != "Query" && parent != "Subscription" && parent != "Mutation" && f.SelectionSet != nil {
						if field, ok = my.relationField(parent, key); ok {
							if f.Alias == nil {
								f.Alias = ast.NewName(&ast.Name{Value: key})
							}
							f.Name = ast.NewName(&ast.Name{Value: field.Name})
						}
					}
					if !ok {
						continue
					}
					switch parent {
					case "Query", "Subscription":
						objectLimit(f, field)
					case "Mutation":
						my.recursiveInsert(f, field, values)
						my.relatedUpdate(f, field, values)
					}
					for _, arg := range f.Arguments {
						if v, ok := arg.Value.(*ast.Variable); ok && parent == "Mutation" && arg.Name.Value == "update" {
							_, supported := findField(field.Args, "changes")
							if rows, ok := values[v.Name.Value].([]any); ok && supported {
								if vars[v.Name.Value] == "" {
									converted, err := bulkChanges(rows)
									if err != nil {
										return err
									}
									values[v.Name.Value] = converted
								}
								arg.Name = ast.NewName(&ast.Name{Value: "changes"})
							}
						}
						if f.SelectionSet == nil && (arg.Name.Value == "includeIf" || arg.Name.Value == "skipIf") {
							if _, ok := findField(field.Args, "where"); ok {
								if arg.Name.Value == "skipIf" {
									arg.Value = ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: "not"}), Value: arg.Value})}})
								}
								arg.Name = ast.NewName(&ast.Name{Value: "where"})
							}
						}
						if a, ok := findField(field.Args, strcase.ToCamel(arg.Name.Value)); ok {
							arg.Name = ast.NewName(&ast.Name{Value: a.Name})
							if obj, ok := arg.Value.(*ast.ObjectValue); ok && arg.Name.Value == "orderBy" && a.Type.Kind == "LIST" && len(obj.Fields) > 1 {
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
					if parent == "Query" {
						my.expressionOrder(f, field)
					}
				}
			}
			return nil
		}
		root := map[string]string{"query": "Query", "mutation": "Mutation", "subscription": "Subscription"}[op.Operation]
		if pages != nil && (root == "Query" || root == "Subscription") {
			if err := pages.rewrite(op.SelectionSet, root == "Subscription", values, orders); err != nil {
				return "", err
			}
		}
		if err := walk(op.SelectionSet, root); err != nil {
			return "", err
		}
		for _, decl := range op.VariableDefinitions {
			name := decl.Variable.Name.Value
			// Integer literals also fit ID keys and SQLite database numbers.
			// Preserve the declaration's nullability and default value.
			typ := decl.Type
			if required, ok := typ.(*ast.NonNull); ok {
				typ = required.Type
			}
			if named, ok := typ.(*ast.Named); ok {
				target := strings.TrimSuffix(vars[name], "!")
				switch {
				case named.Name.Value == "Int" && (target == "ID" || target == "DatabaseNumber"):
					named.Name.Value = target
				case named.Name.Value == "String" && decl.DefaultValue == nil && (target == "Float" || target == "DatabaseNumber"):
					// Compiler range examples declare String bounds but supply numbers.
					// Leave actual text, missing variables and defaults to GraphQL.
					switch values[name].(type) {
					case int, float64, json.Number:
						named.Name.Value = target
					}
				}
			}
			delete(vars, name)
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

// Only the assertion runner has the upstream request context. A static
// document cannot establish the role. Never read it from query variables.
func conditionDirective(d *ast.Directive, role string) {
	if len(d.Arguments) != 1 {
		return
	}
	name := d.Name.Value
	switch name {
	case "add":
		name = "include"
	case "remove":
		name = "skip"
	case "include", "skip":
	default:
		return
	}
	arg := d.Arguments[0]
	switch arg.Name.Value {
	case "ifRole":
		target, ok := arg.Value.(*ast.StringValue)
		if !ok || role == "" || (target.Value != "anon" && target.Value != "user") {
			return
		}
		arg.Value = ast.NewBooleanValue(&ast.BooleanValue{Value: role == target.Value})
	case "ifVar":
	default:
		return
	}
	d.Name = ast.NewName(&ast.Name{Value: name})
	arg.Name = ast.NewName(&ast.Name{Value: "if"})
}

// Replay implicit traversal only on an advertised self-edge. The engine
// requires a bound. This mapping covers at most 16 hops, never arbitrary depth.
func (my clientSchema) recursiveRelation(parent string, f *ast.Field) {
	if f.SelectionSet == nil || len(f.Arguments) == 0 || !strings.EqualFold(strcase.ToPascal(f.Name.Value), parent) {
		return
	}
	edge, ok := findField(my[parent].Fields, "walk")
	if !ok || edge.Type.base() != parent {
		return
	}
	if _, ok := findField(edge.Args, "direction"); !ok {
		return
	}
	for _, arg := range f.Arguments {
		dir, ok := arg.Value.(*ast.StringValue)
		if arg.Name.Value != "find" || !ok || (dir.Value != "parents" && dir.Value != "children") {
			continue
		}
		if f.Alias == nil {
			f.Alias = f.Name
		}
		f.Name = ast.NewName(&ast.Name{Value: "walk"})
		arg.Name = ast.NewName(&ast.Name{Value: "direction"})
		arg.Value = ast.NewEnumValue(&ast.EnumValue{Value: dir.Value})
		f.Arguments = append(f.Arguments, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: "depth"}), Value: ast.NewIntValue(&ast.IntValue{Value: "16"})}))
		return
	}
}

// Translate pages independently at each paginated level.
func (my pageBridge) rewrite(set *ast.SelectionSet, live bool, vars map[string]any, orders orderPresets) error {
	for _, selection := range set.Selections {
		f, ok := selection.(*ast.Field)
		if !ok || f.SelectionSet == nil || f.Alias != nil {
			continue
		}
		if err := orders.expand(f, vars); err != nil {
			return err
		}
		var first, after, limit, before *ast.Argument
		for _, a := range f.Arguments {
			switch a.Name.Value {
			case "limit":
				limit = a
			case "before":
				before = a
			case "first":
				first = a
			case "after":
				after = a
			}
		}
		backward := !live && limit != nil && before != nil && first == nil && after == nil
		if !backward && (first == nil || after == nil) {
			continue
		}
		key := f.Name.Value
		target := key + "_cursor"
		sibling := slices.ContainsFunc(set.Selections, func(v ast.Selection) bool {
			n, ok := v.(*ast.Field)
			return ok && n.Name.Value == target && n.Alias == nil && len(n.Directives) == 0 && len(n.Arguments) == 0
		})
		if !sibling && !live && !backward {
			continue
		}
		// GraphJin binds page variables by field name. Validate its protocol
		// before translating a missing variable into an optional first page.
		page := after
		if backward {
			page = before
		}
		variable, ok := page.Value.(*ast.Variable)
		if !ok || variable.Name.Value != "cursor" && !strings.HasPrefix(variable.Name.Value, target) {
			return fmt.Errorf("%s.%s requires $cursor or a variable prefixed with $%s", key, page.Name.Value, target)
		}
		if !backward {
			if vars[variable.Name.Value] == "" {
				vars[variable.Name.Value] = nil
			}
			first.Name = ast.NewName(&ast.Name{Value: "limit"})
		}
		if live {
			f.Arguments = append(f.Arguments, ast.NewArgument(&ast.Argument{Name: ast.NewName(&ast.Name{Value: "follow"}), Value: ast.NewBooleanValue(&ast.BooleanValue{Value: true})}))
		}
		if strings.Contains(printer.Print(f.SelectionSet).(string), bridgeCursor) {
			return fmt.Errorf("reserved bridge alias")
		}
		f.SelectionSet.Selections = append(f.SelectionSet.Selections, ast.NewField(&ast.Field{Alias: ast.NewName(&ast.Name{Value: bridgeCursor}), Name: ast.NewName(&ast.Name{Value: "cursor"})}))
		children := pageBridge{}
		if err := children.rewrite(f.SelectionSet, false, vars, nil); err != nil {
			return err
		}
		my[key] = children
	}
	if len(my) > 0 {
		set.Selections = slices.DeleteFunc(set.Selections, func(v ast.Selection) bool {
			f, ok := v.(*ast.Field)
			if !ok || f.Alias != nil {
				return false
			}
			k, ok := strings.CutSuffix(f.Name.Value, "_cursor")
			return ok && my[k] != nil && len(f.Arguments) == 0 && len(f.Directives) == 0
		})
	}
	return nil
}

// Expand only complete selections. Never drop nodes, directives or unsupported
// metrics to make a wrapper appear to work.
func (my clientSchema) aggregateFields(f *ast.Field) {
	name, ok := strings.CutSuffix(f.Name.Value, "_aggregate")
	if !ok || f.SelectionSet == nil {
		return
	}
	roots := my["Query"].Fields
	if _, exists := findField(roots, f.Name.Value); exists {
		return
	}
	root, ok := findField(roots, strcase.ToCamel(name))
	if !ok {
		return
	}
	fields := my[root.Type.base()].Fields
	set := f.SelectionSet
	if len(set.Selections) == 1 {
		if group, ok := set.Selections[0].(*ast.Field); ok && group.Name.Value == "aggregate" && group.Alias == nil && len(group.Arguments)+len(group.Directives) == 0 && group.SelectionSet != nil {
			set = group.SelectionSet
		}
	}
	flat := ast.NewSelectionSet(&ast.SelectionSet{})
	for _, sel := range set.Selections {
		op, ok := sel.(*ast.Field)
		if !ok || len(op.Arguments) != 0 {
			return
		}
		switch op.Name.Value {
		case "count":
			if _, ok := findField(fields, "countRows"); !ok || op.SelectionSet != nil {
				return
			}
			count := *op
			if count.Alias == nil {
				count.Alias = count.Name
			}
			count.Name = ast.NewName(&ast.Name{Value: "countRows"})
			flat.Selections = append(flat.Selections, &count)
		case "sum", "avg", "min", "max":
			if op.SelectionSet == nil || op.Alias != nil || len(op.Directives) != 0 {
				return
			}
			for _, column := range op.SelectionSet.Selections {
				leaf, ok := column.(*ast.Field)
				if !ok || leaf.Alias != nil || len(leaf.Arguments)+len(leaf.Directives) > 0 || leaf.SelectionSet != nil {
					return
				}
				key := op.Name.Value + "_" + leaf.Name.Value
				if _, ok := findField(fields, strcase.ToCamel(key)); !ok {
					return
				}
				flat.Selections = append(flat.Selections, ast.NewField(&ast.Field{Name: ast.NewName(&ast.Name{Value: key})}))
			}
		default:
			return
		}
	}
	if f.Alias == nil {
		f.Alias = f.Name
	}
	f.Name = ast.NewName(&ast.Name{Value: root.Name})
	f.SelectionSet = flat
}

// An aggregate column argument is an enum, never an arbitrary expression.
func (my clientSchema) columnMeasure(row string, f *ast.Field) {
	if len(f.Arguments) != 1 || f.Arguments[0].Name.Value != "column" || f.SelectionSet != nil {
		return
	}
	switch f.Name.Value {
	case "count", "sum", "avg", "min", "max", "stddev_pop", "stddev_samp", "var_pop", "var_samp":
	default:
		return
	}
	var column string
	switch v := f.Arguments[0].Value.(type) {
	case *ast.EnumValue:
		column = v.Value
	case *ast.StringValue:
		// A literal must name a real public column. Never normalize arbitrary text into a metric.
		field, ok := findField(my[row].Fields, strcase.ToCamel(v.Value))
		if !ok || v.Value != field.Name && v.Value != strcase.ToSnake(field.Name) {
			return
		}
		column = field.Name
	default:
		return
	}
	metric, ok := findField(my[row].Fields, strcase.ToCamel(f.Name.Value+"_"+column))
	if !ok {
		return
	}
	if f.Alias == nil {
		f.Alias = f.Name
	}
	f.Name = ast.NewName(&ast.Name{Value: metric.Name})
	f.Arguments = nil
}

// Resolve an ORDER BY expression alias only after walking its selection.
// Never replace a real sort column or infer which of two expressions to use.
func (my clientSchema) expressionOrder(f *ast.Field, field schemaField) {
	if f.SelectionSet == nil {
		return
	}
	var alias string
	for _, sel := range f.SelectionSet.Selections {
		if item, ok := sel.(*ast.Field); ok && item.Name.Value == "aggregate" {
			if alias != "" || item.Alias == nil {
				return
			}
			alias = item.Alias.Value
		}
	}
	if alias == "" {
		return
	}
	order, ok := findField(field.Args, "orderBy")
	if !ok {
		return
	}
	inputs := my[order.Type.base()].InputFields
	if _, ok := findField(inputs, "aggregate"); !ok {
		return
	}
	if _, ok := inputField(inputs, alias); ok {
		return
	}
	for _, arg := range f.Arguments {
		if arg.Name.Value != "orderBy" {
			continue
		}
		if obj, ok := arg.Value.(*ast.ObjectValue); ok && len(obj.Fields) == 1 && obj.Fields[0].Name.Value == alias {
			obj.Fields[0].Name = ast.NewName(&ast.Name{Value: "aggregate"})
		}
	}
}

// Use the registered member of this column, never another field with the same spelling.
func (my clientSchema) jsonNumber(row string, v ast.Value) ast.Value {
	member := objectValues(v, "col", "path")
	col, ok := member["col"].(*ast.EnumValue)
	path, list := member["path"].(*ast.ListValue)
	if !ok || !list || len(path.Values) == 0 {
		return nil
	}
	parts := make([]string, len(path.Values))
	for i, x := range path.Values {
		key, ok := x.(*ast.EnumValue)
		if !ok {
			return nil
		}
		parts[i] = key.Value
	}
	column, ok := inputField(my[row+"Where"].InputFields, col.Value)
	if !ok || !strings.HasSuffix(column.Type.base(), "Comparison") {
		return nil
	}
	name, ok := inputField(my[column.Type.base()].InputFields, strcase.ToCamel(strings.Join(parts, "_")))
	if !ok {
		return nil
	}
	if _, ok = findField(my[row+"NumberColumn"].EnumValues, name.Name); !ok {
		return nil
	}
	return wrapInput("column", ast.NewEnumValue(&ast.EnumValue{Value: name.Name}))
}

func objectValues(v ast.Value, names ...string) map[string]ast.Value {
	o, ok := v.(*ast.ObjectValue)
	if !ok || len(o.Fields) != len(names) {
		return nil
	}
	out := map[string]ast.Value{}
	for _, f := range o.Fields {
		out[f.Name.Value] = f.Value
	}
	for _, name := range names {
		if out[name] == nil {
			return nil
		}
	}
	return out
}

// Resolve a table reference only when the operation advertises one matching link.
func (my clientSchema) relationInput(row, target string, inputs []schemaField) string {
	name := ""
	typ := strcase.ToPascal(target)
	for _, link := range inputs {
		field, ok := findField(my[row].Fields, link.Name)
		if ok && field.Type.base() == typ {
			if name != "" {
				return ""
			}
			name = link.Name
		}
	}
	return name
}

func wrapInput(key string, v ast.Value) ast.Value {
	return ast.NewObjectValue(&ast.ObjectValue{Fields: []*ast.ObjectField{ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: key}), Value: v})}})
}

// Only convert a literal column path when the live schema exposes the
// operation, the right column and (for a hop) exactly one matching relation.
func (my clientSchema) columnReference(row string, item *ast.ObjectField) {
	obj, ok := item.Value.(*ast.ObjectValue)
	if !ok || len(obj.Fields) != 1 {
		return
	}
	test := obj.Fields[0]
	path, ok := objectValues(test.Value, "col")["col"].(*ast.StringValue)
	if !ok {
		return
	}
	compare, _ := findField(my[row+"Where"].InputFields, "compare")
	left, ok := inputField(my[compare.Type.base()].InputFields, item.Name.Value)
	if !ok {
		return
	}
	ops := my[left.Type.base()].InputFields
	name, link := path.Value, ""
	if target, col, hop := strings.Cut(name, "."); hop {
		via, _ := findField(ops, "via")
		links := my[via.Type.base()].InputFields
		link = my.relationInput(row, target, links)
		field, ok := findField(links, link)
		if !ok {
			return
		}
		ops = my[field.Type.base()].InputFields
		name = col
	}
	op, _ := inputField(ops, test.Name.Value)
	right, ok := findField(my[op.Type.base()].EnumValues, strcase.ToCamel(name))
	if !ok {
		return
	}
	v := wrapInput(op.Name, ast.NewEnumValue(&ast.EnumValue{Value: right.Name}))
	if link != "" {
		v = wrapInput("via", wrapInput(link, v))
	}
	item.Name = ast.NewName(&ast.Name{Value: "compare"})
	item.Value = wrapInput(left.Name, v)
}

// Preserve quoted strings and comments when parsing GraphJin's bare table.column.
var expressionTokens = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|#[^\n\r]*|\b[A-Za-z_]\w*\.[A-Za-z_]\w*\b`)

// Only the test adapter infers GraphJin's unqualified path. An ambiguous
// shortest path must fail instead of picking an arbitrary association.
func (my clientSchema) numberPath(row, target string) []string {
	type step struct {
		table string
		path  []string
	}
	frontier := []step{{table: row}}
	for range 3 {
		var next []step
		var found []string
		for _, s := range frontier {
			for _, field := range my[s.table+"RelatedNumber"].InputFields {
				table := strings.TrimSuffix(field.Type.base(), "NumberRef")
				path := append(slices.Clone(s.path), field.Name)
				if table == target {
					if found != nil {
						return nil
					}
					found = path
				} else {
					next = append(next, step{table, path})
				}
			}
		}
		if found != nil {
			return found
		}
		frontier = next
	}
	return nil
}

func (my clientSchema) expression(row string, f *ast.Field, declarations []*ast.VariableDefinition) {
	if len(f.Arguments) != 1 || f.Arguments[0].Name.Value != "expr" {
		return
	}
	if _, ok := findField(my[row].Fields, "aggregate"); !ok {
		return
	}
	operand := func(table, field string) ast.Value {
		name := strcase.ToCamel(field)
		key := "column"
		if _, ok := findField(my[table+"AttributeColumn"].EnumValues, name); ok {
			key = "attribute"
		}
		return wrapInput(key, ast.NewEnumValue(&ast.EnumValue{Value: name}))
	}
	var convert func(ast.Value) ast.Value
	convert = func(v ast.Value) ast.Value {
		switch x := v.(type) {
		case *ast.Variable:
			for _, decl := range declarations {
				if decl.Variable.Name.Value == x.Name.Value {
					switch strings.TrimSuffix(printer.Print(decl.Type).(string), "!") {
					case "Boolean":
						return wrapInput("boolean", v)
					case "String":
						return wrapInput("text", v)
					}
				}
			}
			return wrapInput("value", v)
		case *ast.BooleanValue:
			return wrapInput("boolean", v)
		case *ast.IntValue, *ast.FloatValue:
			return wrapInput("value", v)
		case *ast.EnumValue:
			return operand(row, x.Value)
		case *ast.StringValue:
			target, col, remote := strings.Cut(x.Value, ".")
			var path []string
			if remote {
				path = my.numberPath(row, strcase.ToPascal(target))
				if path == nil {
					return v
				}
			} else {
				col = x.Value
				target = row
			}
			ref := operand(strcase.ToPascal(target), col)
			for _, name := range slices.Backward(path) {
				ref = wrapInput("related", wrapInput(name, ref))
			}
			return ref
		case *ast.ListValue:
			for i, item := range x.Values {
				x.Values[i] = convert(item)
			}
		case *ast.ObjectValue:
			for _, item := range x.Fields {
				switch item.Name.Value {
				case "when":
					continue // A normal row predicate, not an arithmetic operand.
				case "col":
					if _, ok := item.Value.(*ast.StringValue); ok && len(x.Fields) == 1 {
						return convert(item.Value)
					}
				case "json":
					if len(x.Fields) == 1 {
						if ref := my.jsonNumber(row, item.Value); ref != nil {
							return ref
						}
					}
					return v
				case "cast":
					cast := objectValues(item.Value, "expr", "as")
					target, ok := cast["as"].(*ast.StringValue)
					if !ok {
						return v
					}
					name := target.Value
					switch name {
					case "numeric":
						name = "decimal"
					case "bool":
						name = "boolean"
					case "varchar":
						name = "text"
					case "int":
						name = "integer"
					case "double precision", "float":
						name = "double"
					}
					for _, part := range item.Value.(*ast.ObjectValue).Fields {
						if part.Name.Value == "as" {
							part.Value = ast.NewEnumValue(&ast.EnumValue{Value: name})
						} else {
							part.Value = convert(part.Value)
						}
					}
					continue
				case "nullif":
					item.Name = ast.NewName(&ast.Name{Value: "nullIf"})
				case "str":
					item.Name = ast.NewName(&ast.Name{Value: "text"})
					continue
				case "var":
					switch name := item.Value.(type) {
					case *ast.Variable:
						return convert(name)
					case *ast.StringValue:
						return convert(variableRef(name.Value))
					case *ast.EnumValue:
						return convert(variableRef(name.Value))
					}
					return v
				case "num":
					item.Name = ast.NewName(&ast.Name{Value: "value"})
					continue
				}
				item.Value = convert(item.Value)
			}
		}
		return v
	}
	arg := f.Arguments[0]
	switch f.Name.Value {
	case "sum", "avg", "min", "max", "count":
		arg.Value = wrapInput(f.Name.Value, convert(arg.Value))
	default:
		arg.Value = convert(arg.Value)
	}
	if f.Alias == nil {
		f.Alias = f.Name
	}
	f.Name = ast.NewName(&ast.Name{Value: "aggregate"})
}

// Only the fixture's configured geometry can be translated. Never substitute
// a bounding box for a non-rectangular polygon.
func spatialInput(item *ast.ObjectField, fields []schemaField) {
	set := func(op string, keys []string, values ...ast.Value) {
		if _, ok := findField(fields, op); !ok {
			return
		}
		input := ast.NewObjectValue(&ast.ObjectValue{})
		for i, key := range keys {
			input.Fields = append(input.Fields, ast.NewObjectField(&ast.ObjectField{Name: ast.NewName(&ast.Name{Value: key}), Value: values[i]}))
		}
		item.Name = ast.NewName(&ast.Name{Value: op})
		item.Value = input
	}
	if object, ok := item.Value.(*ast.ObjectValue); ok && len(object.Fields) == 1 {
		arg := object.Fields[0]
		field := polygonOperator(fields, arg)
		if _, ok := findField(fields, field); field != "" && ok {
			if translated := polygonOperand(arg.Value); translated != nil {
				item.Name = ast.NewName(&ast.Name{Value: field})
				item.Value = translated
			}
			return
		}
	}
	if item.Name.Value != "geom" {
		return
	}
	near := func(point, distance ast.Value) {
		if pt, ok := point.(*ast.ListValue); ok && len(pt.Values) == 2 {
			set("near", []string{"longitude", "latitude", "meters"}, pt.Values[0], pt.Values[1], distance)
		}
	}
	if raw := objectValues(item.Value, "near"); raw != nil {
		args := objectValues(raw["near"], "point", "maxDistance")
		near(args["point"], args["maxDistance"])
		return
	}
	if raw := objectValues(item.Value, "st_dwithin"); raw != nil {
		v := raw["st_dwithin"]
		args := objectValues(v, "point", "distance")
		if with := objectValues(v, "point", "distance", "unit"); with != nil {
			unit, ok := with["unit"].(*ast.StringValue)
			miles, err := strconv.ParseFloat(printer.Print(with["distance"]).(string), 64)
			if !ok || unit.Value != "miles" || err != nil {
				return
			}
			args = with
			args["distance"] = ast.NewFloatValue(&ast.FloatValue{Value: fmt.Sprint(miles * 1609.344)})
		} else if with := objectValues(v, "point", "distance", "srid"); with != nil {
			srid, ok := with["srid"].(*ast.IntValue)
			if !ok || srid.Value != "4326" {
				return
			}
			args = with
		}
		near(args["point"], args["distance"])
		return
	}
	raw := objectValues(item.Value, "st_within")
	if raw == nil {
		return
	}
	ring, ok := objectValues(raw["st_within"], "polygon")["polygon"].(*ast.ListValue)
	if !ok || len(ring.Values) != 5 {
		return
	}
	var pts [5][]float64
	if json.Unmarshal([]byte(printer.Print(ring).(string)), &pts) != nil {
		return
	}
	for _, pt := range pts {
		if len(pt) != 2 {
			return
		}
	}
	if !slices.Equal(pts[0], pts[4]) {
		return
	}
	for i := range 4 {
		a, b, c := pts[i], pts[i+1], pts[(i+2)%4]
		if (a[0] == b[0]) == (a[1] == b[1]) || a[0] == c[0] || a[1] == c[1] {
			return
		}
	}
	a, b := pts[0], pts[2]
	num := func(n float64) ast.Value { return ast.NewFloatValue(&ast.FloatValue{Value: fmt.Sprint(n)}) }
	set("inside", []string{"west", "south", "east", "north"}, num(min(a[0], b[0])), num(min(a[1], b[1])), num(max(a[0], b[0])), num(max(a[1], b[1])))
}

// Resolve only the pinned function signature. A column reference and a
// positional value have different meanings even when their IDs coincide.
func (my clientSchema) hotProduct(parent string, f *ast.Field) {
	if parent != "Products" || f.Name.Value != "is_hot_product" {
		return
	}
	for i, arg := range f.Arguments {
		obj, ok := arg.Value.(*ast.ObjectValue)
		if arg.Name.Value != "args" || !ok || len(obj.Fields) != 1 {
			continue
		}
		param := obj.Fields[0]
		if col, ok := param.Value.(*ast.EnumValue); ok && col.Value == "id" && param.Name.Value == "id" {
			if _, found := findField(my[parent].Fields, "isHotProduct"); found {
				f.Arguments = append(f.Arguments[:i], f.Arguments[i+1:]...)
			}
		} else if param.Name.Value == "a0" {
			target, _ := findField(my[parent].Fields, "hotById")
			if _, found := findField(target.Args, "productId"); found {
				if f.Alias == nil {
					f.Alias = f.Name
				}
				f.Name = ast.NewName(&ast.Name{Value: target.Name})
				arg.Name = ast.NewName(&ast.Name{Value: "productId"})
				arg.Value = param.Value
			}
		}
		return
	}
}
