# 网关组合与跨模块关系

单独提供服务时直接挂载 Engine。可选的 `gateway` 模块复用 Nautilus 发现各服务的 Schema，组合 Query 和 Mutation。重复根字段会阻止启动。订阅使用引擎直连入口，跨服务写入由各服务分别提交事务。

例如在订单资源上登记 `References: map[string]string{"customer": "customer_id"}`。订单服务会生成可授权的 `customerKey: ID` 字段，底层列可以留在公开字段白名单之外。使用以下配置在组合入口生成可自省的 `Order.customer: Customer`：

```go
handler, err := gateway.Compose(ctx, gateway.Config{
    Services: []gateway.Service{
        {Name: "orders", Local: orders},
        {Name: "crm", URL: crmURL},
    },
    Relations: map[string]string{"orders.Order.customer": "crm.Customer.id"},
    Token: downstreamToken,
})
if err != nil { return err }
mux.Handle("/graphql", authenticate(handler))
```

## 服务发现与批量读取

纯网关给每个服务填写 HTTPS 地址即可，无需数据库连接。服务的多个副本共用稳定地址。配置里的关系指向目标资源的公开单列主键，目标须开放 `list<Resource>(ids: [ID!], first: Int)`。网关启动时检查关系两端和批量查询能力。列表查询在当前请求内对同一关联投影的键去重，每 200 个键一批。这个版本支持具体对象上的多对一关系；一对多集合和跨服务聚合需由业务单独提供。

## 跨模块凭据与行权限

本地引擎沿用已认证的请求 context。远端调用前，宿主可用 `Token(ctx, service, schema) (string, error)` 为具名目标取得凭据。启动自省使用 `schema=true` 的只读身份，业务请求使用当前用户的凭据。目标服务负责验证签名、签发者、受众和有效期，验证用户对当前租户的访问权，再调用 Engine。单租户可省略租户。已有凭据交换或服务身份中间件也可通过 `Transport` 接入。

读取订单关系时，订单策略收到关系名、引用键字段和底层列名。只有通过策略的订单行会参与批量读取。客户服务对列表动作、目标字段、主键过滤和租户独立执行自己的策略。目标行不可见时关系为 `null`，字段拒绝或凭据失效时返回 GraphQL 错误。所有用户共享组合 Schema。网关最多缓存 256 个查询计划，每次请求都重新执行认证与权限检查。

| 部署形态 | 如何建立入口 |
|---|---|
| 单个模块 | 直接挂载 Engine |
| 纯网关 | 服务清单全部为具名 URL，远端启动自省提供 schema |
| 根服务 | 在同一份清单登记本地 Engine 和其他模块，用 Compose 返回的 handler 提供组合 schema |

模块由部署配置登记，多个副本由服务地址后的负载均衡处理。业务关系由带模块名的坐标显式声明，仅合并根字段不会产生跨服务连接。下游 schema 或服务清单改变后重新组合并部署入口。

从仓库根目录运行 `(cd gateway && go test -v -run '^TestCasbinPolicy$' .)` 可验证订单联查客户和撤销字段权限后的结果。[双模块授权测试](../gateway/auth_test.go) · [远端 HTTPS 及凭据测试](../gateway/relation_test.go)

[返回模块目录](../README.md)
