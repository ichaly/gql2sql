# HTTP、错误与 SSE

Engine 实现 http.Handler。把验证身份的中间件放在 handler 前面，再由 Policy 从 context 读取会话。以下请求假设宿主已经把引擎挂到 /graphql，TOKEN 是宿主签发的凭据。

```sh
curl -sS http://localhost:8080/graphql \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"query":"query Page($n:Int){products(limit:$n){id name}}","operationName":"Page","variables":{"n":10}}'
```

## 请求限制与错误

普通 GraphQL HTTP 请求使用 POST 和 application/json。同一路径也接受 GraphiQL 的 WebSocket 握手，使用 graphql-transport-ws 子协议。请求体最大 1 MiB，超过限制或 JSON 非法返回 400，方法错误返回 405，媒体类型错误返回 415。常规请求执行超时 15 秒，响应标记 Cache-Control: no-store。客户端还要读取 GraphQL 响应中的 errors，包括 HTTP 200 时的校验、权限和执行错误。宿主可通过 Config.OnError 接收底层错误用于日志。

```sh
curl -N http://localhost:8080/graphql \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -H 'Accept: text/event-stream' \
  -d '{"query":"subscription { products(limit:10){id name} }"}'
```

启用订阅后，next 事件的 data 是 GraphQL JSON 结果。错误结果会终止订阅；正常结束时服务可发送 complete。取消请求释放订阅槽位。代理需支持流式刷新和写入 deadline。Go 客户端也可直接调用 Execute、ExecuteOn 或 Subscribe。

[订阅设置](subscriptions.md) · [HTTP 端到端测试](../transport_test.go) · [返回模块目录](../README.md)
