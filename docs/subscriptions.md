# 最新快照订阅

```graphql
subscription Inventory {
  products(where: {stock: {gt: 0}}, order_by: {id: asc}, limit: 20) {
    id name stock
  }
}
```

将 `Config.Refresh` 设置为至少 10ms 的正间隔后，GraphiQL 的 Subscription 类型会列出可订阅的表集合和按主键返回单对象的入口。例如 `subscription { products_by_id(id: 1) { stock } }` 只跟踪一个商品。一个订阅操作选择一个根字段，可在其下选择多个字段和关系。订阅与查询共用字段、参数、行权限及 SQL 编译器。每次刷新执行一次快照查询，首先推送初始结果，之后仅在可见结果改变时推送。轮询之间的中间状态可能合并。

GraphiQL 的 HTTP 地址与 WebSocket 地址指向同一 `/graphql` 路径。将客户端的 `subscriptionUrl` 设为对应的 `ws://` 或 `wss://` 地址，子协议为 `graphql-transport-ws`。身份沿用宿主为握手请求建立的 context，同源应用可使用会话 cookie。连接可以同时运行多个有独立 ID 的操作；客户端发送 complete 或断开连接即取消操作。

HTTP 客户端也可用带有 `Accept: text/event-stream` 的 POST，Go 宿主可直接调用 `Subscribe(ctx, document, name, variables)` 并取消 context。默认每实例最多 128 个活动快照订阅。网关按服务组合查询和变更，实时订阅连接所属引擎。[HTTP 示例](http.md)
