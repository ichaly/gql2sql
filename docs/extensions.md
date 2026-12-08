# 扩展字段与业务动作

例如，给 Product 注册以 name 为键的 label 加载器后，客户端可以选取计算字段：

```graphql
{ listProduct(first: 10) { name label } }
```

- `Resource.Loaders` 将计算字段关联到父记录的键。一次调用接收当前 Runner 和一批去重后的键；返回值按键分配，缺项为 null。默认输出 String，可声明 GraphQL 对象类型。加载器应在数据库查询或外部请求中执行相同的身份约束。
- `Config.Actions` 登记带类型、参数和所属资源的业务 mutation。回调接收本次事务和已经计算的 Grant，业务代码负责状态机、行条件及第三方副作用。需要可靠投递的外部操作应使用应用事务 outbox。

| 接口 | 挂载位置 | 适用场景 |
|---|---|---|
| `Loader{Key, Type, Load}` | `Resource.Loaders["label"]`，对象字段 | 商品展示名、根据本页 ID 批量取附加信息 |
| `Action{Resource, Type, Args, Run}` | `Config.Actions["retire"]`，Mutation 根字段 | 下架操作，需要校验状态和业务权限 |

加载器按字符串键回填，多个父对象具有相同键时共享返回值。实现需在一次回调中收集数据，逐键查询会重新引入 N+1。自定义类型使用 `github.com/graphql-go/graphql` 的输出类型。只有注册的字段、参数和返回类型会进入 schema。业务动作使用回调收到的 Runner 执行 SQL，在条件里应用 Grant 的租户和行范围，并绑定参数。若状态只能通过业务动作修改，应通过 Writable 或 Operations 同步收紧普通 CRUD。

[加载器代码示例](../engine_test.go) · [业务动作代码示例](../transport_test.go)

[返回模块目录](../README.md)
