package gql2sql

import (
	"cmp"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/maphash"
	"maps"
	"math"
	"reflect"
	"slices"
	"strings"
	"sync"

	"gitee.com/ichaly/gql2sql/internal/querylimit"
	gql "github.com/gql-go/graphql"
	"github.com/gql-go/graphql/gqlerrors"
	"github.com/gql-go/graphql/language/ast"
	"github.com/gql-go/graphql/language/parser"
	"github.com/gql-go/graphql/language/visitor"
)

func failure(message string) *gql.Result {
	return &gql.Result{Errors: []gqlerrors.FormattedError{{Message: message}}}
}

// The queue remembers evictions by hash only. A hit still requires exact text.
var documentSeed = maphash.MakeSeed()

func documentKey(doc string) uint64 { return maphash.String(documentSeed, doc) }

// The validated document and its plans share the engine's bounded AST cache.
// Only names selected from this document can reach plan.
type preparedDocument struct {
	*ast.Document
	text     string
	defaults *preparedDocument // validated variant with no variables supplied
	plans    sync.Map          // operation name -> *gql.Plan
}

func (my *preparedDocument) plan(schema *gql.Schema, name string) (*gql.Plan, error) {
	if cached, ok := my.plans.Load(name); ok {
		return cached.(*gql.Plan), nil
	}
	// Retain the schema alone, not the WithDocuments view that planned it.
	snapshot := *schema
	plan, err := gql.PlanQuery(&snapshot, my.Document, name)
	if err != nil {
		return nil, err
	}
	actual, _ := my.plans.LoadOrStore(name, plan)
	return actual.(*gql.Plan), nil
}

// The selected operation belongs to this request, never to the document cache.
// WebSocket selects it before dispatch. Go and HTTP select it on execution.
type operationRequest struct {
	Query     string         `json:"query"`
	Operation string         `json:"operationName"`
	Variables map[string]any `json:"variables"`

	doc                  *preparedDocument
	op                   *ast.OperationDefinition
	unregistered         bool
	management, business int
}

func (my *operationRequest) control() bool { return my.management > 0 && my.business == 0 }

func (my *Engine) selectOperation(req *operationRequest, expected string) *gql.Result {
	if my.lifetime.Err() != nil {
		return failure(retiredMessage)
	}
	if req.op != nil {
		return nil
	}
	doc := req.Query
	if doc == "" && req.Operation != "" {
		doc = my.named[req.Operation]
	}
	req.unregistered = len(my.documents) > 0 && !my.documents[doc]
	if req.unregistered && !my.managed {
		return failure("unregistered document")
	}
	parsed, errs := my.prepare(doc)
	if len(errs) > 0 {
		return &gql.Result{Errors: errs}
	}
	op, err := operation(parsed.Document, req.Operation)
	if err != nil {
		return failure(cmp.Or(expected, err.Error()))
	}
	req.doc, req.op = parsed, op
	if my.managed && (req.unregistered || op.Operation != ast.OperationTypeQuery) {
		req.management, req.business = rootKinds(parsed.Document, op, ManagementField)
	}
	return nil
}

func operation(doc *ast.Document, name string) (*ast.OperationDefinition, error) {
	var found *ast.OperationDefinition
	for _, def := range doc.Definitions {
		op, ok := def.(*ast.OperationDefinition)
		if !ok || name != "" && (op.Name == nil || op.Name.Value != name) {
			continue
		}
		if found != nil {
			return nil, errors.New("operation name required")
		}
		found = op
	}
	if found == nil {
		return nil, errors.New("unknown operation")
	}
	return found, nil
}

func parseDocument(text string) (*ast.Document, error) {
	source, err := querylimit.Prepare(text)
	if err != nil {
		return nil, err
	}
	doc, err := parser.Parse(parser.ParseParams{Source: source})
	if err != nil {
		return nil, err
	}
	return doc, budget(doc)
}

func fragmentSets(doc *ast.Document) map[string]*ast.SelectionSet {
	fragments := map[string]*ast.SelectionSet{}
	for _, d := range doc.Definitions {
		if f, ok := d.(*ast.FragmentDefinition); ok {
			fragments[f.Name.Value] = f.SelectionSet
		}
	}
	return fragments
}

// Count expanded selections before validation, including introspection and
// fragments, so validation and execution share a bounded input contract.
func budget(doc *ast.Document) error {
	fragments := fragmentSets(doc)
	remaining := querylimit.Selections
	var root string
	var walk func(*ast.SelectionSet, int, bool) error
	walk = func(set *ast.SelectionSet, depth int, subscriptionRoot bool) error {
		if set == nil {
			return nil
		}
		if depth > 24 {
			return errors.New("selection depth exceeds 24")
		}
		for _, sel := range set.Selections {
			remaining--
			if remaining < 0 {
				return errors.New("too many selections")
			}
			var child *ast.SelectionSet
			var directives []*ast.Directive
			childRoot := subscriptionRoot
			switch n := sel.(type) {
			case *ast.Field:
				child, directives, childRoot = n.SelectionSet, n.Directives, false
				if subscriptionRoot {
					if strings.HasPrefix(n.Name.Value, "__") {
						return errors.New("subscription root cannot be an introspection field")
					}
					name := responseName(n)
					if root != "" && root != name {
						return errors.New("subscription requires one root field")
					}
					root = name
				}
			case *ast.FragmentSpread:
				child, directives = fragments[n.Name.Value], n.Directives
			case *ast.InlineFragment:
				child, directives = n.SelectionSet, n.Directives
			}
			if subscriptionRoot {
				for _, d := range directives {
					if d.Name.Value == "skip" || d.Name.Value == "include" {
						return errors.New("conditional directives are invalid at the subscription root")
					}
				}
			}
			if err := walk(child, depth+1, childRoot); err != nil {
				return err
			}
		}
		return nil
	}
	for _, d := range doc.Definitions {
		op, operation := d.(*ast.OperationDefinition)
		if _, fragment := d.(*ast.FragmentDefinition); !operation && !fragment {
			return errors.New("expected executable document")
		}
		root = ""
		if err := walk(d.(ast.Definition).GetSelectionSet(), 1, operation && op.Operation == ast.OperationTypeSubscription); err != nil {
			return err
		}
	}
	return nil
}

// gql-go rejects T! with a default and applies nullable defaults even to an
// explicit null. For missing values its validator treats T = value as T!.
// Copy only the affected branch, keeping cached documents request-independent.
func (my *preparedDocument) variableDefaults(vars map[string]any) *preparedDocument {
	if len(vars) == 0 && my.defaults != nil {
		return my.defaults
	}
	doc := my.Document
	out := my
	for i, def := range doc.Definitions {
		op, ok := def.(*ast.OperationDefinition)
		if !ok {
			continue
		}
		next := op
		for j, v := range op.VariableDefinitions {
			if v.DefaultValue == nil {
				continue
			}
			value, given := vars[v.Variable.Name.Value]
			modified := *v
			typ, required := v.Type.(*ast.NonNull)
			_, null := v.DefaultValue.(*ast.NullValue)
			switch {
			case given && value == nil:
				modified.DefaultValue = nil
			case !given && required && !null:
				modified.Type = typ.Type
			default:
				continue
			}
			if out == my {
				out = &preparedDocument{Document: new(*doc)}
				out.Definitions = slices.Clone(doc.Definitions)
			}
			if next == op {
				next = new(*op)
				next.VariableDefinitions = slices.Clone(op.VariableDefinitions)
				out.Definitions[i] = next
			}
			next.VariableDefinitions[j] = &modified
		}
	}
	return out
}

// graphql-go accepts numbers as strings and booleans as integers in variables.
// Reject those conversions before values reach predicates or write inputs.
func (my *Engine) validateVariables(op *ast.OperationDefinition, vars map[string]any) error {
	for _, def := range op.VariableDefinitions {
		name := def.Variable.Name.Value
		if !my.validInput(def.Type, vars[name]) {
			return fmt.Errorf("invalid scalar value in $%s", name)
		}
	}
	return nil
}

// Variable declarations use AST nodes, nested input fields use schema types.
func (my *Engine) validInput(typ, v any) bool {
	if v == nil {
		return true
	}
	var elem any
	switch t := typ.(type) {
	case *ast.NonNull:
		return my.validInput(t.Type, v)
	case *ast.List:
		elem = t.Type
	case *ast.Named:
		return my.validInput(my.schema.Type(t.Name.Value), v)
	case *gql.NonNull:
		return my.validInput(t.OfType, v)
	case *gql.List:
		elem = t.OfType
	case *gql.InputObject:
		obj, ok := v.(map[string]any)
		if !ok {
			return false
		}
		fields := t.Fields()
		for name, value := range obj {
			if f := fields[name]; f != nil && !my.validInput(f.Type, value) {
				return false
			}
		}
	case *gql.Scalar:
		switch t {
		case gql.Boolean:
			_, ok := v.(bool)
			return ok
		case gql.String:
			_, ok := v.(string)
			return ok
		case gql.ID, gql.Int, gql.Float:
			var n float64
			switch x := v.(type) {
			case string:
				return t == gql.ID
			case json.Number:
				// ID.ParseValue stringifies arbitrary Go values. Keep the
				// original integer token, including IDs wider than uint64.
				if t != gql.ID {
					return true
				}
				digits := strings.TrimPrefix(string(x), "-")
				return digits != "" && (len(digits) == 1 || digits[0] != '0') && strings.TrimLeft(digits, "0123456789") == ""
			case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
				return true
			case float64:
				n = x
			case float32:
				n = float64(x)
			default:
				return false
			}
			if t == gql.Int {
				return float64(int32(n)) == n
			}
			return !math.IsNaN(n) && !math.IsInf(n, 0) && (t != gql.ID || math.Trunc(n) == n)
		}
	}
	if elem != nil {
		list := reflect.ValueOf(v)
		if list.Kind() != reflect.Slice {
			return my.validInput(elem, v)
		}
		for i := range list.Len() {
			if !my.validInput(elem, list.Index(i).Interface()) {
				return false
			}
		}
	}
	return true
}

// Remember only a single schema error, never the rejected source, arguments,
// response objects or request identity. Keep failed documents out of parsed.
type fieldIssue struct {
	start, remaining  int
	original, message string
	fields            []string
}

func (my *Engine) validateDocument(doc string, parsed *ast.Document) []gqlerrors.FormattedError {
	key := sha256.Sum256([]byte(doc))
	if issue, ok := my.rejected.Get(key); ok {
		// Reattach the field from this parse so callers own the entire error,
		// including the original AST and source locations.
		var field *ast.Field
		visitor.Visit(parsed, &visitor.VisitorOptions{ShareAncestors: true, Enter: func(p visitor.VisitFuncParams) (string, any) {
			if f, ok := p.Node.(*ast.Field); ok && f.Loc != nil && f.Loc.Start == issue.start {
				field = f
				return visitor.ActionBreak, nil
			}
			return visitor.ActionNoChange, nil
		}}, nil)
		if field != nil {
			r := gqlerrors.FormatError(gqlerrors.NewError(issue.original, []ast.Node{field}, "", nil, nil, nil))
			r.Message = issue.message
			if issue.fields != nil {
				r.Extensions = fieldChoices(slices.Clone(issue.fields), issue.remaining)
			}
			return []gqlerrors.FormattedError{r}
		}
	}
	issues := gql.ValidateDocument(&my.schema, parsed, nil).Errors
	if len(issues) == 0 {
		return nil
	}
	first := &issues[0]
	my.validationHint(parsed, first)
	if len(issues) != 1 || len(first.Message) > 4096 || !strings.HasPrefix(first.Message, `Cannot query field "`) {
		return issues
	}
	original, ok := first.OriginalError().(*gqlerrors.Error)
	if !ok || len(original.Nodes) != 1 {
		return issues
	}
	if field, ok := original.Nodes[0].(*ast.Field); ok && field.Loc != nil {
		fields, _ := first.Extensions["availableFields"].([]string)
		remaining, _ := first.Extensions["remaining"].(int)
		my.rejected.Add(key, fieldIssue{field.Loc.Start, remaining, original.Message, first.Message, slices.Clone(fields)})
	}
	return issues
}

func fieldChoices(names []string, remaining int) map[string]any {
	return map[string]any{"availableFields": names, "remaining": remaining}
}

// Preserve the validator's message, location and spelling suggestions.
func (my *Engine) validationHint(doc *ast.Document, issue *gqlerrors.FormattedError) {
	if my.managed || issue.Extensions != nil {
		return
	}
	if strings.HasPrefix(issue.Message, `Argument "`) {
		if err, ok := issue.OriginalError().(*gqlerrors.Error); ok && len(err.Nodes) == 1 {
			if strings.Contains(issue.Message, `": Unknown field.`) {
				my.inputHint(doc, issue, err.Nodes[0])
			} else if strings.HasPrefix(issue.Message, `Argument "where" has invalid value `) {
				comparisonHint(issue, err.Nodes[0])
			}
		}
		return
	}
	text, ok := strings.CutPrefix(issue.Message, `Cannot query field "`)
	if !ok {
		return
	}
	field, name, ok := strings.Cut(text, `" on type "`)
	if !ok {
		return
	}
	name, _, suggested := strings.Cut(name, " Did you mean ")
	name, ok = strings.CutSuffix(name, `".`)
	if !ok || strings.HasPrefix(name, "__") || suggested && (name != "Query" || len(field) < 3) {
		return
	}
	obj, ok := my.schema.Type(name).(*gql.Object)
	if !ok {
		return
	}
	fields := obj.Fields()
	choices := make([]string, 0, len(fields))
	partial := ""
	matches := 0
	lower := strings.ToLower(field)
	for candidate := range fields {
		choices = append(choices, candidate)
		if matches < 2 && len(lower) >= 3 && strings.Contains(strings.ToLower(candidate), lower) {
			matches++
			partial = candidate
		}
	}
	if suggested && matches < 2 {
		return
	}
	if matches == 1 {
		issue.Message += fmt.Sprintf(" Did you mean %q?", partial)
	} else if len(choices) > 0 {
		issue.Extensions = publicChoices(choices)
	}
}

func publicChoices(names []string) map[string]any {
	slices.Sort(names)
	n := min(len(names), 24)
	return fieldChoices(names[:n], len(names)-n)
}

// Only inspect the failing argument. The input type, including nested
// insert rows and patches, can expose fewer fields than the output object.
func (my *Engine) inputHint(doc *ast.Document, issue *gqlerrors.FormattedError, target ast.Node) {
	info := gql.NewTypeInfo(&gql.TypeInfoConfig{Schema: &my.schema})
	v := visitor.VisitWithTypeInfo(info, &visitor.VisitorOptions{Enter: func(p visitor.VisitFuncParams) (string, any) {
		obj, ok := p.Node.(*ast.ObjectValue)
		if !ok || obj != target && p.Parent != target && !slices.Contains(p.Ancestors, target) {
			return visitor.ActionNoChange, nil
		}
		input, ok := gql.GetNamed(info.InputType()).(*gql.InputObject)
		if !ok {
			return visitor.ActionNoChange, nil
		}
		fields := input.Fields()
		for _, f := range obj.Fields {
			if fields[f.Name.Value] == nil {
				issue.Extensions = publicChoices(slices.Collect(maps.Keys(fields)))
				return visitor.ActionBreak, nil
			}
		}
		return visitor.ActionNoChange, nil
	}})
	v.ShareAncestors = true
	visitor.Visit(doc, v, nil)
}

// A comparison takes the returned scalar, not an aggregate expression.
// Inspect only the rejected where literal. Never infer an aggregate field
// name: a schema may expose the value via ordering instead of a measure.
func comparisonHint(issue *gqlerrors.FormattedError, target ast.Node) {
	visitor.Visit(target, &visitor.VisitorOptions{ShareAncestors: true, Enter: func(p visitor.VisitFuncParams) (string, any) {
		op, ok := p.Node.(*ast.ObjectField)
		if !ok {
			return visitor.ActionNoChange, nil
		}
		obj, ok := op.Value.(*ast.ObjectValue)
		if !ok || len(obj.Fields) != 1 || !slices.ContainsFunc(orderedOps, func(c comparison) bool { return c.name == op.Name.Value }) {
			return visitor.ActionNoChange, nil
		}
		expr := obj.Fields[0]
		agg := strings.ToLower(expr.Name.Value)
		switch agg {
		case "min", "max", "sum", "avg", "count":
		default:
			return visitor.ActionNoChange, nil
		}
		switch expr.Value.(type) {
		case *ast.EnumValue, *ast.StringValue:
			field := expr.Value.GetValue().(string)
			if publicField(field) && strings.Contains(issue.Message, `In field "`+op.Name.Value+`": Expected type`) {
				issue.Extensions = map[string]any{"hint": fmt.Sprintf("Query %s of %s first, then pass the returned scalar to %s.", agg, field, op.Name.Value)}
				return visitor.ActionBreak, nil
			}
		}
		return visitor.ActionNoChange, nil
	}}, nil)
}
