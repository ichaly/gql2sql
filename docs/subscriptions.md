# 最新快照订阅

库存看板需要先显示当前库存，再随数据变化刷新。快照订阅会立即返回第一份结果，此后只在可见内容变化时推送。两次刷新之间的中间状态可能合并。

## 启用订阅

在启动服务时设置 `Config.Refresh`，例如 `time.Second`。刷新间隔最短为 10 毫秒。构建引擎后，在 GraphiQL 的 `Subscription` 类型下检查可订阅的表和参数。

下面的订阅适用于 `stock` 为 GraphQL `Int` 的商品表。命令行商品示例没有启用订阅，请在已开启订阅的服务上运行。

```graphql
subscription Inventory {
  products(where: {stock: {gt: 0}}, orderBy: {id: asc}, limit: 20) {
    id name stock
  }
}
```

按主键订阅仍返回列表。例如 `subscription { products(id: 1) { stock } }` 只跟踪一个商品。一个订阅操作选择一个根字段，可在其下选择多个字段和关系。订阅与查询共用字段、参数、行权限及 SQL 编译器。

## 刷新与权限

首帧直接读取。多个客户端同时刷新同一种表查询时，引擎先分别鉴权，再将相同 SQL 的不同参数合并到一次数据库请求中。每个订阅分别处理结果和游标，取消一个订阅不会中断其他人。若可见性还取决于外部会话设置，请通过 `Grant.Partition` 标记，相关请求保持独立。见[合批条件与验证](spec/16-subscription.md#poll-batch)。

`Subscribe` 返回后，调用方可以复用或修改传入的变量。引擎只保存该操作声明的变量，嵌套列表和输入对象在启动时复制一次。改变筛选、排序或字段条件需要重新订阅。后续每一轮仍由宿主验证身份和权限。条件指令的 `Boolean` 变量只能传布尔值，不能用字符串或数字代替。

## 连接和取消

GraphiQL 的 HTTP 地址与 WebSocket 地址指向同一 `/graphql` 路径。将客户端的 `subscriptionUrl` 设为对应的 `ws://` 或 `wss://` 地址，子协议为 `graphql-transport-ws`。身份沿用宿主为握手请求建立的 context，同源应用可使用会话 cookie。连接可以同时运行多个有独立 ID 的操作；客户端发送 complete 或断开连接即取消操作。

HTTP 客户端也可用带有 `Accept: text/event-stream` 的 POST，Go 宿主可直接调用 `Subscribe(ctx, document, name, variables)` 并取消 context。默认每实例最多 128 个活动快照订阅。网关按服务组合查询和变更，实时订阅连接所属引擎。[HTTP 示例](http.md)

## 断线重连

订阅根列表可以选择 [`cursor`](guide/page.md)，重连后用末行游标作为 `after`，订阅该位置之后的结果。游标按排序值定位，无法补发断线期间的每次变更。需要重新观察原页面时保留原查询参数。
