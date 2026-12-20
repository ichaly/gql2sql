# 网关组合与跨模块关系

第一次组合两个引擎时，可以先运行[文章和作者的双库示例](modules.md)。用同一组数据对比模块直连和网关查询。

单独提供服务时直接挂载 Engine。可选模块 `gitee.com/ichaly/gql2sql/extensions/gateway` 复用 Nautilus 发现各服务的 Schema，组合 Query 和 Mutation。重复根字段会阻止启动。订阅使用引擎直连入口，跨服务写入由各服务分别提交事务。

独立组合调用 `gateway.Compose(ctx, cfg)`。由[控制台](console.md)按发布版本选择下游时，宿主在 `console.Open` 前设置 `opts.Registry.Gateway = cfg`。两种场景共用同一个组合器，下游地址、认证和传输均由宿主提供。

原先通过 `gateway.New` 传入 URL 列表的宿主，改用 `gateway.Compose`。把每个地址写入 `gateway.Config.Services` 中一个有唯一名称的 `gateway.Service`，将原传输器传给 `Config.Transport`。纯 HTTPS 服务与本地引擎共用[同一配置](#关系配置)。

## 组合入口的公开范围

客户端向组合入口发送标准自省查询。组合后的 Query 和 Mutation 列出各服务实际提供的根字段，跨服务关联参数从目标集合取得。组合入口不提供 Subscription、增量响应指令 `@defer` 和单服务的 `@columns`。需要订阅或列说明时请求对应引擎。

Nautilus 内置的 `Query.node` 仅回显输入的 ID，网关已从自省和文档校验中移除该入口。业务服务的同名根会与组合库冲突，组合时报告服务名。可在该服务的 Resource.PublicName 配置公开名，例如 `graphNodes`。业务查询仍可使用响应别名 `node: graphNodes(id: 1) { id }`，命中时返回单元素列表。

同一变量可以同时传给根字段和跨库关联。网关按选中的操作一次校验并转换变量，再并行读取。嵌套对象和列表不会在各服务中重复就地转换。操作的变量值、授权和结果按请求隔离。发布的类型描述静态范围，当前请求能读写哪些行仍由各服务的策略决定。

## Apollo 子图

要让 Apollo Gateway 调用一个引擎实例，在宿主给该实例的 `Config.Extensions` 注册 `gateway.Subgraph`。不注册时不会出现联邦协议字段。现有 Nautilus 网关仍然负责组合普通 GraphQL 服务。子图注册是面向外部 Apollo 路由器的独立能力。

```go
subgraph := gateway.Subgraph{
    Keys: map[string]string{"users": "", "products": ""},
    Authorize: authorizeRouter,
}
cfg.Extensions = append(cfg.Extensions, subgraph.Register)
```

`authorizeRouter` 的签名是 `func(context.Context) error`。宿主须验证请求来自获准的调用方。每次读取定义和批量实体时都检查，包括已经缓存定义的请求。子图定义包含该实例公开的 schema，Keys 只限定可按键解析的实体。不同可见范围应分别构建实例。

```graphql
query Discover {
  _service { sdl }
}
query Entities($refs: [_Any!]!) {
  _entities(representations: $refs) {
    __typename
    ... on Users { id name }
    ... on Products { id name }
  }
}
```

```json
{
  "refs": [
    {"__typename": "Products", "id": "3"},
    {"__typename": "Users", "id": "1"},
    {"__typename": "Products", "id": "3"}
  ]
}
```

- Keys 使用物理表名，空值选择单列主键。可以指定另一个已公开且具有独立唯一索引的字符串或 ID 列。实体引用使用自省类型和公开字段名。复合键暂未支持。
- 每次最多传 200 项，每种实体还受该表分页上限约束。引擎按类型批量读取，保留位置和重复项。缺失或不满足行条件时，对应位置为 null。调用方传来的其他属性不能替代选集回读。字段授权失败会报错。
- 当上游服务已返回某个 ID，Apollo 合并结果时可能保留该 ID，只将本服务缺失的属性置空。每个提供 ID 的服务也必须执行授权。
- Version 默认为 `v2.5`。按物理路径在 Fields 设置指令，例如 `map[string]gateway.FederationField{"users.email": {Shareable: true, Tags: []string{"contact"}}}`。Inaccessible 影响组合后的 API。直接访问源服务仍受源服务自身的公开范围和权限控制。
- 协议字段只在 Query 上生效。普通表根仍用小驼峰，按主键查询时无匹配返回空列表。

## 跨服务突变

宿主可以在委派任务的网关请求上设置 [WithWritesHeld](extensions.md#委派工作流的写入审批)。网关选定操作后，在分派到第一个本地或 HTTPS 服务前检查当前请求。即使命中查询计划缓存，受限突变也会返回 `mutation requires approval`，不会发送下游请求。读取仍按原权限执行。

```go
held := engine.WithWritesHeld(r.Context())
handler.ServeHTTP(w, r.WithContext(held))
```

这里的 handler 是 Compose 返回的处理器。限制只作用于本次请求及其派生上下文。宿主在批准后使用新授权请求执行已核准的操作。Go 的上下文不会自动跨网络传输，独立部署的入口需自行鉴权。见[组合网关测试](../extensions/gateway/mutation_test.go)。

同一个 Mutation 文档中，按实际选中的根字段顺序依次调用服务。把同一服务的根字段放在一起，保留该服务自己的事务边界。若选择顺序是甲、乙、甲，网关在执行前拒绝，调用方应先确定业务次序，再拆成独立请求。配置变更和[外部突变](extensions.md#外部突变的事务边界)各自必须单独执行。查询仍可并行。

例如工单服务 app 与备注服务 ledger 分别公开 tickets 与 notes。

```graphql
mutation ResolveAndNote {
  tickets(id: 1, update: {status: "resolved"}) { id status }
  notes(insert: {id: 2, body: "sorted out"}) { id }
}
```

组合 schema 不接受的字段和变量在写入前被拒绝。各服务在执行时独立检查权限、约束并提交。若工单成功，备注失败，网关停止后续调用，返回工单列表以及带有 `extensions.failedService = "ledger"`、`extensions.completedServices = ["app"]` 的错误。保留下游错误路径和已有扩展信息。第一项就失败时成功列表为空。

没有跨服务回滚保证。成功列表仅表示已成功返回的服务，出现超时或连接中断时不能由此推断失败服务的写入状态。调用方应先核对实际结果，避免重复写入。见[三库验证](../extensions/gateway/mutation_test.go)。

## 关系配置

例如在订单资源上登记 `References: map[string]string{"customer": "customer_id"}`。订单服务会生成可授权的 `customerKey: ID` 字段，底层列可以留在公开字段白名单之外。使用以下配置在组合入口生成可自省的 `Orders.customer: Customers`：

```go
handler, err := gateway.Compose(ctx, gateway.Config{
    Services: []gateway.Service{
        {Name: "orders", Local: orders},
        {Name: "crm", URL: crmURL},
    },
    Relations: map[string]string{"orders.Orders.customer": "crm.Customers.id"},
    Token: downstreamToken,
})
if err != nil { return err }
mux.Handle("/graphql", authenticate(handler))
```

## 服务发现与批量读取

纯网关给每个服务填写 HTTPS 地址即可，无需数据库连接。服务的多个副本共用稳定地址。单值关系指向目标资源的公开单列主键。目标字段的类型必须为 `ID` 或 `ID!`，主键的 `in` 过滤输入必须为 `[ID!]`，集合须支持 `limit`。目标服务启用 `NumericScalars` 后，数值主键的输出不再是 `ID`，无法作为单值关系的目标，网关会在启动时拒绝该配置。网关启动时检查关系两端和批量查询能力。列表查询在当前请求内对同一关联投影的键去重，每批最多 200 个键。目标服务设有更低的单页上限时，网关只补查本批尚未返回的键。每次沿用相同条件和身份。实际返回少于目标默认页长或本次已观察到的最大页长时，该批结束。网关也支持按来源关联键统计后批量加载目标。按远端属性分组及跨库求和仍需业务单独提供。

## 跨模块凭据与行权限

本地引擎沿用已认证的请求 context。远端调用前，宿主可用 `Token(ctx, service, schema) (string, error)` 为具名目标取得凭据。启动自省使用 `schema=true` 的只读身份，业务请求使用当前用户的凭据。目标服务负责验证签名、签发者、受众和有效期，验证用户对当前租户的访问权，再调用 Engine。单租户可省略租户。已有凭据交换或服务身份中间件也可通过 `Transport` 接入。

读取订单关系时，订单策略收到关系名、引用键字段和底层列名。只有通过策略的订单行会参与批量读取。客户服务对列表动作、目标字段、主键过滤和租户独立执行自己的策略。目标行不可见时关系为 `null`，字段拒绝或凭据失效时返回 GraphQL 错误。所有用户共享组合 Schema。网关最多缓存 256 个查询计划，每次请求都重新执行认证与权限检查。

## 筛选跨服务关联

网关从目标集合自省取得关联参数。目标支持同类型的 `and` 条件时，关联字段提供目标的 `where` 输入。仅当目标公开 `unrestricted` 时才提供同名参数。客户端可以像下面这样查询分析服务中的客户。

```graphql
query OrdersWithCustomer($filter: CustomersWhere) {
  orders {
    id
    customer(where: $filter) { name }
  }
}
```

```json
{"filter":{"createdAt":{"lt":"2026-01-01"}}}
```

网关按批次把关联主键集合与客户过滤条件取交集。客户不匹配时保留订单并返回 `customer: null`。订单的 `where` 只约束订单。目标服务负责校验查询分区和字段权限。若目标允许申请豁免，`customer(unrestricted: true)` 仍须目标服务为当前身份授予 `AllowUnboundedRead`，租户范围照常生效。

## 关联全文搜索

目标根列表提供 `search: String` 时，网关在单值和集合关联上公开相同参数。单值无匹配时返回 `null`，集合无匹配时返回 `[]`。两种情况都保留父行。目标服务负责分词、相关度和搜索列权限。空搜索词会报错。不需要搜索时省略参数。

以下示例假设客户服务为客户资料配置了全文搜索，订单服务以客户编号关联客户。

```graphql
query Find($term: String!) {
  orders(orderBy: {id: asc}) {
    customer(search: $term) { id }
  }
}
```

若关联目标是集合，可以在同一关联字段上指定 `orderBy: {searchRank: desc}` 和 `limit: 1`，为每个父键取相关度最高的一项。参见[三库回归](spec/22-compatibility.md#跨服务全文搜索)。

## 跨服务一对多集合

例如在客户服务的客户资源登记 `References: map[string]string{"orders": "id"}`，订单服务公开可过滤的外键 `customerId`。在网关的 `Relations` 中登记以下映射。末尾的 `[]` 只用于配置，查询字段名保持 `orders`。

```go
Relations: map[string]string{
    "crm.Customers.orders": "sales.Orders.customerId[]",
},
```

```graphql
query Purchases($filter: OrdersWhere, $size: Int!) {
  customers(orderBy: {id: asc}) {
    id
    latest: orders(where: $filter, orderBy: {amount: desc}, limit: $size) { id amount }
    totals: orders { countRows sumAmount }
  }
}
```

```json
{"filter":{"amount":{"gte":3}},"size":1}
```

`latest` 按客户分别筛选和截断，无匹配时返回 `[]`。`totals` 统计该客户的所有可见订单，不受另一个别名的筛选影响。目标集合须支持 `where.and` 和目标列的 `eq`，匹配类型为 Int、String 或 ID。关系自省沿用目标集合的列表类型和可用参数，包括 `where`、`orderBy`、`offset`、`limit`、`after`、`before`、`distinct` 和目标公开的 `bucket`、`timeZone`、`unrestricted`。是否能按外键筛选由目标服务判断。来源引用键权限照常生效。

每个关联投影先去重父键。连续发往同一目标服务的单值和集合关联可以共用一次请求，每批最多 50 个根字段。单值关联的每个别名独立查询最多 200 个键，集合关联每个父键各占一个根字段。例如 20 位客户各查一次明细和合计会产生 40 个页面，普通选集仅需一次远端请求。每个页面的筛选、排序、游标和结果分别处理，目标引擎将同批根查询合并成一条 SQL。嵌套关联在本批全部页面上再次批量读取。若多根文档超出引擎的长度或选集预算，网关在发送前缩小批次。不同请求与不同服务之间没有一致性快照。参见[三库和 HTTPS 测试](../extensions/gateway/collection_test.go)。

### 续读每位客户的订单

目标服务支持游标时，首次查询省略两个位置变量。下一页把末行的 `cursor` 传给 `after`，上一页把首行的 `cursor` 传给 `before`，两者不能同时使用。

```graphql
query OrderPage($id: ID!, $after: ID, $before: ID) {
  customers(id: $id) {
    orders(orderBy: {amount: desc}, limit: 1, after: $after, before: $before) {
      id cursor
    }
  }
}
```

目标服务签发的加密游标包含父键条件。更换客户、排序或筛选后须从第一页重新查询。需要同时续读多位客户时，对每位客户使用独立根别名和对应的游标变量。直接按主键升序时也可使用目标服务支持的原始主键，例如 `customers { orders(after: 1, limit: 1) { id } }` 在每位客户下独立取主键大于 1 的第一条订单。

### 每位客户金额最高的月份

订单服务公开时间戳分组列 `placedAt` 和求和指标 `sumAmount` 后，可对每位客户分别取金额最高的月份。以下查询按上海时间统计 2024 年第一季度，金额相同取较早月份。无订单的客户保留，`peak` 为空列表。

```graphql
query PeakMonth {
  customers(orderBy: {id: asc}) {
    id
    peak: orders(
      where: {placedAt: {gte: "2023-12-31 16:00:00", lt: "2024-03-31 16:00:00"}}
      bucket: {placedAt: month}
      timeZone: "Asia/Shanghai"
      orderBy: [{sumAmount: desc}, {placedAt: asc}]
      limit: 1
    ) { month: placedAt sumAmount countRows }
  }
}
```

非 UTC 分组沿用目标服务的[时区边界预算](spec/08-aggregate.md#日历分组)。上海可省略时间条件，纽约全时段超出预算时须在 `where` 顶层用 UTC 日期限定范围。若同时筛选 `customerId`，网关将客户端的同名条件并入 `and`，保留时间边界和已有条件。分组、排序和分页由订单服务执行。此处按每位客户的订单分组，不能据此跨客户按订单字段合并统计。

## 按关联键统计

在订单资源中把 `customer_id` 加入 `Fields` 和 `Groups`，把 `amount` 加入 `Fields` 和 `Sums`。保留 `References` 中的客户关联。

```graphql
query SalesByCustomer {
  orders(orderBy: {sumAmount: desc}) {
    buyer: customer { name }
    countRows
    sumAmount
  }
}
```

订单服务先按可见订单的客户编号分组。网关用这些编号批量查询客户。不同编号即使显示同名客户也各占一组。没有编号与客户不可见的组都会显示空关联，订单金额保持原值。筛选订单请用订单的 `where`，关联上的条件只影响客户回填。显式传入 `distinct` 时须包含 `customerId`。仅有全局计数权限不能按客户分组。

## 服务故障

远程服务无法访问时，网关在 GraphQL 错误的 `extensions.code` 中返回 `SERVICE_UNAVAILABLE`。下游先超时返回 `SERVICE_TIMEOUT`，可通过 `Config.Transport` 的 `ResponseHeaderTimeout` 限制等待响应头的时间。网关 HTTP 客户端的总超时为 10 秒。调用方上下文取消或超时返回 `REQUEST_CANCELED`。下游正常返回的 GraphQL 错误保留原有信息。

查询时，网关保留其他服务已成功返回的数据。失败服务的根字段显式返回 `null`，即使下游声明为非空列表。客户端需要检查 `errors`。例如 `{ sales:orders { buyer:customer { name } } }` 的第一笔订单查不到客户时，`buyer` 为 `null`。若原因是服务超时，还会返回路径为 `["sales",0,"buyer"]` 的错误。多行引用同一客户时，每个失败位置各有一条错误。已完成的批次保留结果，空外键和跳过的字段不报错。

查询的非空集合加载失败时，沿自省类型向上找到最近的可空字段并返回 `null`。若路径上全部非空，网关将对应根字段置为 `null`，保留同一服务的其他根。错误路径仍指向实际失败的集合。写入和调用方取消不做部分恢复。

## 组合不同数据库

组合入口保留每个目标服务的文本运算符。标准 SQLite 使用 `TextComparison`，支持正则的 MySQL 和 SQLite 使用 `RegexTextComparison`，额外支持 `similar` 的 PostgreSQL 使用 `SimilarTextComparison`。例如下面的查询在 PostgreSQL 对用户姓名做正则匹配，同时在 SQLite 精确匹配日志动作。

```graphql
query Dashboard($pattern: SimilarTextComparison!, $literal: TextComparison!) {
  users(where: {fullName: $pattern}) { id }
  auditLogs(where: {action: $literal}) { id }
}
```

```json
{"pattern":{"regex":"^User 1$"},"literal":{"eq":"CREATE"}}
```

[三库查询](../extensions/gateway/multidb_test.go)和[跨服务筛选](../extensions/gateway/partition_test.go)由仓库根目录的 `sh scripts/test.sh` 在临时库执行。组合仍要求不同服务的根字段和关系所属类型可区分。

## 部署

| 部署形态 | 如何建立入口 |
|---|---|
| 单个模块 | 直接挂载 Engine |
| 纯网关 | 服务清单全部为具名 URL，远端启动自省提供 schema |
| 根服务 | 在同一份清单登记本地 Engine 和其他模块，用 Compose 返回的 handler 提供组合 schema |

模块由部署配置登记，多个副本由服务地址后的负载均衡处理。业务关系由带模块名的坐标显式声明，仅合并根字段不会产生跨服务连接。下游 schema 或服务清单改变后重新组合并部署入口。

从仓库根目录运行 `(cd extensions/gateway && go test -v -run '^TestCasbinPolicy$' .)` 可验证订单联查客户和撤销字段权限后的结果。[双模块授权测试](../extensions/gateway/auth_test.go) · [远端 HTTPS 及凭据测试](../extensions/gateway/relation_test.go)

[返回模块目录](../README.md)
