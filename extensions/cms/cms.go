package cms

import (
	"context"
	"fmt"
	"maps"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// Defaults returns the caller’s saved view per public collection name.
type Defaults func(context.Context, engine.Runner, []string) (map[string]string, error)

// Label supplies optional display hints. Fields names physical columns or explicitly selected computed fields.
type Label struct {
	Zh, En, Control string
	Options         []string
}

// Transition exposes a named, policy-checked action for one source state.
// The engine checks the source state and all row predicates in the same update.
type Transition struct{ Name, From, To, Zh, En string }
type Collection struct {
	Zh, En, Display                           string
	Fields                                    map[string]Label
	StateField, EditableState, PublishedValue string
	Transitions                               []Transition
	// AfterTransition runs on the same transaction. An error rolls back the update.
	AfterTransition func(context.Context, engine.Runner, engine.Grant, Transition, any) error
	// History names a read-only snapshot table and its source key column.
	History, HistoryKey string
}

// Register builds the optional presentation query and configured transitions.
func Register(config map[string]Collection, defaults Defaults) engine.Extension {
	return func(schema *engine.Schema) error {
		required := gql.NewNonNull
		text := func() *gql.Field { return &gql.Field{Type: required(gql.String)} }
		flag := func() *gql.Field { return &gql.Field{Type: required(gql.Boolean)} }
		field := gql.NewObject(gql.ObjectConfig{Name: "CmsField", Fields: gql.Fields{
			"name": text(), "zh": text(), "en": text(), "type": text(), "control": text(), "target": text(), "relation": text(), "binding": text(), "options": {Type: gql.NewList(required(gql.String))},
			"targets": {Type: gql.NewList(required(gql.String))}, "jsonColumn": text(), "mergeField": text(), "required": flag(), "nullable": flag(), "writable": flag(), "creatable": flag(), "operators": {Type: required(gql.NewList(required(gql.String)))}, "sortable": flag(), "groupable": flag(), "metrics": {Type: required(gql.NewList(required(gql.String)))},
		}})
		link := gql.NewObject(gql.ObjectConfig{Name: "CmsMembership", Fields: gql.Fields{"name": text(), "target": text(), "set": text()}})
		transition := gql.NewObject(gql.ObjectConfig{Name: "CmsTransition", Fields: gql.Fields{"name": text(), "from": text(), "to": text(), "zh": text(), "en": text()}})
		resource := gql.NewObject(gql.ObjectConfig{Name: "CmsCollection", Fields: gql.Fields{
			"name": text(), "typeName": text(), "zh": text(), "en": text(), "history": text(), "historyKey": text(), "key": text(), "display": text(), "transitions": {Type: required(gql.NewList(required(transition)))}, "stateField": text(), "editableState": text(), "publishedValue": text(),
			"defaultView": {Type: gql.String}, "memberships": {Type: required(gql.NewList(required(link)))}, "canCreate": flag(), "canDelete": flag(), "count": flag(), "live": flag(), "fields": {Type: required(gql.NewList(required(field)))},
		}})

		type column struct {
			name, kind string
			meta       map[string]any
		}
		type entry struct {
			table                             *engine.Table
			spec                              Collection
			fields                            []column
			key, display, history, historyKey string
			memberships                       []engine.LinkInfo
		}
		names := make(map[string]string, len(config))
		for table := range config {
			t := schema.Table(table)
			if t == nil || !t.Supports("list") || t.Field(t.Key()) == "" {
				return fmt.Errorf("CMS requires a readable primary key on %s", table)
			}
			names[table] = t.Name()
		}
		var entries []entry
		for _, table := range slices.Sorted(maps.Keys(config)) {
			spec, t := config[table], schema.Table(table)
			item := entry{table: t, spec: spec, key: t.Field(t.Key()), display: t.Field(spec.Display)}
			if spec.History != "" || spec.HistoryKey != "" {
				h := schema.Table(spec.History)
				if names[spec.History] == "" || h.Field(spec.HistoryKey) == "" || !h.ReadOnly() {
					return fmt.Errorf("invalid CMS history on %s", table)
				}
				item.history, item.historyKey = h.Name(), h.Field(spec.HistoryKey)
			}
			if spec.Display != "" && item.display == "" {
				return fmt.Errorf("invalid CMS display column on %s", table)
			}
			if len(spec.Transitions) > 0 {
				opts := spec.Fields[spec.StateField].Options
				if !slices.Contains(opts, spec.EditableState) || !slices.Contains(opts, spec.PublishedValue) {
					return fmt.Errorf("invalid CMS state column on %s", table)
				}
				for _, step := range spec.Transitions {
					if step.Name == "cms" || !slices.Contains(opts, step.From) || !slices.Contains(opts, step.To) {
						return fmt.Errorf("invalid CMS transition %s", step.Name)
					}
					var after func(context.Context, engine.Runner, engine.Grant, any) error
					if hook := spec.AfterTransition; hook != nil {
						after = func(ctx context.Context, r engine.Runner, g engine.Grant, id any) error {
							return hook(ctx, r, g, step, id)
						}
					}
					if err := schema.CompareAndSwap(table, step.Name, spec.StateField, step.From, step.To, after); err != nil {
						return err
					}
				}
				item.spec.Transitions = slices.Clone(spec.Transitions)
				item.spec.StateField = t.Field(spec.StateField)
			}
			links := map[string]engine.LinkInfo{}
			for _, link := range t.Links() {
				if link.Discriminator == "" && names[link.Target] == "" {
					continue
				}
				if link.Set != "" {
					item.memberships = append(item.memberships, link)
					continue
				}
				if links[link.Column].Name != "" {
					return fmt.Errorf("ambiguous CMS relation on %s.%s", table, link.Column)
				}
				links[link.Column] = link
			}
			for _, f := range t.Fields() {
				hint, ok := spec.Fields[f.Column]
				if f.Computed && !ok {
					continue
				}
				if hint.Control == "" {
					hint.Control = "text"
				}
				link := links[f.Column]
				var targets []string
				for _, target := range link.Targets {
					if name := names[target]; name != "" {
						targets = append(targets, name)
					}
				}
				data := map[string]any{"name": f.Name, "zh": hint.Zh, "en": hint.En, "type": f.Type, "control": hint.Control, "target": names[link.Target], "relation": link.Name, "binding": f.Binding, "options": slices.Clone(hint.Options),
					"targets": targets, "jsonColumn": f.JSONColumn, "mergeField": f.MergeField, "required": f.Required, "nullable": f.Nullable, "writable": f.Writable, "creatable": f.Creatable, "operators": f.Operators, "sortable": f.Sortable, "groupable": f.Groupable, "metrics": f.Metrics}
				item.fields = append(item.fields, column{f.Column, link.Discriminator, data})
			}
			entries = append(entries, item)
		}
		slices.SortStableFunc(entries, func(a, b entry) int {
			if (a.spec.StateField == "") == (b.spec.StateField == "") {
				return 0
			}
			if a.spec.StateField != "" {
				return -1
			}
			return 1
		})
		return schema.Query("cms", gql.Field{Type: required(gql.NewList(required(resource))), Description: "当前身份可用的内容集合、字段和操作。"}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
			out := []map[string]any{}
			for _, item := range entries {
				m := item.table
				allowed := func(action string, cols ...string) bool {
					a := engine.Access{Action: action, Fields: cols}
					switch action {
					case "list":
						a.Reads = cols
					case "create", "update":
						a.Inputs = cols
					case "stats":
						a.Measures = cols
					case "count", "delete":
					default:
						a.Custom = true
						a.Inputs = []string{"id"}
					}
					return m.Allowed(p.Context, a)
				}
				if !allowed("list", m.Key()) {
					continue
				}
				fields := []map[string]any{}
				display, editable, stateField, publishedValue := item.key, "", "", ""
				canCreate, blocked := false, false
				for _, c := range item.fields {
					if !m.Readable(p.Context, c.name) {
						blocked = blocked || c.meta["required"] == true
						continue
					}
					meta := maps.Clone(c.meta)
					if targets, _ := meta["targets"].([]string); len(targets) > 0 {
						name := meta["relation"].(string)
						if !allowed("list", name, c.name, c.kind) {
							meta["targets"] = nil
							meta["relation"] = ""
						}
					}
					if meta["name"] == item.spec.StateField {
						stateField, editable, publishedValue = item.spec.StateField, item.spec.EditableState, item.spec.PublishedValue
					}
					if meta["name"] == item.display {
						display = item.display
					}
					if !m.Supports("stats") || !allowed("stats", c.name) {
						meta["groupable"] = false
						meta["metrics"] = []string{}
					}
					meta["writable"] = meta["writable"] == true && allowed("update", c.name)
					meta["creatable"] = meta["creatable"] == true && allowed("create", c.name)
					blocked = blocked || meta["required"] == true && meta["creatable"] != true
					canCreate = canCreate || meta["creatable"] == true
					fields = append(fields, meta)
				}
				steps := []map[string]string{}
				if stateField != "" {
					for _, step := range item.spec.Transitions {
						if allowed(step.Name) {
							steps = append(steps, map[string]string{"name": step.Name, "from": step.From, "to": step.To, "zh": step.Zh, "en": step.En})
						}
					}
				}
				memberships := []map[string]string{}
				for _, rel := range item.memberships {
					if allowed("list", m.Key(), rel.Name) && m.CanSet(p.Context, rel.Name) {
						memberships = append(memberships, map[string]string{"name": rel.Name, "target": names[rel.Target], "set": rel.Set})
					}
				}
				out = append(out, map[string]any{"history": item.history, "historyKey": item.historyKey, "memberships": memberships, "name": m.Name(), "typeName": m.TypeName(), "zh": item.spec.Zh, "en": item.spec.En,
					"key": item.key, "display": display, "fields": fields,
					"canCreate": canCreate && !blocked, "canDelete": m.Supports("delete") && allowed("delete"), "live": m.Live(),
					"count": m.Supports("count") && allowed("count"), "transitions": steps, "stateField": stateField, "editableState": editable, "publishedValue": publishedValue})
			}
			if defaults != nil && len(out) > 0 && engine.Projects(p.Info, "defaultView") {
				names := make([]string, len(out))
				for i, item := range out {
					names[i] = item["name"].(string)
				}
				views, err := defaults(p.Context, r, names)
				if err != nil {
					return nil, err
				}
				for i, name := range names {
					if view, ok := views[name]; ok {
						out[i]["defaultView"] = view
					}
				}
			}
			return out, nil
		})
	}
}
