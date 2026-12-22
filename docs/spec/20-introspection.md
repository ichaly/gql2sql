# 自省

[写入生命周期](dbhooks.md)补充约定。仅启用版本的表公开 `expectedVersion`，批量修改的每一项都声明为 `Int!`。托管列从写入输入中移除。恢复与清理需要删除标记和明确的操作声明，默认不出现在自省中。

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

自动推断只填充未指定的列集合，显式空白名单保持为空。窗口、关联与写入输入类型在构建时按资源和方言能力登记，使用标准客户端从真实自省重建 Schema 校验。[本轮复核](core-review.md#engine-paths)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[引擎精简前后的三组自省对照](22-compatibility.md#engine-size)覆盖自动发现、表前缀、外键、数组、JSON 成员、数值标量和订阅。比较完整结构、类型、说明和参数，只消除具名成员的枚举顺序差异。

## 业务目录与配置 {#business-catalog}

[资源发现](../../discovery_test.go)和控制台共用 `Config.CatalogTables`。按物理表名排除 `__gql2sql_` 命名空间，再计算公开名。普通表可按主键查询，命中返回单元素列表。启用版本扩展后，[共享版本表](../../extensions/trigger/migration_test.go)不能显式注册，也不会出现在业务自省或管理目录中。

[控制台客户端](../../tests/client/management.mjs)从真实自省重建输入类型。指定 `tables` 时，字段排除仍然生效。混用整表排除时预览和保存均失败，修订号不变。JSON 导入先校验，失败时保留编辑中的配置。

## 多实例与模块组合 {#module-composition}

[双库示例](../modules.md)的内容实例只发布文章、CMS 元数据和文章订阅，人员实例只发布作者查询。网关组合两个查询入口并生成 `Articles.author`，保留直接访问来源键的权限边界。三个入口均不提供写入。

- [标准客户端](../../tests/client/modules.mjs)用三个入口各自的真实自省重建 Schema，校验并执行示例中的三份查询。直连内容实例不能选择跨库作者对象，人员实例没有 CMS 元数据。两个实例的类型互不泄漏。
- [并发隔离](../../examples/modules/main_test.go)使用相同操作分别读取两个租户，忽略客户端自报的租户，检查未发布文章不可见、作者停用时文章保留且关联为空。每个有效请求观察到两页数据，缺少身份时返回错误且没有数据页。页数按 `QueryObserver` 统计。
- 2026-12-20，示例通过纯 Go 测试、竞态、vet、构建和 `sh scripts/test-client.sh`。本机切换 A、B 并实测组合查询及内容模块的 SSE 订阅首帧。多库方言组合的既有证据见[多库查询](22-compatibility.md#跨数据源筛选与多库查询)。

## 按实例发布

[控制台开关](../../extensions/console/ui_test.go)默认为关闭。未启用时，业务 schema 不包含任何控制台管理字段和输入类型，宿主独立注册的迁移字段保持可用。启用后，管理字段随共享 schema 自省公开，管理解析器逐次校验模块权限。网关组合只允许本地工作区提供管理接口，不转发下游的管理根字段或专属类型。

GraphJin 的部分测试要求按请求角色隐藏操作。项目的自省描述实例固定发布的能力，角色授权在执行时生效。需要隐藏操作的宿主按公开范围构建实例，按当前身份选择。角色变化不能复用旧范围的实例选择结果。撤销操作时先构建新实例，成功后再切换。重载失败仍使用旧实例，此时撤权必须由执行授权保证。

[OpenAPI 写入测试](../../tests/graphjin/console_openapi_test.go)通过 HTTP 核对只读与可写两份自省，重载失败仍可调用旧操作。成功撤销后原操作不可见且无法调用，不新增外部请求和事件，未撤销操作仍可见。

管理操作名只在相应根类型占用名称。业务字段 `Profiles.engineConfig` 可与控制台根 `Query.engineConfig` 同名。字段处于公开范围内时，其坐标及参数必须出现在配置预览和目录摘要的输入中。未挂载管理接口的业务实例在未知字段提示中也应列出该列。验证见[工作区](../../extensions/console/workspace_test.go)、[网关](../../tests/graphjin/console_gateway_test.go)和[校验缓存](../../operation_test.go)。

## 查询示例

[文件源](../extensions.md)按实际登记的公开名生成自省示例。管理端另可查询[已加载的注册文档](../console.md#已加载的注册文档)，业务端无需公开白名单。

[生成逻辑](../../query_examples.go)在扩展注册显示列后运行。复用已公开的名称、列、关系和聚合定义。列表最多示范四个字段，根和子列表页长分别不超过 10 和 5，服从实例上限。仅对登记过显示列的父级示范名称。递归、同一目标的多条路径、复合关联和需要分区条件的表不推测关联示例。统计选用实际存在的主键计数或行数，再选择一个非主外键的求和指标。未开启的操作不生成。

[上游目录示例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/catalog/table_links_test.go#L96-L155)通过目录卡片提供查询。项目用标准自省字段说明，按命名规约替换下划线，保留根列表、单个父对象与子列表。[五份文档](../../tests/graphjin/table_links_test.go)分别在对应根或关联字段的说明中逐字匹配，随后三库各执行一条 SQL，独立核对账户、七条订阅、统计和每个父级的子项上限。[边界测试](../../query_examples_test.go)检查同表两条外键、自关联、隐藏列、禁用聚合和页长 2。自省零业务 SQL。CMS [客户端验收](../../tests/cms/content.spec.ts)从 GraphQL.js 重建 schema，校验生成的文档，再执行商品列表、分类和统计，通过独立 SQL 比较全部值与顺序。SQLite 示例库实测 138 份，其中关联 60 份。

[商品示例契约测试](v1.md#自省生成查询与真实执行)从标准自省构造两个租户的比较、值列表及排序查询。

## 查询结果列

[使用方法](../operations.md#查询结果列) · [引擎测试](../../result_columns_test.go) · [GraphJin 三库对照](../../tests/graphjin/result_columns_test.go)

[上游 result_columns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/result_columns_test.go)通过结果对象读取列角色。项目通过可自省的 `@columns` 选择此能力，响应使用标准 extensions。只有执行成功才遍历已授权投影，复用分页观察器的路径，无须重新解析文档、扫描返回行或访问物理目录。

三库按项目命名规则把 plan_id、mrr_cents、renews_at 转为小驼峰，核对六列的路径、角色、源类型以及 countId、sumMrrCents 的聚合名称。两次读取各一条数据 SQL，另查父子关系、金额、时间和新增行。突变必须成功并只返回一个列表元素，不附带列说明。额外验证别名、重复片段、变量省略、无匹配结果、缓存和拒绝访问。[网关自省](../../extensions/gateway/gateway_test.go)验证未合并结果扩展的入口不公布该指令。

Apple M1 Max、SQLite 临时库、50 行两列，执行 `go test -run '^$' -bench '^(BenchmarkList|BenchmarkResultColumns)$' -benchtime=250ms -count=3 .`。三轮中位数，普通列表 93.6 µs、59,126 B、824 次分配，带列说明 95.0 µs、59,881 B、832 次分配。未计入 HTTP 编码。

## I01 根类型与宿主自省文件 {#i01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ __schema { queryType { name } mutationType { name } subscriptionType { name } } }
```

- 变量 `{}`
- 预期结果　完整实例返回 Query、Mutation、Subscription。禁用刷新后订阅类型为 null。
- 执行检查　不查业务表。[宿主导出](../operations.md#导出自省文件)通过同一个 Execute 入口执行标准文档，I01 对比导出 JSON 和运行时完整自省。文档未登记或认证失败时禁止导出。上游 TestIntrospection 保留原文件读回断言，只验证存在且非空。客户端另用 GraphQL.js 重建 schema。
- 原文与断言　[TestEnableSchema](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L273) · [TestIntrospection](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/intro_test.go#L46)

### 物理目录恢复

[工作区](../../extensions/console/workspace.go)把目录快照与运行实例一起发布。普通刷新、预览、配置发布沿用当前目录。使用快照后，主动重载须显式传入新快照，不能静默退回实时发现。轮询只引用工作区选项，旧快照可随旧实例释放。

[三库重载测试](../../tests/graphjin/dynamic_test.go)保持公开字段 `name` 不变，把物理列从 `Name` 改为 `name`。占用唯一连接时完成初始化和切换，核对无连接等待、代次变化、结果列表和实际 SQL 引用。损坏快照或不匹配的绑定不能替换已发布版本。

[宿主恢复流程](../discovery.md#catalog)支持普通表、显式视图、列与主键、单列和复合外键、唯一约束与注释。[三库测试](../../catalog_snapshot_test.go)占用唯一连接，核对恢复与普通资源构建没有额外连接等待，自省与实时发现一致。插入新数据后，同一请求的表和视图只发一条数据 SQL，租户条件按当前请求生效。

[上游数据回放](../../tests/graphjin/replay_test.go)的 native_reads/catalog 先用实时发现执行首份文档，再用恢复实例执行第二份。三库均经显式翻译，各执行一条 SQL，与独立查询的商品编号和名称一致。上游要求单对象，项目固定返回列表，严格断言保留差异。文件使用项目自己的格式。

Apple M1 Max、SQLite 临时文件、12 张含自引用外键与唯一约束的表，`go test -run '^$' -bench '^BenchmarkCatalog$' -benchtime=500ms -count=3 .` 中位数。实时构建 2.019 ms、877489 B、15380 次分配。校验并恢复内存中的文件再构建 1.412 ms、840760 B、14463 次分配。未计入采集和文件读取时间。

## I02 列表包装与参数 {#i02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ __type(name: "Query") { fields { name args { name description } type { kind ofType { kind ofType { kind ofType { name } } } } } } }
```

- 变量 `{}`
- 预期结果　products 类型依次为 NON_NULL、LIST、NON_NULL、Products。没有 products_by_id。
- 执行检查　核对三个根，检查参数说明、默认值、互斥约束。区分仅 get、仅 list 和两者都允许。
- 原文与断言　项目新增需求，无上游原例

## I03 输入白名单与指令 {#i03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ __type(name: "ProductsWhere") { inputFields { name } } __schema { directives { name locations } } }
```

- 变量 `{}`
- 预期结果　有 price，无 tenantId。存在 skip 和 include，未注册扩展不可见。
- 执行检查　重建客户端 schema 校验文档。只调自省时零业务 SQL，执行时仍须授权。
- 原文与断言　项目新增需求，无上游原例

## I04 表前缀和公开字段映射 {#i04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

本例把订单行物理表改名为 `sales.biz_shop_order_items`，无独立 schema 的库只使用表名部分。采用[前缀示例](01-naming.md)，复合键仍为 `order_id` 和 `line`。

```graphql
query Items($orderId: ID!) {
  orderItems(where: {orderId: {eq: $orderId}}) { orderId line }
}
```

- 变量 `{"orderId":"7"}`
- 预期结果　`orderItems` 返回订单 7 的第 1、2 行。自省只公布 `orderItems`、`OrderItems` 和 `orderId`，旧字段名和带前缀的别名不能通过校验。
- 执行检查　同库一条 SQL，参数绑定到原表的 `order_id`。交换前缀顺序结果相同。改为空列表后只公布 `bizShopOrderItems`。显式命名为 `shopLines` 时只公布该名。自动发现和显式资源分别验证。
- 边界检查　按命名表复测重复前缀、大小写和未命中。增加物理列 `sys_code` 后公开名应为 `sysCode`。加入同名映射表、传入空前缀或剥离后名称为空，均应在构建阶段失败。
- 原文与断言　项目新增需求，无上游原例。
