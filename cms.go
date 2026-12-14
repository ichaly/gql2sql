package gql2sql

import (
	"fmt"
	"maps"
	"slices"

	gql "github.com/gql-go/graphql"
)

// CMSLabel supplies optional display hints. Keys in Fields are physical columns.
type CMSLabel struct {
	Zh, En, Control string
	Options         []string
}
type CMSCollection struct {
	Zh, En, Display string
	Fields          map[string]CMSLabel
	// Publish is a registered business action accepting a single id.
	Publish, PublishField, PublishedValue string
	// History names a read-only snapshot table and its source key column.
	History, HistoryKey string
}

// The host explicitly opts tables in. Build the immutable presentation model once.
// Permissions are evaluated in the caller's context; writes still authorize every request.
func (my *Engine) cmsField(config map[string]CMSCollection, tables map[string]*tableSchema, mutations gql.Fields, actions map[string]Action) (*gql.Field, error) {
	text := func() *gql.Field { return &gql.Field{Type: required(gql.String)} }
	flag := func() *gql.Field { return &gql.Field{Type: required(gql.Boolean)} }
	field := gql.NewObject(gql.ObjectConfig{Name: "CmsField", Fields: gql.Fields{
		"name": text(), "zh": text(), "en": text(), "type": text(), "control": text(), "target": text(), "relation": text(), "binding": text(), "options": {Type: gql.NewList(required(gql.String))},
		"required": flag(), "nullable": flag(), "writable": flag(), "creatable": flag(), "operators": {Type: required(gql.NewList(required(gql.String)))}, "sortable": flag(),
	}})
	link := gql.NewObject(gql.ObjectConfig{Name: "CmsMembership", Fields: gql.Fields{"name": text(), "target": text(), "set": text()}})
	resource := gql.NewObject(gql.ObjectConfig{Name: "CmsCollection", Fields: gql.Fields{
		"name": text(), "zh": text(), "en": text(), "history": text(), "historyKey": text(), "key": text(), "display": text(), "publish": text(), "publishField": text(), "publishedValue": text(),
		"memberships": {Type: required(gql.NewList(required(link)))}, "canCreate": flag(), "canDelete": flag(), "count": flag(), "live": flag(), "fields": {Type: required(gql.NewList(required(field)))},
	}})
	type column struct {
		name string
		meta map[string]any
	}
	type entry struct {
		model                             *model
		spec                              CMSCollection
		fields                            []column
		key, display, history, historyKey string
		memberships                       []string
	}

	var entries []entry
	for _, table := range slices.Sorted(maps.Keys(config)) {
		spec := config[table]
		t := tables[table]
		if t == nil || !t.model.allows("list") || t.names[t.model.key] == "" {
			return nil, fmt.Errorf("CMS requires a readable primary key on %s", table)
		}
		m := t.model
		item := entry{model: m, spec: spec, key: t.names[m.key], display: t.names[spec.Display]}
		if spec.History != "" || spec.HistoryKey != "" {
			h := tables[spec.History]
			if _, ok := config[spec.History]; !ok || h == nil || h.names[spec.HistoryKey] == "" || mutations[h.model.PublicName] != nil {
				return nil, fmt.Errorf("invalid CMS history on %s", table)
			}
			item.history, item.historyKey = h.model.PublicName, h.names[spec.HistoryKey]
		}
		for _, name := range slices.Sorted(maps.Keys(m.many)) {
			rel := m.many[name]
			if _, ok := config[rel.target.Table]; ok && rel.set != "" {
				item.memberships = append(item.memberships, name)
			}
		}
		if spec.Display != "" && item.display == "" {
			return nil, fmt.Errorf("invalid CMS display column on %s", table)
		}
		if a := actions[spec.Publish]; spec.Publish != "" && (t.names[spec.PublishField] == "" || !slices.Contains(spec.Fields[spec.PublishField].Options, spec.PublishedValue) || a.Resource != m.Name || len(a.Args) != 1 || a.Args["id"] == nil || a.Args["id"].Type.String() != "ID!" || gql.GetNamed(a.Type) != gql.Boolean) {
			return nil, fmt.Errorf("invalid CMS publish action %s", spec.Publish)
		}
		item.spec.PublishField = t.names[spec.PublishField]
		action := func(op string) *gql.ArgumentConfig {
			if f := mutations[m.PublicName]; f != nil {
				return f.Args[op]
			}
			return nil
		}
		var insert gql.InputObjectFieldMap
		if a := action("insert"); a != nil {
			insert = gql.GetNamed(a.Type).(*gql.InputObject).Fields()
		}
		for _, f := range m.Fields {
			hint := spec.Fields[f]
			if hint.Control == "" {
				hint.Control = "text"
			}
			c := m.columns[f]
			var target, relation string
			for name, r := range t.relations {
				if !r.list && len(r.keys) == 1 && r.keys[0].parent == f {
					if _, ok := config[r.target.model.Table]; ok {
						if relation != "" {
							return nil, fmt.Errorf("ambiguous CMS relation on %s.%s", table, f)
						}
						target, relation = r.target.model.PublicName, name
					}
				}
			}
			writable := slices.Contains(m.Writable, f)
			binding := t.bindings[f]
			name := t.names[f]
			if binding != "" {
				name = binding
			}
			input, add := insert[name]
			mandatory := false
			if add {
				_, mandatory = input.Type.(*gql.NonNull)
			}
			ops := make([]string, len(t.comparisons[f]))
			for i, op := range t.comparisons[f] {
				ops[i] = op.name
			}
			data := map[string]any{"name": t.names[f], "zh": hint.Zh, "en": hint.En, "type": m.types[f].Name(), "control": hint.Control, "target": target, "relation": relation, "binding": binding, "options": slices.Clone(hint.Options),
				"required": mandatory, "nullable": !(c.Required || c.Primary), "writable": writable && action("update") != nil, "creatable": add, "operators": ops, "sortable": m.types[f] != jsonColumn}
			item.fields = append(item.fields, column{f, data})
		}
		entries = append(entries, item)
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		if (a.spec.Publish == "") == (b.spec.Publish == "") {
			return 0
		}
		if a.spec.Publish != "" {
			return -1
		}
		return 1
	})
	return &gql.Field{Type: required(gql.NewList(required(resource))), Description: "当前身份可用的内容集合、字段和操作。", Resolve: func(p gql.ResolveParams) (any, error) {
		out := []map[string]any{}
		for _, item := range entries {
			m := item.model
			allowed := func(action string, cols ...string) bool {
				a := Access{Action: action, Fields: cols}
				switch action {
				case "list":
					a.Reads = cols
				case "create", "update":
					a.Inputs = cols
				case "count", "delete":
				default:
					a.Custom = true
					a.Inputs = []string{"id"}
				}
				_, err := my.authorize(p.Context, m, a)
				return err == nil
			}
			if !allowed("list", m.key) {
				continue
			}
			fields := []map[string]any{}
			display, publish, publishField, publishedValue := item.key, "", "", ""
			canCreate, blocked := false, false
			for _, c := range item.fields {
				if !allowed("list", c.name) {
					blocked = blocked || c.meta["required"] == true
					continue
				}
				meta := maps.Clone(c.meta)
				if meta["name"] == item.spec.PublishField {
					publishField, publishedValue = item.spec.PublishField, item.spec.PublishedValue
				}
				if meta["name"] == item.display {
					display = item.display
				}
				meta["writable"] = meta["writable"] == true && allowed("update", c.name)
				meta["creatable"] = meta["creatable"] == true && allowed("create", c.name)
				blocked = blocked || meta["required"] == true && meta["creatable"] != true
				canCreate = canCreate || meta["creatable"] == true
				fields = append(fields, meta)
			}
			if publishField != "" && item.spec.Publish != "" && allowed(item.spec.Publish) {
				publish = item.spec.Publish
			}
			memberships := []map[string]string{}
			for _, name := range item.memberships {
				rel := m.many[name]
				if !allowed("list", m.key, name) {
					continue
				}
				if _, _, _, err := my.membershipGrants(p.Context, m, name, rel); err == nil {
					memberships = append(memberships, map[string]string{"name": name, "target": rel.target.PublicName, "set": rel.set})
				}
			}
			out = append(out, map[string]any{"history": item.history, "historyKey": item.historyKey, "memberships": memberships, "name": m.PublicName, "zh": item.spec.Zh, "en": item.spec.En,
				"key": item.key, "display": display, "fields": fields,
				"canCreate": canCreate && !blocked, "canDelete": m.Delete && m.allows("delete") && allowed("delete"), "live": my.refresh > 0,
				"count": m.allows("count") && allowed("count"), "publish": publish, "publishField": publishField, "publishedValue": publishedValue})
		}
		return out, nil
	}}, nil
}
