package cmsmeta

import (
	"context"
	"fmt"
	"maps"
	"slices"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog/quicksearch"
	gql "github.com/gql-go/graphql"
)

// Defaults returns the caller’s saved view per public collection name.
type Defaults func(context.Context, engine.Runner, []string) (map[string]string, error)

// Label supplies optional display hints. Fields names physical columns or explicitly selected computed fields.
type Label struct {
	Zh, En, Control string
	Options         []string
	NoSearch        bool // Exclude this field from quick search without disabling explicit filters.
}

func searchKind(t *engine.Table, f engine.FieldInfo, hint Label) any {
	if hint.NoSearch || f.Type == "" || f.Type[0] == '[' || !slices.Contains(f.Operators, "eq") {
		return nil
	}
	switch hint.Control {
	case "file", "thumbnail", "fileVersion", "password":
		return nil
	}
	if _, external := t.Column(f.Column); external {
		return nil
	}
	if kind := quicksearch.Kind(f.StorageType, slices.Contains(f.Operators, "iContains"), f.Type == "ID"); kind != "" {
		return kind
	}
	return nil
}

// Transition exposes a named, policy-checked action for one source state.
// The engine checks the source state and all row predicates in the same update.
type Transition struct{ Name, From, To, Zh, En string }
type Collection struct {
	// Singleton opens a tenant-unique row directly in the editor.
	Singleton bool
	// Actions are custom mutation names offered to callers with read and action access.
	Actions []string
	// DeleteAction names a tenant-scoped batch deletion for collections without standard deletes.
	DeleteAction                              string
	Zh, En, Display                           string
	Fields                                    map[string]Label
	StateField, EditableState, PublishedValue string
	Transitions                               []Transition
	// AfterTransition runs on the same transaction. An error rolls back the update.
	AfterTransition func(context.Context, engine.Runner, engine.Grant, Transition, any) error
	// History names a read-only snapshot table and its source key column.
	History, HistoryKey string
	HistoryFields       []string // Same-name columns restored as one snapshot.
}

// Register builds the optional presentation query and configured transitions.
func Register(config map[string]Collection, defaults Defaults) engine.Extension {
	return func(schema *engine.Schema) error {
		required := gql.NewNonNull
		text := func() *gql.Field { return &gql.Field{Type: required(gql.String)} }
		flag := func() *gql.Field { return &gql.Field{Type: required(gql.Boolean)} }
		kinds := gql.EnumValueConfigMap{"text": {Value: "text"}, "exact": {Value: "exact"}}
		for kind := range quicksearch.StorageKinds() {
			kinds[kind] = &gql.EnumValueConfig{Value: kind}
		}
		field := gql.NewObject(gql.ObjectConfig{Name: "CmsField", Fields: gql.Fields{
			"searchHeadline": {Type: gql.String, Description: "全文检索时可选的高亮字段名。"},
			"searchKind":     {Type: gql.NewEnum(gql.EnumConfig{Name: "CmsSearchKind", Values: kinds})},
			"name":           text(), "zh": text(), "en": text(), "type": text(), "control": text(), "target": text(), "relation": text(), "reverse": text(), "binding": text(), "options": {Type: gql.NewList(required(gql.String))},
			"targets": {Type: gql.NewList(required(gql.String))}, "jsonColumn": text(), "mergeField": text(), "required": flag(), "nullable": flag(), "writable": flag(), "creatable": flag(), "readable": flag(), "operators": {Type: required(gql.NewList(required(gql.String)))}, "manualOrder": flag(), "sortable": flag(), "groupable": flag(), "zoned": flag(), "metrics": {Type: required(gql.NewList(required(gql.String)))},
		}})
		filterLink := gql.NewObject(gql.ObjectConfig{Name: "CmsFilterRelation", Fields: gql.Fields{"name": text(), "target": text(), "maxDepth": {Type: required(gql.Int), Description: "递归关联允许的最大层数，普通关联为 0。"}}})
		link := gql.NewObject(gql.ObjectConfig{Name: "CmsMembership", Fields: gql.Fields{"name": text(), "target": text(), "set": text()}})
		transition := gql.NewObject(gql.ObjectConfig{Name: "CmsTransition", Fields: gql.Fields{"name": text(), "from": text(), "to": text(), "zh": text(), "en": text()}})
		rank := gql.NewObject(gql.ObjectConfig{Name: "CmsGroupRank", Fields: gql.Fields{"metric": text(), "field": text()}})
		resource := gql.NewObject(gql.ObjectConfig{Name: "CmsCollection", Fields: gql.Fields{
			"name": text(), "typeName": text(), "zh": text(), "en": text(), "history": text(), "historyKey": text(), "historyFields": {Type: required(gql.NewList(required(gql.String)))}, "key": text(), "display": text(), "transitions": {Type: required(gql.NewList(required(transition)))}, "stateField": text(), "editableState": text(), "publishedValue": text(),
			"actions":         {Type: required(gql.NewList(required(gql.String))), Description: "当前身份可使用的集合动作。"},
			"filterRelations": {Type: required(gql.NewList(required(filterLink))), Description: "可用于 where 的关联及目标集合。同一关联条件组匹配同一条可见记录。"},
			"groupRanks":      {Type: required(gql.NewList(required(rank))), Description: "可按指标降序并列排名的分组字段。"},
			"singleton":       {Type: required(gql.Boolean), Description: "每个租户最多一条记录，直接编辑，根字段仍返回列表。"},
			"sortField":       text(), "maxLimit": {Type: required(gql.Int)}, "defaultView": {Type: gql.String}, "memberships": {Type: required(gql.NewList(required(link)))}, "canRead": flag(), "canCreate": flag(), "canDelete": flag(), "deleteAction": text(), "count": flag(), "live": flag(), "fields": {Type: required(gql.NewList(required(field)))},
		}})

		type column struct {
			name, kind string
			parent     *engine.Table
			meta       map[string]any
		}
		type entry struct {
			table                             *engine.Table
			actions                           []engine.Access
			spec                              Collection
			fields                            []column
			key, display, history, historyKey string
			historyFields                     []string
			memberships, filters              []engine.LinkInfo
			memberNames, transitionNames      []string
		}
		names := make(map[string]string, len(config))
		var singletons []string
		for table, spec := range config {
			t := schema.Table(table)
			if t == nil || !t.Supports("list") || t.Field(t.Key()) == "" {
				return fmt.Errorf("CMS requires a readable primary key on %s", table)
			}
			if spec.Singleton {
				if t.Supports("delete") || spec.DeleteAction != "" {
					return fmt.Errorf("CMS singleton %s cannot allow delete", table)
				}
				singletons = append(singletons, table)
			}
			names[table] = t.Name()
		}
		if err := schema.RequireTenantKeys(singletons); err != nil {
			return err
		}
		var entries []entry
		for _, table := range slices.Sorted(maps.Keys(config)) {
			spec, t := config[table], schema.Table(table)
			if schema.ReadOnly() {
				spec.Transitions = nil
				spec.DeleteAction = ""
				spec.Actions = nil
			} else if name := spec.DeleteAction; name != "" {
				args, out := schema.ActionSignature(table, name)
				if t.Supports("delete") || out == nil || out.String() != "Boolean!" || len(args) != 1 || args["ids"] == nil || args["ids"].Type == nil || args["ids"].Type.String() != "[ID!]!" {
					return fmt.Errorf("invalid CMS delete action %q on %s", name, table)
				}
			}
			item := entry{table: t, spec: spec, key: t.Field(t.Key())}
			for _, name := range spec.Actions {
				args, out := schema.ActionSignature(table, name)
				if out == nil {
					return fmt.Errorf("invalid CMS action %q on %s", name, table)
				}
				item.actions = append(item.actions, engine.Access{Action: name, Custom: true, Inputs: slices.Sorted(maps.Keys(args))})
			}
			item.historyFields = []string{}
			if spec.History != "" || spec.HistoryKey != "" || len(spec.HistoryFields) > 0 {
				h := schema.Table(spec.History)
				if len(spec.HistoryFields) == 0 || names[spec.History] == "" || h.Field(spec.HistoryKey) == "" || !h.ReadOnly() {
					return fmt.Errorf("invalid CMS history on %s", table)
				}
				item.history, item.historyKey = h.Name(), h.Field(spec.HistoryKey)
				if !t.ReadOnly() {
					if err := schema.Restore(table, spec.History, spec.HistoryKey, spec.HistoryFields...); err != nil {
						return err
					}
				}
				for _, col := range spec.HistoryFields {
					if h.Field(col) == "" || h.Field(col) != t.Field(col) {
						return fmt.Errorf("CMS history field mismatch for %s.%s", table, col)
					}
					item.historyFields = append(item.historyFields, t.Field(col))
				}
			}
			if spec.Display != "" {
				var err error
				item.display, err = schema.Display(table, spec.Display)
				if err != nil {
					return err
				}
			}
			if len(spec.Transitions) > 0 {
				opts := spec.Fields[spec.StateField].Options
				if !slices.Contains(opts, spec.EditableState) || !slices.Contains(opts, spec.PublishedValue) {
					return fmt.Errorf("invalid CMS state column on %s", table)
				}
				for _, step := range spec.Transitions {
					item.transitionNames = append(item.transitionNames, step.Name)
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
			}
			item.spec.StateField = t.Field(spec.StateField)
			for _, link := range t.FilterLinks() {
				if target := names[link.Target]; target != "" {
					link.Target = target
					item.filters = append(item.filters, link)
				}
			}
			links := map[string]engine.LinkInfo{}
			for _, link := range t.Links() {
				if link.Discriminator == "" && names[link.Target] == "" {
					continue
				}
				if link.Set != "" {
					item.memberships = append(item.memberships, link)
					item.memberNames = append(item.memberNames, link.Name)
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
				data := map[string]any{"searchKind": searchKind(t, f, hint), "name": f.Name, "zh": hint.Zh, "en": hint.En, "type": f.Type, "control": hint.Control, "target": names[link.Target], "relation": link.Name, "reverse": link.Reverse, "binding": f.Binding, "options": slices.Clone(hint.Options),
					"targets": targets, "jsonColumn": f.JSONColumn, "mergeField": f.MergeField, "required": f.Required, "nullable": f.Nullable, "writable": f.Writable, "creatable": f.Creatable, "operators": f.Operators, "sortable": f.Sortable, "groupable": f.Groupable, "zoned": f.Groupable && f.Zoned, "metrics": f.Metrics}
				if f.SearchHeadline != "" && data["searchKind"] != nil {
					data["searchHeadline"] = f.SearchHeadline
				}
				var parent *engine.Table
				if link.Reverse != "" {
					parent = schema.Table(link.Target)
				}
				item.fields = append(item.fields, column{f.Column, link.Discriminator, parent, data})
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
		if len(entries) > 0 {
			names := gql.EnumValueConfigMap{}
			for i := range entries {
				names[entries[i].table.Name()] = &gql.EnumValueConfig{Value: &entries[i]}
			}
			result := gql.NewObject(gql.ObjectConfig{Name: "CmsItemPermissions", Fields: gql.Fields{
				"update":      {Type: required(gql.NewList(required(gql.String))), Description: "可单独修改的公开字段名。"},
				"transitions": {Type: required(gql.NewList(required(gql.String))), Description: "当前记录在原状态下可执行的状态变更动作名。"},
				"memberships": {Type: required(gql.NewList(required(gql.String))), Description: "当前记录上允许替换成员的关联名，提交时仍会校验成员。"},
				"delete":      flag(),
			}})
			if err := schema.Query("cmsItemPermissions", gql.Field{Type: result, Description: "检查当前身份对可见记录的修改、状态变更、关联替换和删除权限。记录不存在或不可见时返回空值。", Args: gql.FieldConfigArgument{
				"collection": {Type: required(gql.NewEnum(gql.EnumConfig{Name: "CmsCollectionName", Values: names}))},
				"id":         {Type: required(gql.ID)},
			}}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
				item := p.Args["collection"].(*entry)
				projects := engine.Projection(p.Info)
				selection := engine.ItemSelection{Update: projects("update"), Delete: projects("delete")}
				if len(item.transitionNames) > 0 && projects("transitions") {
					selection.Transitions = item.transitionNames
				}
				if len(item.memberNames) > 0 && projects("memberships") {
					selection.Memberships = item.memberNames
				}
				a, err := item.table.ItemAccess(p.Context, r, p.Args["id"], selection)
				if err != nil || a == nil {
					return nil, err
				}
				return map[string]any{"update": a.Update, "delete": a.Delete, "memberships": a.Memberships, "transitions": a.Transitions}, nil
			}); err != nil {
				return err
			}
		}
		return schema.Query("cms", gql.Field{Type: required(gql.NewList(required(resource))), Description: "当前身份可用的内容集合、字段和操作。"}, func(p gql.ResolveParams, r engine.Runner) (any, error) {
			out := []map[string]any{}
			projects := engine.Projection(p.Info)
			withFields := projects("fields")
			withDisplay := projects("display")
			withState := projects("stateField") || projects("editableState") || projects("publishedValue") || projects("transitions")
			withSort := projects("sortField")
			withCreate := projects("canCreate")
			withCount := projects("count")
			withRanks := projects("groupRanks")
			withLinks := projects("filterRelations")
			withActions := projects("actions")
			withDelete := projects("canDelete") || projects("deleteAction")
			visible := map[string]map[string]any{}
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
				manual, movable := "", false
				if withFields || withSort {
					manual, movable = m.ManualOrder(p.Context)
				}
				sortField := ""
				canRead := allowed("list", m.Key())
				if !canRead && (item.spec.Singleton || !m.Supports("create")) {
					continue
				}
				fields := []map[string]any{}
				if withFields {
					fields = make([]map[string]any, 0, len(item.fields))
				}
				display, editable, stateField, publishedValue := item.key, "", "", ""
				canCreate, blocked := false, false
				// Create-only collections remain visible only if every required input is permitted.
				checkCreate := !canRead || withFields || withCreate
				columns := item.fields
				if !checkCreate && !withDisplay && !withState && manual == "" {
					columns = nil
				}
				for _, c := range columns {
					name := c.meta["name"].(string)
					selected := withFields || name == manual || withDisplay && name == item.display || withState && name == item.spec.StateField
					readable := canRead && selected && m.Readable(p.Context, c.name)
					creatable := checkCreate && c.meta["creatable"] == true && allowed("create", c.name)
					blocked = blocked || c.meta["required"] == true && !creatable
					canCreate = canCreate || creatable
					if readable {
						if name == item.spec.StateField {
							stateField, editable, publishedValue = item.spec.StateField, item.spec.EditableState, item.spec.PublishedValue
						}
						if name == item.display {
							display = item.display
						}
						if name == manual && c.meta["sortable"] == true {
							sortField = manual
						}
					}
					if !withFields || !readable && !creatable {
						continue
					}
					meta := maps.Clone(c.meta)
					meta["readable"], meta["creatable"] = readable, creatable
					fields = append(fields, meta)
					if !readable {
						meta["manualOrder"] = false
						meta["writable"], meta["sortable"], meta["groupable"], meta["zoned"] = false, false, false, false
						meta["searchKind"], meta["searchHeadline"] = nil, nil
						meta["operators"], meta["metrics"], meta["reverse"] = []string{}, []string{}, ""
						continue
					}
					if len(meta["operators"].([]string)) > 0 && !m.CanFilter(p.Context, name) {
						meta["operators"], meta["searchKind"], meta["searchHeadline"] = []string{}, nil, nil
					}
					if parent := c.parent; parent != nil {
						reads := []string{parent.Key(), meta["reverse"].(string)}
						if !parent.Allowed(p.Context, engine.Access{Action: "list", Reads: reads, Filters: []string{parent.Key()}, Fields: reads}) || !m.Allowed(p.Context, engine.Access{Action: "list", Filters: []string{c.name}, Fields: []string{c.name}}) {
							meta["reverse"] = ""
						}
					}
					if targets, _ := meta["targets"].([]string); len(targets) > 0 {
						name := meta["relation"].(string)
						if !allowed("list", name, c.name, c.kind) {
							meta["targets"] = nil
							meta["relation"] = ""
						}
					}
					if !m.Supports("stats") || !allowed("stats", c.name) {
						meta["groupable"] = false
						meta["zoned"] = false
						meta["metrics"] = []string{}
					}
					meta["writable"] = meta["writable"] == true && allowed("update", c.name)
					meta["manualOrder"] = movable && name == manual && meta["writable"] == true
				}
				if !canRead && (!canCreate || blocked) {
					continue
				}
				ranks := []map[string]string{}
				if canRead && withRanks {
					for metric, name := range m.GroupRanks(p.Context) {
						ranks = append(ranks, map[string]string{"metric": metric, "field": name})
					}
				}
				steps := []map[string]string{}
				if stateField != "" && projects("transitions") {
					for _, step := range item.spec.Transitions {
						if allowed(step.Name) {
							steps = append(steps, map[string]string{"name": step.Name, "from": step.From, "to": step.To, "zh": step.Zh, "en": step.En})
						}
					}
				}
				memberships := []map[string]string{}
				if canRead && len(item.memberships) > 0 && projects("memberships") {
					for _, rel := range item.memberships {
						if m.CanSet(p.Context, rel.Name) {
							memberships = append(memberships, map[string]string{"name": rel.Name, "target": names[rel.Target], "set": rel.Set})
						}
					}
				}
				actions := []string{}
				if canRead && withActions {
					for _, access := range item.actions {
						if m.Allowed(p.Context, access) {
							actions = append(actions, access.Action)
						}
					}
				}
				deleteAction := item.spec.DeleteAction
				if deleteAction != "" && (!withDelete || !canRead || !m.Allowed(p.Context, engine.Access{Action: deleteAction, Custom: true, Inputs: []string{"ids"}})) {
					deleteAction = ""
				}
				history, historyKey, historyFields := item.history, item.historyKey, item.historyFields
				if !canRead {
					history, historyKey, historyFields = "", "", []string{}
				}
				out = append(out, map[string]any{"history": history, "historyKey": historyKey, "historyFields": historyFields, "canRead": canRead, "filterRelations": []map[string]any{}, "memberships": memberships, "name": m.Name(), "typeName": m.TypeName(), "zh": item.spec.Zh, "en": item.spec.En,
					"groupRanks": ranks, "key": item.key, "display": display, "fields": fields,
					"singleton": item.spec.Singleton, "sortField": sortField, "maxLimit": m.MaxLimit(), "canCreate": canCreate && !blocked, "actions": actions, "deleteAction": deleteAction, "canDelete": deleteAction != "" || withDelete && canRead && m.Supports("delete") && allowed("delete"), "live": canRead && m.Live(),
					"count": withCount && canRead && m.Supports("count") && allowed("count"), "transitions": steps, "stateField": stateField, "editableState": editable, "publishedValue": publishedValue})
				if canRead && (withLinks || defaults != nil) {
					visible[m.Name()] = out[len(out)-1]
				}
			}
			if withLinks {
				for _, item := range entries {
					meta := visible[item.table.Name()]
					if meta == nil {
						continue
					}
					links := []map[string]any{}
					for _, rel := range item.filters {
						if visible[rel.Target] != nil && item.table.CanFilter(p.Context, rel.Name) {
							links = append(links, map[string]any{"name": rel.Name, "target": rel.Target, "maxDepth": rel.MaxDepth})
						}
					}
					meta["filterRelations"] = links
				}
			}
			if defaults != nil && len(visible) > 0 && projects("defaultView") {
				names := make([]string, 0, len(visible))
				for _, item := range out {
					if item["canRead"] == true {
						names = append(names, item["name"].(string))
					}
				}
				views, err := defaults(p.Context, r, names)
				if err != nil {
					return nil, err
				}
				for _, name := range names {
					if view, ok := views[name]; ok {
						visible[name]["defaultView"] = view
					}
				}
			}
			return out, nil
		})
	}
}
