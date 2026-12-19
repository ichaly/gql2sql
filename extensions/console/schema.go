package console

import (
	"maps"

	engine "gitee.com/ichaly/gql2sql"
	gql "github.com/gql-go/graphql"
)

// Shared coordinates use the same descriptions in the editor and introspection.
var descriptions = map[string]string{
	"engineConfigEvents": "本工作区最近的配置操作，按完成时间倒序，最多保留 100 条。不含配置和错误正文。",
	"changeCount":        "相对于当前加载版本有变化的顶层配置项数，失败时为零。",
	"errorCount":         "本次配置操作返回的错误数。",
	"addedDocuments":     "相对于当前版本新增的文档签名。",
	"removedDocuments":   "相对于当前版本移除的文档签名。",
	"engineConfig":       "读取模块的草稿、已发布配置和当前实例加载的版本。",
	"estimatedRows":      "数据库统计的表行数估计，统计缺失时为 null。",
	"engineNamespace":    "汇总当前模块的管理目录。",
	"tableCount":         "物理表与登记视图总数，不含引擎内部表。", "estimatedTables": "具有行数估计的目录项数量。",
	"limit": "返回的最多项数，正整数，省略时读取全部剩余项。", "offset": "跳过的目录项数量，默认为零。",
	"engineCatalog":         "列出物理表、列、约束及宿主锁定的范围。先按匹配分降序，同分按物理表名升序。",
	"score":                 "物理表名匹配分。完整匹配 3，前缀 2，其他包含 1，无搜索条件 0。",
	"engineConfigHistory":   "按版本倒序读取配置历史，支持按版本定位。",
	"previewEngineConfig":   "验证候选配置并列出公开 schema 的变化。",
	"saveEngineConfigDraft": "按预期版本保存配置草稿。",
	"publishEngineConfig":   "发布指定草稿并在当前实例加载。",
	"restoreEngineConfig":   "从已发布的历史版本恢复配置。",
	"module":                "配置所属的模块名。", "input": "本次配置操作的输入。",
	"first": "历史记录条数，默认 20，取值 1 至 100。", "after": "读取早于此版本的历史记录。",
	"revision": "配置版本号。", "expectedRevision": "要求当前最新版本与此值一致。",
	"sourceRevision": "发布或恢复所依据的版本号。", "publishedRevision": "最近发布的版本号。",
	"previewId": "当前工作区内的预览编号，仅预览者可用于发布或回滚。", "expiresAt": "预览到期时间（UTC）。", "catalogRevision": "业务字段、参数坐标和配置正文的 SHA-256 摘要。",
	"loadedDocuments": "当前实例实际登记的 GraphQL 文档，按原文排序，不含运行时缓存和草稿。",
	"sourceHash":      "完整文档原始 UTF-8 字节的 SHA-256，含空白与注释。",
	"variables":       "变量名和声明类型，不含默认值。", "typeCondition": "片段适用的公开类型名。",
	"operation": "操作类型。", "fragments": "文档中定义的命名片段。",
	"loadedSources": "当前实例已加载的数据源名，首项为本地模块，其余按配置顺序排列。",
	"generation":    "当前进程中成功加载的序号，进程重启后重新计数。", "coordinateHash": "当前已加载的字段和参数坐标的 SHA-256 摘要。",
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
	"operations": "资源允许的操作或文档中定义的操作。",
	"search":     "跨字段搜索的物理列，省略时继承，空列表关闭。不能改写宿主的全文索引配置。", "conditional": "允许逐行条件投影的标量列，输出类型变为可空。", "writable": "允许写入的业务列。", "groups": "允许分组的列。", "sums": "允许执行数值聚合的列。",
	"joins": "显式声明的同库连接。", "references": "供网关关联的键。", "relations": "公开的关系映射。",
	"many": "通过中间表连接的多对多关系。", "exclude": "从自动发现中排除的表或表名加列名。",
	"gateway": "组合服务及跨服务关系配置。", "services": "已登记的服务名。", "actions": "已登记的自定义写操作。",
	"loaders": "按字段名登记的批量加载器。", "errorSink": "接收引擎错误的宿主处理器名。",
	"policy": "附加权限策略名。", "cacheStore": "宿主登记的结果缓存存储名。", "revisionSource": "宿主登记的数据版本源名。", "cacheSeconds": "缓存有效期秒数。未设置时继承，零表示不允许仅按时间复用。", "cacheTables": "允许使用结果缓存的根表。省略时继承，空列表全部直读。", "bindings": "可选的宿主绑定。",
	"policies": "已登记的权限策略名。", "cacheStores": "已登记的结果缓存存储。", "revisionSources": "已登记的数据版本来源。", "errors": "已登记的错误处理器名。",
	"readOnly": "停用本数据源的全部业务突变，仍可读取、订阅和管理配置。", "hostReadOnly": "宿主已锁定数据源只读。",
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
	resource := input("Resource", map[string]gql.Input{"cacheSeconds": gql.Int, "name": str, "table": req(str), "tenant": str, "fields": texts, "operations": texts, "writable": texts, "conditional": texts, "search": texts, "groups": texts, "sums": texts, "loaders": texts, "references": list(req(col)), "relations": list(req(col)), "joins": list(req(join))})
	link := input("Link", map[string]gql.Input{"from": req(str), "to": req(str)})
	gateway := input("Gateway", map[string]gql.Input{"services": texts, "relations": list(req(link))})
	document := input("Document", map[string]gql.Input{"tables": texts, "errorSink": str, "gateway": gateway, "exclude": texts, "resources": list(req(resource)), "many": list(req(many)), "readOnly": gql.Boolean, "refreshMs": gql.Int, "policy": str, "cacheStore": str, "revisionSource": str, "cacheTables": texts, "actions": texts, "documents": texts})
	vers := output("Version", map[string]gql.Output{"revision": id, "document": str, "kind": str, "actor": str, "sourceRevision": id, "createdAt": str})
	public := output("PublicResource", map[string]gql.Output{"table": str, "name": str, "tenant": str, "fields": texts, "output": texts})
	bindings := output("Bindings", map[string]gql.Output{"policies": texts, "cacheStores": texts, "revisionSources": texts, "cacheTables": texts, "actions": texts, "services": texts, "errors": texts})
	operation := output("RegisteredOperation", map[string]gql.Output{"name": req(str), "operation": req(str), "variables": req(texts)})
	fragment := output("RegisteredFragment", map[string]gql.Output{"name": req(str), "typeCondition": req(str)})
	registered := output("RegisteredDocument", map[string]gql.Output{"sourceHash": req(str), "operations": req(list(req(operation))), "fragments": req(list(req(fragment)))})
	loaded := map[string]gql.Output{"catalogRevision": str, "loadedDocuments": req(list(req(registered))), "loadedRevision": id, "loadedSources": req(list(req(str))), "generation": id, "coordinateHash": str, "resources": list(public)}
	stateFields := maps.Clone(loaded)
	maps.Copy(stateFields, map[string]gql.Output{"revision": id, "document": str, "kind": str, "publishedRevision": id, "publishedDocument": str, "locked": texts, "bindings": bindings, "hostReadOnly": gql.Boolean})
	state := output("State", stateFields)
	column := output("Column", map[string]gql.Output{"name": str, "comment": str, "type": str, "required": gql.Boolean, "default": gql.Boolean, "primary": gql.Boolean, "generated": gql.Boolean})
	fk := output("ForeignKey", map[string]gql.Output{"column": str, "table": str, "target": str})
	table := output("Table", map[string]gql.Output{"score": req(gql.Int), "estimatedRows": str, "name": str, "viewKey": str, "comment": str, "columns": list(column), "locked": gql.Boolean, "lockedFields": texts, "foreignKeys": list(fk), "uniqueKeys": list(texts), "loaders": texts})
	roots := &engine.Management{Queries: gql.Fields{}, Mutations: gql.Fields{}, Subscriptions: gql.Fields{}}
	field := func(fields gql.Fields, name string, t gql.Output, args map[string]gql.Input) {
		params := gql.FieldConfigArgument{}
		for k, a := range args {
			params[k] = &gql.ArgumentConfig{Type: a, Description: descriptions[k]}
		}
		fields[name] = &gql.Field{Type: t, Args: params, Description: descriptions[name], Resolve: func(p gql.ResolveParams) (any, error) { return my.resolve(name, p) }}
	}
	module := map[string]gql.Input{"module": req(str)}
	field(roots.Queries, "engineConfig", state, module)
	field(roots.Subscriptions, "engineConfig", output("Loaded", loaded), module)
	roots.Subscriptions["engineConfig"].Description = "订阅本实例已加载的配置与资源，未发布的草稿不触发通知。"
	field(roots.Queries, "engineNamespace", output("Namespace", map[string]gql.Output{"module": req(str), "tableCount": req(gql.Int), "estimatedTables": req(gql.Int)}), module)
	field(roots.Queries, "engineCatalog", list(table), map[string]gql.Input{"module": req(str), "limit": gql.Int, "offset": gql.Int, "search": str})
	roots.Queries["engineCatalog"].Args["search"].Description = "物理表名包含的文本，忽略大小写和两端空白，分页前匹配。"
	event := output("ConfigEvent", map[string]gql.Output{"operation": req(str), "createdAt": req(str), "revision": id, "changeCount": req(gql.Int), "errorCount": req(gql.Int)})
	for _, group := range []gql.Fields{roots.Queries, roots.Subscriptions} {
		field(group, "engineConfigEvents", req(list(req(event))), map[string]gql.Input{"module": req(str), "first": gql.Int})
	}
	field(roots.Queries, "engineConfigHistory", list(vers), map[string]gql.Input{"module": req(str), "first": gql.Int, "after": id, "revision": id})
	field(roots.Queries, "previewEngineConfig", output("Diff", map[string]gql.Output{"previewId": req(id), "expiresAt": req(str), "catalogRevision": req(str), "added": texts, "removed": texts, "addedDocuments": req(list(req(registered))), "removedDocuments": req(list(req(registered)))}), map[string]gql.Input{"input": req(input("Preview", map[string]gql.Input{"module": req(str), "document": req(document)}))})
	field(roots.Mutations, "saveEngineConfigDraft", vers, map[string]gql.Input{"input": req(input("Draft", map[string]gql.Input{"module": req(str), "expectedRevision": req(id), "document": req(document)}))})
	publish := map[string]gql.Input{"input": req(input("Publish", map[string]gql.Input{"module": req(str), "expectedRevision": req(id), "sourceRevision": req(id), "previewId": req(id)}))}
	field(roots.Mutations, "publishEngineConfig", vers, publish)
	field(roots.Mutations, "restoreEngineConfig", vers, publish)
	return roots
}
