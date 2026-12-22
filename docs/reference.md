# API 速查

按任务找到引擎入口和 GraphQL 参数。下文用 `products` 表举例，当前实例公开的名称、类型和默认值以 [GraphiQL 自省](operations.md#graphiql-自省)为准。

## Go 入口

| 任务 | 调用方式 |
| --- | --- |
| 从连接池构建引擎 | [`gql2sql.New(ctx, db, dialect, config)`](guide/connect.md) |
| 执行查询或突变 | [`engine.Execute(ctx, document, name, variables)`](operations.md) |
| 复用宿主事务 | [`engine.ExecuteOn(ctx, runner, document, name, variables)`](transactions.md) |
| 登记写入回调 | [`schema.OnWrite(table, description, hooks)`](transactions.md#写入输入校验) |
| 接入受管写入 | [`cfg.Writes = gqlhooks.New(notes)`](dbhooks.md#配置一张表) |
| 提交后通知 | [`gql2sql.AfterCommit(ctx, notify)`](transactions.md#事务提交后通知) |
| 接收快照 | [`engine.Subscribe(ctx, document, name, variables)`](subscriptions.md) |
| 使用 HTTP、SSE 或 WebSocket | [将引擎挂到 `/graphql`](http.md) |

`document` 是完整的 GraphQL 文档。只有一个操作时 `name` 可以传 `""`，没有变量时 `variables` 传 `nil`。执行后检查 `result.Errors`，即使 HTTP 状态码是 200 也需要检查。

## 查询参数

| 任务 | 写法 |
| --- | --- |
| [按主键查询](guide/read.md#按主键查询) | `products(id: 1) { name }` |
| [条件筛选](guide/read.md#按条件筛选) | `products(where: {price: {lte: 5}}) { name }` |
| [排序与偏移](guide/page.md#按价格排序) | `products(orderBy: {price: desc}, limit: 10, offset: 0) { id }` |
| [游标分页](guide/page.md#获取第一页) | `products(limit: 10, after: $after) { id cursor }` |
| [关联查询](relations.md) | `products { name category { name } }` |
| [嵌套集合](many.md) | `products { tags(limit: 3) { name } }` |
| [计数与求和](stats.md) | `products { countRows sumPrice }` |

表的根字段始终返回列表。单值关联可能为 `null`，集合关联没有匹配记录时返回 `[]`。

高级查询见[列间比较](operations.md#列间比较)、[全文检索](operations.md#全文检索)、[递归关系](operations.md#递归关系)、[JSON 数组](operations.md#json-对象数组)、[窗口计算](operations.md#窗口计算字段)和[多列公式](stats.md#多列聚合)。

## 写入动作

在 `mutation` 中选定一个动作。写入后默认返回可读的受影响记录。

| 任务 | 参数 |
| --- | --- |
| [新增一条或多条](guide/write.md#新增一件商品) | `insert` |
| [修改指定记录](guide/write.md#修改指定记录) | `id` 与 `update` |
| [受管表更新或软删除](dbhooks.md#用版本更新和删除) | `id` 与 `update` 或 `delete: true`。启用乐观锁后必填 `expectedVersion` |
| [受管表批量修改](dbhooks.md#批量修改) | `changes` 每项传 `id`、`patch` 及已启用的 `expectedVersion` |
| [恢复和永久清理](dbhooks.md#恢复和永久清理) | 需要软删除标记，`restore` 与 `purge` 按操作单独开放和授权 |
| [按条件更新或删除](operations.md#写入) | `where` 与 `update` 或 `delete: true`，用 `expectedCount` 检查数量 |
| [批量修改不同记录](operations.md#写入) | `changes` |
| [同时写入关联记录](operations.md#关联写入) | 在 `insert` 或 `update` 中使用关系名，如 `category: {connect: 8}` |
| [只写入，不回读](operations.md#写入后不回读) | `returnRows: false` |

## 常用配置

| 需要控制的内容 | 配置 |
| --- | --- |
| [公开的表、列和关系](discovery.md) | `Resources` 显式声明，或用 `Discovery` 调整自动发现 |
| [表前缀与公开名称](spec/01-naming.md) | `StripTablePrefixes`、`Resource.PublicName` |
| [身份和读写范围](policy.md) | `Authenticate`、`Policy`、`ReadOnly` |
| [默认页长和最大页长](operations.md#读取与分页) | `DefaultLimit`、`MaxLimit` |
| [订阅刷新间隔](subscriptions.md) | `Refresh` |
| [查询结果缓存](cache.md) | `Revision`、`Resource.CacheTTL` |

需要调用外部服务、生成迁移或添加业务动作时，先查看[扩展入口](extensions.md#选择注册入口)。
