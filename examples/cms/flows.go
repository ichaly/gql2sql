package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/catalog"
	"gitee.com/ichaly/gql2sql/dialect/postgres"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
	gql "github.com/gql-go/graphql"
)

const flowDDL = `
CREATE TABLE app_flows(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,name VARCHAR(100) NOT NULL CHECK(trim(name)<>''),description VARCHAR(500),tags JSON,event VARCHAR(32) NOT NULL CHECK(event IN ('submitReview','publish','rejectReview','unpublish','manual')),state VARCHAR(12) NOT NULL DEFAULT 'paused' CHECK(state IN ('active','paused')),entry_step SMALLINT NOT NULL DEFAULT 1 CHECK(entry_step>0),targets JSON,location VARCHAR(12) CHECK(location IN ('both','collection','item')),selection_mode VARCHAR(12) CHECK(selection_mode IN ('required','optional')),confirmation JSON,CHECK((targets IS NULL AND location IS NULL AND selection_mode IS NULL AND confirmation IS NULL) OR event='manual'),UNIQUE(id,tenant_id));
CREATE INDEX flow_event ON app_flows(tenant_id,event,state,id);
CREATE TABLE app_operations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,flow_id INTEGER NOT NULL,step SMALLINT NOT NULL CHECK(step>0),kind VARCHAR(100) NOT NULL CHECK(trim(kind)<>''),output_key VARCHAR(64),options JSON,role VARCHAR(20),resolve_step SMALLINT,reject_step SMALLINT,CHECK(resolve_step>0 AND resolve_step<>step),CHECK(reject_step IS NULL OR (reject_step>0 AND reject_step<>step AND kind<>'notify')),CHECK((kind='notify')=(role IS NOT NULL)),CHECK((options IS NULL AND output_key IS NULL) OR kind NOT IN ('notify','requireDate','requireBody')),FOREIGN KEY(tenant_id,role) REFERENCES app_roles(tenant_id,name),UNIQUE(tenant_id,flow_id,step),UNIQUE(tenant_id,flow_id,output_key),FOREIGN KEY(flow_id) REFERENCES app_flows(id) ON DELETE CASCADE,FOREIGN KEY(flow_id,tenant_id) REFERENCES app_flows(id,tenant_id) ON DELETE CASCADE);
CREATE TABLE app_runs(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,flow_name VARCHAR(100) NOT NULL,event VARCHAR(32) NOT NULL,collection VARCHAR(100) NOT NULL,item_id INTEGER,item_ids JSON,actor VARCHAR(32) NOT NULL,trace JSON NOT NULL,created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP);
CREATE INDEX run_log ON app_runs(tenant_id,id);
INSERT INTO app_flows(id,tenant_id,name,event,state) VALUES(1,'A','送审通知','submitReview','active'),(2,'A','发布通知','publish','active'),(3,'A','驳回通知','rejectReview','active'),(4,'A','撤回通知','unpublish','active');
INSERT INTO app_operations(id,tenant_id,flow_id,step,kind,role) VALUES(1,'A',1,1,'notify','publisher'),(2,'A',2,1,'notify','editor'),(3,'A',3,1,'notify','editor'),(4,'A',4,1,'notify','editor');
`

var outputKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func registerFlows(cfg *engine.Config, collections map[string]cmsmeta.Collection, steps []cmsmeta.Transition, d catalog.Dialect, notices mailWake) map[string][]string {
	access := make(map[string][]string, len(eventSources)*2)
	locations := []string{"both", "collection", "item"}
	values := gql.EnumValueConfigMap{}
	for _, name := range locations {
		values[name] = &gql.EnumValueConfig{Value: name}
	}
	choice := gql.NewObject(gql.ObjectConfig{Name: "ManualFlow", Fields: gql.Fields{
		"tags":        {Type: gql.NewList(gql.NewNonNull(gql.String))},
		"description": {Type: gql.String, Description: "管理员填写的流程说明，不含操作配置。"},
		"location":    {Type: gql.NewNonNull(gql.NewEnum(gql.EnumConfig{Name: "ManualFlowLocation", Values: values}))},
		"optional":    {Type: gql.NewNonNull(gql.Boolean)}, "confirmation": {Type: engine.JSONScalar()}, "id": {Type: gql.NewNonNull(gql.ID)}, "name": {Type: gql.NewNonNull(gql.String)},
	}})
	var names []string
	for _, source := range eventSources {
		collection := strings.TrimPrefix(source.table, "app_")
		names = append(names, collection)
		suffix := strings.ToUpper(collection[:1]) + collection[1:]
		action := "triggerFlowOn" + suffix
		spec := collections[source.table]
		spec.Actions = append(spec.Actions, action)
		collections[source.table] = spec
		reads := []string{}
		if source.table == "app_articles" {
			reads = []string{"body", "date"}
		}
		query := "manualFlowsOn" + suffix
		access[query] = append([]string{"id"}, reads...)
		access[action] = access[query]
		cfg.Queries[query] = engine.Action{Resource: source.resource, Description: "当前集合可用的手动流程，按编号升序。", Type: gql.NewNonNull(gql.NewList(gql.NewNonNull(choice))), Run: func(ctx context.Context, r engine.Runner, g engine.Grant, _ map[string]any) (any, error) {
			rows, err := r.QueryContext(ctx, "SELECT id,name,description,confirmation,"+flowArraySQL(d, "f.targets")+","+flowArraySQL(d, "f.tags")+",coalesce(selection_mode,'required'),coalesce(location,'both') FROM app_flows f WHERE tenant_id="+d.Bind(1)+" AND event='manual' AND state='active' ORDER BY id", g.Tenant)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			choices := []map[string]any{}
			for rows.Next() {
				var id int64
				var name, mode, location string
				var description *string
				var form, targets, rawTags []byte
				if err := rows.Scan(&id, &name, &description, &form, &targets, &rawTags, &mode, &location); err != nil {
					return nil, err
				}
				if !flowApplies(targets, collection) {
					continue
				}
				choice := map[string]any{"id": id, "name": name, "description": description, "location": location, "optional": mode == "optional", "confirmation": string(form)}
				if rawTags != nil {
					var tags []string
					if err := json.Unmarshal(rawTags, &tags); err != nil {
						return nil, err
					}
					if tags != nil {
						choice["tags"] = tags
					}
				}
				choices = append(choices, choice)
			}
			return choices, rows.Err()
		}}
		cfg.Actions[action] = engine.Action{Resource: source.resource, Description: "同步执行当前集合的手动流程，返回末步 JSON 文本，无输出时为空。", ReadKeys: reads, AllowEmptyKeys: true, Type: gql.String, Args: gql.FieldConfigArgument{"values": {Type: engine.JSONScalar()}, "id": {Type: gql.NewNonNull(gql.ID)}}, Run: func(ctx context.Context, r engine.Runner, g engine.Grant, args map[string]any) (any, error) {
			id, err := strconv.ParseInt(fmt.Sprint(args["id"]), 10, 64)
			if err != nil {
				return nil, err
			}
			req := flowRequest{notices: notices, collection: collection, transition: cmsmeta.Transition{Name: "manual"}, ids: args["keys"].([]any), flowID: id}
			req.raw, _ = args["values"].(string)
			err = req.run(ctx, r, d, g.Tenant)
			return req.result, err
		}}
	}
	cfg.Extensions = append(cfg.Extensions, func(s *engine.Schema) error {
		if s.ReadOnly() {
			return nil
		}
		if err := s.OnWrite("app_flows", "手动流程目标集合不可重复。确认表单的字段名必须唯一，不得覆盖 collection、keys。", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
			if location, _ := in.Value("location"); location != nil {
				if key, ok := location.(string); !ok || !slices.Contains(locations, key) {
					return errors.New("invalid flow location")
				}
			}
			if mode, _ := in.Value("selection_mode"); mode != nil && mode != "required" && mode != "optional" {
				return errors.New("invalid flow selection mode")
			}
			if value, _ := in.Value("targets"); value != nil {
				selected, ok := value.([]any)
				if !ok || len(selected) == 0 || len(selected) > len(names) {
					return errors.New("invalid flow targets")
				}
				for i, raw := range selected {
					key, _ := raw.(string)
					if !slices.Contains(names, key) || slices.Contains(selected[:i], raw) {
						return errors.New("invalid flow target")
					}
				}
			}
			if value, _ := in.Value("confirmation"); value != nil {
				_, err := parseConfirmation(fmt.Sprint(value))
				return err
			}
			return nil
		}}); err != nil {
			return err
		}
		if err := s.OnWrite("app_operations", "输出键在流程内唯一，使用字母或下划线开头的标识符，最多 64 个字符。", engine.WriteHooks{ValidateInput: func(_ context.Context, in engine.WriteInput) error {
			if value, _ := in.Value("output_key"); value != nil {
				key, ok := value.(string)
				if !ok || key == "__proto__" || !outputKeyPattern.MatchString(key) {
					return errors.New("invalid output key")
				}
			}
			return nil
		}}); err != nil {
			return err
		}
		return s.OnWrite("app_operations", "操作类型必须由当前租户的扩展提供。", engine.WriteHooks{ValidateRows: func(ctx context.Context, r engine.Runner, ids []any) error {
			tenant := ctx.Value(identity{}).(session).tenant
			for part := range slices.Chunk(ids, 200) {
				query := "SELECT 1 FROM app_operations o LEFT JOIN app_extensions e ON e.tenant_id=o.tenant_id AND e.operation_key=o.kind AND e.kind='operation' WHERE o.tenant_id=" + d.Bind(1) + " AND o.id IN (" + catalog.BindRows(d, len(part), 1, 1) + ") AND e.id IS NULL LIMIT 1"
				rows, err := r.QueryContext(ctx, query, append([]any{tenant}, part...)...)
				if err != nil {
					return err
				}
				found := rows.Next()
				if rows.Close() != nil || rows.Err() != nil || found {
					return errors.New("unknown operation")
				}
			}
			return nil
		}})
	})
	events := make([]string, len(steps))
	for i, s := range steps {
		events[i] = s.Name
	}
	event := cmsmeta.Label{Zh: "触发事件", En: "Trigger", Options: append(events, "manual")}
	collections["app_flows"] = cmsmeta.Collection{Zh: "自动化流程", En: "Flows", Display: "name", Fields: map[string]cmsmeta.Label{
		"tags":           {Zh: "流程标签", En: "Flow tags"},
		"description":    {Zh: "流程说明", En: "Flow description", Control: "textarea"},
		"location":       {Zh: "显示位置", En: "Location", Control: "flowLocation", Options: locations},
		"selection_mode": {Zh: "记录选择", En: "Selection", Control: "flowSelection", Options: []string{"required", "optional"}},
		"targets":        {Zh: "目标集合", En: "Target collections", Control: "flowTargets", Options: names},
		"confirmation":   {Zh: "确认表单", En: "Confirmation form", Control: "flowConfirmation"},
		"entry_step":     {Zh: "入口步骤", En: "Entry step"}, "name": {Zh: "流程名称", En: "Flow name"}, "event": event, "state": {Zh: "运行状态", En: "Status", Options: []string{"paused", "active"}},
	}}
	collections["app_operations"] = cmsmeta.Collection{Zh: "流程操作", En: "Operations", Display: "kind", Fields: map[string]cmsmeta.Label{
		"output_key":   {Zh: "输出键", En: "Output key", Control: "operationOutputKey"},
		"options":      {Zh: "操作参数", En: "Operation options", Control: "operationOptions"},
		"flow_id":      {Zh: "所属流程", En: "Flow"},
		"step":         {Zh: "步骤编号", En: "Step number"},
		"resolve_step": {Zh: "成功后步骤", En: "On success"},
		"reject_step":  {Zh: "条件不满足时步骤", En: "On rejection", Control: "flowReject"},
		"kind":         {Zh: "操作类型", En: "Operation", Control: "operationType"},
		"role":         {Zh: "通知角色", En: "Notify role", Control: "notificationRole"},
	}}
	collections["app_runs"] = cmsmeta.Collection{Zh: "执行记录", En: "Flow logs", Display: "flow_name", Fields: map[string]cmsmeta.Label{
		"flow_name": {Zh: "流程名称", En: "Flow name"}, "event": event, "collection": {Zh: "集合", En: "Collection"}, "item_ids": {Zh: "批量记录编号", En: "Item IDs"}, "item_id": {Zh: "记录编号", En: "Item ID"}, "actor": {Zh: "触发人", En: "Initiator"}, "created_at": {Zh: "执行时间", En: "Executed at"},
	}}
	cfg.Discovery.Overrides = append(cfg.Discovery.Overrides, engine.Resource{Table: "app_flows", Search: engine.Search{CrossField: true, Columns: []string{"name", "description", "event", "state"}}, Arrays: map[string]engine.Array{"targets": {Type: gql.String}, "tags": {Type: gql.String}}}, engine.Resource{Table: "app_runs", JSONRows: map[string]engine.JSONRows{"trace": {Fields: map[string]engine.JSONKey{
		"position": {Type: gql.Int}, "outputKey": {Type: gql.String},
		"step": {Type: gql.Int}, "kind": {Type: gql.String}, "status": {Type: gql.String}, "result": {Type: gql.String},
	}}}, Operations: []string{"get", "list", "count"}})
	return access
}

type flowOperation struct {
	hash, options, key string
	kind, role         string
	resolve, reject    int
}
type flowExecution struct {
	id    int64
	name  string
	entry int
	ops   map[int]flowOperation
}
type flowTrace struct {
	OutputKey string `json:"outputKey,omitempty"`
	Result    string `json:"result,omitempty"`
	Position  int    `json:"position"`
	Step      int    `json:"step"`
	Kind      string `json:"kind"`
	Status    string `json:"status"`
}

func flowArraySQL(d catalog.Dialect, column string) string {
	if _, ok := d.(postgres.Dialect); ok {
		return "array_to_json(" + column + ")"
	}
	return column
}

func flowApplies(raw []byte, name string) bool {
	if len(raw) == 0 {
		return name == "articles"
	}
	var targets []string
	return json.Unmarshal(raw, &targets) == nil && slices.Contains(targets, name)
}

type flowRequest struct {
	notices    mailWake
	collection string
	transition cmsmeta.Transition
	ids        []any
	flowID     int64
	raw        string
	values     map[string]any
	result     any
}

func runFlows(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant string, transition cmsmeta.Transition, id any, notices mailWake) error {
	req := flowRequest{notices: notices, collection: "articles", transition: transition, ids: []any{id}}
	return req.run(ctx, r, d, tenant)
}

// Only these event fields may be interpolated into operation options.
func (my *flowRequest) inputs(who session) (map[string]string, error) {
	payload := map[string]any{"collection": my.collection, "keys": my.ids}
	if my.transition.Name == "manual" {
		maps.Copy(payload, my.values)
		payload = map[string]any{"body": payload}
	} else {
		payload["event"] = my.transition.Name
		payload["keys"] = []string{fmt.Sprint(my.ids[0])}
		payload["payload"] = map[string]string{"status": my.transition.To}
	}
	trigger, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	actor, err := json.Marshal(map[string]any{"user": who.id, "role": who.roleID, "admin": who.role == "admin"})
	if err != nil {
		return nil, err
	}
	return map[string]string{"$trigger": string(trigger), "$accountability": string(actor)}, nil
}

// Read all active graphs once. Each operation belongs to a single flow and
// may be visited once. Removing visited nodes also bounds cycles.
func (my *flowRequest) run(ctx context.Context, r engine.Runner, d catalog.Dialect, tenant string) error {
	event := my.transition.Name
	args := []any{tenant}
	scope, checks := " WHERE f.tenant_id="+d.Bind(1)+" AND ", "0,0"
	if my.collection == "articles" && len(my.ids) > 0 {
		args = append(args, my.ids...)
		checks = "a.body_ok,a.date_ok"
		scope = ` JOIN (SELECT tenant_id, MIN(CASE WHEN trim(coalesce(body,''))='' THEN 0 ELSE 1 END) body_ok,
 MIN(CASE WHEN trim(coalesce(date,''))='' THEN 0 ELSE 1 END) date_ok FROM app_articles
 WHERE tenant_id=` + d.Bind(1) + ` AND id IN ` + catalog.BindRows(d, 1, len(my.ids), 1) + ` GROUP BY tenant_id) a ON a.tenant_id=f.tenant_id WHERE `
	}
	args = append(args, event)
	eventArg := d.Bind(len(args))
	filter := ""
	if event == "manual" {
		args = append(args, my.flowID)
		filter = " AND f.id=" + d.Bind(len(args))
		if len(my.ids) == 0 {
			filter += " AND f.selection_mode='optional'"
		}
	}

	if my.ids == nil {
		my.ids = []any{}
	}
	var id, batch any
	if len(my.ids) == 1 {
		id = my.ids[0]
	} else {
		raw, err := json.Marshal(my.ids)
		if err != nil {
			return err
		}
		batch = string(raw)
	}
	rows, err := r.QueryContext(ctx, `SELECT f.id,f.name,f.entry_step,o.step,coalesce(o.resolve_step,0),coalesce(o.reject_step,0),
 CASE WHEN e.enabled=1 THEN o.kind ELSE '' END,coalesce(o.role,''),coalesce(p.archive_hash,''),o.options,coalesce(o.output_key,''),
 `+checks+`,CASE WHEN o.step=f.entry_step THEN `+flowArraySQL(d, "f.targets")+` END,CASE WHEN f.event='manual' AND o.step=f.entry_step THEN f.confirmation END
 FROM app_flows f JOIN app_operations o ON o.flow_id=f.id AND o.tenant_id=f.tenant_id
 LEFT JOIN app_extensions e ON e.tenant_id=f.tenant_id AND e.operation_key=o.kind AND e.kind='operation'
 LEFT JOIN app_extension_packages p ON p.tenant_id=e.tenant_id AND p.installation=e.id
`+scope+` f.event=`+eventArg+filter+" AND f.state='active' ORDER BY f.id", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var flows []flowExecution
	var body, date int
	for rows.Next() {
		var flow flowExecution
		var op flowOperation
		var step int
		var options, form, targets []byte
		if err := rows.Scan(&flow.id, &flow.name, &flow.entry, &step, &op.resolve, &op.reject, &op.kind, &op.role, &op.hash, &options, &op.key, &body, &date, &targets, &form); err != nil {
			return err
		}
		if event == "manual" && step == flow.entry {
			if !flowApplies(targets, my.collection) {
				return errors.New("manual flow unavailable")
			}
			cfg, err := parseConfirmation(string(form))
			if err != nil {
				return err
			}
			my.values, err = cfg.values(my.raw)
			if err != nil {
				return err
			}
		}
		if len(options) > 0 {
			op.options = string(options)
		} else {
			op.options = "{}"
		}
		if len(flows) == 0 || flows[len(flows)-1].id != flow.id {
			flow.ops = map[int]flowOperation{}
			flows = append(flows, flow)
		}
		flows[len(flows)-1].ops[step] = op
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if event == "manual" && len(flows) != 1 {
		return errors.New("manual flow unavailable")
	}
	b := d.Bind
	who := ctx.Value(identity{}).(session)
	var inputs map[string]string
	for _, flow := range flows {
		var trace []flowTrace
		var data map[string]string
		size := 0
		for step := flow.entry; step != 0; {
			op, ok := flow.ops[step]
			if !ok {
				return errors.New("invalid flow path")
			}
			delete(flow.ops, step)
			next, status := op.resolve, "resolve"
			var result string
			if (my.collection != "articles" || len(my.ids) == 0) && (op.kind == "notify" || op.kind == "requireBody" || op.kind == "requireDate") {
				return errors.New("operation requires articles")
			}
			switch op.kind {
			case "requireBody", "requireDate":
				if op.kind == "requireBody" && body == 0 || op.kind == "requireDate" && date == 0 {
					if op.reject == 0 {
						return errors.New("flow condition failed")
					}
					next, status = op.reject, "reject"
				}
			case "notify":
				if _, err := my.notices.insert(ctx, r, "INSERT INTO app_notifications(tenant_id,recipient,article_id,subject) SELECT u.tenant_id,u.id,a.id,"+b(1)+" FROM app_accounts u JOIN app_articles a ON a.tenant_id=u.tenant_id WHERE u.tenant_id="+b(2)+" AND u.role="+b(3)+" AND u.status='active' AND a.id IN "+catalog.BindRows(d, 1, len(my.ids), 3), append([]any{event, tenant, op.role}, my.ids...)...); err != nil {
					return err
				}
			default:
				if op.kind == "" || op.hash == "" {
					return errors.New("invalid operation")
				}
				module, err := loadOperation(ctx, r, d, tenant, op.hash)
				if err != nil || module == nil || module.id != op.kind {
					return errors.New("operation failed")
				}
				if data == nil {
					if inputs == nil {
						inputs, err = my.inputs(who)
						if err != nil {
							return err
						}
					}
					data = maps.Clone(inputs)
					data["$last"] = "null"
					if len(trace) == 0 {
						data["$last"] = inputs["$trigger"]
					}
				}
				result, err = module.invoke(ctx, "", op.options, data)
				if err != nil {
					if !errors.Is(err, rejectedOperation) || op.reject == 0 {
						return errors.New("operation failed")
					}
					next, status = op.reject, "reject"
				}
			}
			if result != "" {
				size += len(result)
				if size > 1<<20 {
					return errors.New("operation failed")
				}
				key := op.key
				if key == "" {
					key = strconv.Itoa(step)
				}
				data[key] = result
			}
			if data != nil {
				data["$last"] = cmp.Or(result, "null")
			}
			trace = append(trace, flowTrace{OutputKey: op.key, Position: len(trace) + 1, Step: step, Kind: op.kind, Status: status, Result: result})
			step = next
		}
		if last := trace[len(trace)-1].Result; last != "" {
			my.result = last
		}
		raw, err := json.Marshal(trace)
		if err != nil {
			return err
		}
		if _, err := r.ExecContext(ctx, "INSERT INTO app_runs(tenant_id,flow_name,event,collection,item_id,item_ids,actor,trace) VALUES "+catalog.BindRows(d, 1, 8, 0), tenant, flow.name, event, my.collection, id, batch, who.id, string(raw)); err != nil {
			return err
		}
	}
	return nil
}
