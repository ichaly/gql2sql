# 最新快照订阅

在已启用订阅的商品引擎上监听前 20 条记录：

```graphql
subscription Inventory { watchProduct(first: 20) { id name } }
```

## 启用条件与快照语义

`Config.Refresh` 大于零时，公开 `watch<Resource>` 最新快照订阅。通过 Go channel 或带 `Accept: text/event-stream` 的 HTTP POST 消费。按配置间隔重新鉴权、读取并比较结果。接入变更时钟后，未变化的基础结果可复用；普通账号也可直接轮询。每实例最多 128 条并行订阅。订阅会合并中间状态；持久事件重放和原生 WAL/binlog 消费不在此版本内。

给 `Config.Refresh` 传入正间隔（最短 10 ms），对应资源需开放 list。每个订阅先返回一次结果，之后只发送与上一次编码结果不同的快照。调用 Go 接口 `Subscribe(ctx, document, name, variables)` 后消费返回的 channel，结束时取消 context；执行错误会终止流。网关组合目前只合并查询与变更，订阅连接指向所属引擎。

[HTTP SSE 请求](http.md) · [外部数据库写入的修订跟踪](change.md)

[返回模块目录](../README.md)
