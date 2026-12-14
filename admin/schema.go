package admin

import (
	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// Shared coordinates use the same descriptions in the editor and introspection.
var descriptions = map[string]string{
	"engineConfig":          "读取模块的草稿、已发布配置和当前实例加载的版本。",
	"engineCatalog":         "列出物理表、列、约束及宿主锁定的范围。",
	"engineConfigHistory":   "按版本倒序读取配置历史，支持按版本定位。",
	"previewEngineConfig":   "验证候选配置并列出公开 schema 的变化。",
	"saveEngineConfigDraft": "按预期版本保存配置草稿。",
	"publishEngineConfig":   "发布指定草稿并在当前实例加载。",
	"restoreEngineConfig":   "从已发布的历史版本恢复配置。",
	"module":                "配置所属的模块名。", "input": "本次配置操作的输入。",
	"first": "历史记录条数，默认 20，取值 1 至 100。", "after": "读取早于此版本的历史记录。",
	"revision": "配置版本号。", "expectedRevision": "要求当前最新版本与此值一致。",
	"sourceRevision": "发布或恢复所依据的版本号。", "publishedRevision": "最近发布的版本号。",
	"loadedRevision": "当前实例实际加载的版本号。", "publishedDocument": "最近发布的配置 JSON。",
	"document": "本版本的配置文档。", "documents": "允许客户端执行的完整 GraphQL 文档。",
	"actor": "执行该配置操作的身份。", "kind": "配置版本的操作类型。", "createdAt": "创建该版本的时间。",
	"name": "资源、表、列或关系的名称。", "fields": "允许公开的列。", "field": "在对象上公开的关系字段名。",
	"table": "物理表名。", "tables": "参与发现的物理表。", "tenant": "用于租户隔离的列。",
	"column": "物理列名。", "columns": "数据库列及其元数据。", "target": "外键引用的目标列。",
	"from": "关系的来源端。", "to": "关系的目标端。", "set": "替换多对多成员的 mutation 名。",
	"foreignKeys": "数据库声明的外键。", "uniqueKeys": "各唯一约束包含的列。",
	"comment": "数据库中的表或列注释。", "type": "数据库列类型。", "required": "该列是否要求非空。",
	"default": "数据库是否提供默认值。", "generated": "是否为数据库生成列。", "primary": "是否属于主键。",
	"resources": "资源配置或当前已公开的资源。", "output": "当前 schema 的输出字段，包含关系及聚合。",
	"operations": "允许的操作名：get、list、count、stats、create、update、delete。",
	"writable":   "允许写入的业务列。", "groups": "允许分组的列。", "sums": "允许执行数值聚合的列。",
	"joins": "显式声明的同库连接。", "references": "供网关关联的键。", "relations": "公开的关系映射。",
	"many": "通过中间表连接的多对多关系。", "exclude": "从自动发现中排除的表或表名加列名。",
	"gateway": "组合服务及跨服务关系配置。", "services": "已登记的服务名。", "actions": "已登记的自定义写操作。",
	"loaders": "按字段名登记的批量加载器。", "errorSink": "接收引擎错误的宿主处理器名。",
	"policy": "附加权限策略名。", "cache": "查询缓存的修订号来源名。", "bindings": "可选的宿主绑定。",
	"policies": "已登记的权限策略名。", "caches": "已登记的修订号来源名。", "errors": "已登记的错误处理器名。",
	"refreshMs": "订阅轮询间隔，单位毫秒，0 关闭订阅，启用时至少 10。",
	"locked":    "宿主设置的公开范围限制。", "lockedFields": "宿主禁止公开的列。", "viewKey": "只读视图的唯一键。空字符串表示无键，普通表为 null。",
	"added": "候选配置新增的 schema 项。", "removed": "候选配置移除的 schema 项。",
}

func input(name string, fields map[string]gql.Input) *gql.InputObject {
	f := gql.InputObjectConfigFieldMap{}
	for key, t := range fields {
		f[key] = &gql.InputObjectFieldConfig{Type: t, Description: descriptions[key]}
	}
	return gql.NewInputObject(gql.InputObjectConfig{Name: "EngineAdmin" + name + "Input", Fields: f})
}
func output(name string, fields map[string]gql.Output) *gql.Object {
	f := gql.Fields{}
	for key, t := range fields {
		f[key] = &gql.Field{Type: t, Description: descriptions[key]}
	}
	return gql.NewObject(gql.ObjectConfig{Name: "EngineAdmin" + name, Fields: f})
}
func (my *Workspace) roots() *engine.Management {
	list, req := gql.NewList, gql.NewNonNull
	str, id := gql.String, gql.ID
	texts := list(req(str))
	join := input("Join", map[string]gql.Input{"name": req(str), "column": req(str), "table": req(str)})
	col := input("Column", map[string]gql.Input{"name": req(str), "column": req(str)})
	end := input("End", map[string]gql.Input{"field": str, "table": req(str), "column": req(str)})
	many := input("Many", map[string]gql.Input{"table": req(str), "tenant": str, "set": str, "from": req(end), "to": req(end)})
	resource := input("Resource", map[string]gql.Input{"name": str, "table": req(str), "tenant": str, "fields": texts, "operations": texts, "writable": texts, "groups": texts, "sums": texts, "loaders": texts, "references": list(req(col)), "relations": list(req(col)), "joins": list(req(join))})
	link := input("Link", map[string]gql.Input{"from": req(str), "to": req(str)})
	gateway := input("Gateway", map[string]gql.Input{"services": texts, "relations": list(req(link))})
	document := input("Document", map[string]gql.Input{"tables": texts, "errorSink": str, "gateway": gateway, "exclude": texts, "resources": list(req(resource)), "many": list(req(many)), "refreshMs": gql.Int, "policy": str, "cache": str, "actions": texts, "documents": texts})
	vers := output("Version", map[string]gql.Output{"revision": id, "document": str, "kind": str, "actor": str, "sourceRevision": id, "createdAt": str})
	public := output("PublicResource", map[string]gql.Output{"table": str, "name": str, "tenant": str, "fields": texts, "output": texts})
	bindings := output("Bindings", map[string]gql.Output{"policies": texts, "caches": texts, "actions": texts, "services": texts, "errors": texts})
	state := output("State", map[string]gql.Output{"revision": id, "document": str, "kind": str, "publishedRevision": id, "publishedDocument": str, "resources": list(public), "locked": texts, "bindings": bindings, "loadedRevision": id})
	column := output("Column", map[string]gql.Output{"name": str, "comment": str, "type": str, "required": gql.Boolean, "default": gql.Boolean, "primary": gql.Boolean, "generated": gql.Boolean})
	fk := output("ForeignKey", map[string]gql.Output{"column": str, "table": str, "target": str})
	table := output("Table", map[string]gql.Output{"name": str, "viewKey": str, "comment": str, "columns": list(column), "locked": gql.Boolean, "lockedFields": texts, "foreignKeys": list(fk), "uniqueKeys": list(texts), "loaders": texts})
	roots := &engine.Management{Queries: gql.Fields{}, Mutations: gql.Fields{}}
	field := func(fields gql.Fields, name string, t gql.Output, args map[string]gql.Input) {
		params := gql.FieldConfigArgument{}
		for k, a := range args {
			params[k] = &gql.ArgumentConfig{Type: a, Description: descriptions[k]}
		}
		fields[name] = &gql.Field{Type: t, Args: params, Description: descriptions[name], Resolve: func(p gql.ResolveParams) (any, error) { return my.resolve(name, p) }}
	}
	module := map[string]gql.Input{"module": req(str)}
	field(roots.Queries, "engineConfig", state, module)
	field(roots.Queries, "engineCatalog", list(table), module)
	field(roots.Queries, "engineConfigHistory", list(vers), map[string]gql.Input{"module": req(str), "first": gql.Int, "after": id, "revision": id})
	field(roots.Queries, "previewEngineConfig", output("Diff", map[string]gql.Output{"added": texts, "removed": texts}), map[string]gql.Input{"input": req(input("Preview", map[string]gql.Input{"module": req(str), "document": req(document)}))})
	field(roots.Mutations, "saveEngineConfigDraft", vers, map[string]gql.Input{"input": req(input("Draft", map[string]gql.Input{"module": req(str), "expectedRevision": req(id), "document": req(document)}))})
	publish := map[string]gql.Input{"input": req(input("Publish", map[string]gql.Input{"module": req(str), "expectedRevision": req(id), "sourceRevision": req(id)}))}
	field(roots.Mutations, "publishEngineConfig", vers, publish)
	field(roots.Mutations, "restoreEngineConfig", vers, publish)
	return roots
}
