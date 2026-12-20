# 源码导读

第一次读这个项目，可以先运行 `go run ./examples`，再打开[商品样例](../examples/main.go)。其中的建表语句是输入，`engine.New` 生成 GraphQL schema，`e.Execute` 执行商品查询。沿着这两个调用，便能分别看到引擎如何理解一张表，以及它如何读取一页数据。

## 跟读一次查询

```sh
go run ./examples -query '{ products(limit: 2) { name category { name } tags { name } } summary:products { countRows sumPrice } }'
```

1. [engine.go](../engine.go) 从数据库读取列、键、关系和资源配置。
2. [table_schema.go](../table_schema.go) 将列、比较符、聚合指标及关系声明为 GraphQL 类型。校验和 SQL 编译共用这些声明。
3. [operation.go](../operation.go) 按文档和操作名复用 GraphQL 执行计划。每次执行都会重新绑定变量并检查权限。
4. [table_query.go](../table_query.go) 将每个根字段编译为参数化选择，在根字段解析结束后一次发往数据库。关联在目标表权限范围内独立排序、分页。多根结果或关联通过数据库的 JSON 函数装配，简单的单根查询可直接读取行。
5. [result_row.go](../result_row.go) 为选中的列建立一份字段名到位置的索引。每行按位置保存值，GraphQL 执行器按字段取值，组装最终响应。

写入由 [table_mutation.go](../table_mutation.go) 按方言和权限使用 `RETURNING` 或事务内回读。订阅由 [subscription.go](../subscription.go) 定时用同一套查询编译器刷新并比较快照。

## 按职责定位

| 内容 | 代码 |
|---|---|
| 数据库发现、外键与中间表 | [discovery.go](../discovery.go) · [relation.go](../relation.go) · [many.go](../many.go) |
| 变量、片段、过滤条件 | [selection.go](../selection.go) · [predicate.go](../predicate.go) |
| 权限与宿主扩展 | [policy.go](../policy.go) · [业务动作](../action.go) · [Casbin 适配器](../auth/auth.go) |
| 宿主扩展注册与受权查询 | [extension.go](../extension.go) · [字段与关系描述](../field_info.go) |
| 查询结果缓存与版本 | [依赖收集和缓存](../cache.go) · [gocache 适配器](../extensions/cache/cache.go) · [触发器扩展](../extensions/trigger/trigger.go) |
| 可选扩展 | [结构迁移](../extensions/migrate/migrate.go) · [OpenAPI](../extensions/openapi/source.go) |
| 示例包 | [集合展示元数据](../examples/cmsmeta/cms.go) · [文件分段读取](../examples/files/chunks.go) |
| 业务实现示例 | [CMS 宿主](../examples/cms/main.go) 配置资源、角色和动作，[前端](../examples/cms/ui/src/App.vue) 消费公开 GraphQL 接口 |
| 三种数据库的 SQL 差异 | [PostgreSQL](../dialect/postgres/postgres.go) · [MySQL](../dialect/mysql/mysql.go) · [SQLite](../dialect/sqlite/sqlite.go) |
| 网络请求与业务网关 | [HTTP](../http.go) · [WebSocket](../websocket.go) · [跨服务关联](../extensions/gateway/relation.go) |

## 用样例和测试对照行为

| 阅读目标 | 代码入口 |
|---|---|
| 最小可运行应用 | [商品与标签](../examples/main.go) 支持命令行查询，也提供控制台演示数据。运行方法见[商品示例](../examples/README.md)。 |
| 验证自动生成的接口 | [discovery_test.go](../discovery_test.go) 覆盖自动发现和排除配置；[engine_test.go](../engine_test.go) 验证查询授权与缓存；[operation_test.go](../operation_test.go) 验证文档限制与操作选择。 |
| 验证本地关联、事务及 HTTP | [many_test.go](../many_test.go) 覆盖中间表、自关联和 SQL 次数；[gorm_test.go](../gorm_test.go) 演示 GORM 与引擎共享事务并回滚；[transport_test.go](../transport_test.go) 覆盖 HTTP、SSE 和事务原子性。[触发器集成](../extensions/trigger/integration_test.go)核对三库读写、版本与回滚。 |
| 验证权限与网关 | [适配器测试](../auth/auth_test.go) 验证 Casbin 接口行为；[网关授权测试](../extensions/gateway/auth_test.go)、[组合测试](../extensions/gateway/gateway_test.go)、[跨服务关系测试](../extensions/gateway/relation_test.go) 分别展示模块策略、两个服务的组合以及关联回填和批量请求次数。 |
| 复现性能与回归验证 | [performance_test.go](../performance_test.go) 比较不同数据库的并发分页；[soak_test.go](../soak_test.go) 测量 PostgreSQL 持续 HTTP 负载。[test.sh](../scripts/test.sh) 准备临时数据库并验证两个模块，测量环境见[验证记录](verification.md)。 |

[返回项目首页与功能文档](../README.md)

## 配置控制台的调用路径

| 入口 | 职责 |
|---|---|
| extensions/console/ui/src | Vue 资源编辑、关系配置、版本历史和 GraphQL 客户端 |
| [extensions/console/ui.go](../extensions/console/ui.go) | 分发业务请求，校验页面和静态资源的管理权限 |
| [extensions/console/schema.go](../extensions/console/schema.go) | 管理 GraphQL 的输入、输出和根字段 |
| [extensions/console/workspace.go](../extensions/console/workspace.go) | 鉴权、预览、发布、回滚和多实例刷新 |
| [extensions/console/document.go](../extensions/console/document.go) | 将管理员声明与宿主配置合并为引擎 Config |
| [extensions/console/store.go](../extensions/console/store.go) | 初始化配置存储、条件写入版本及分页读取 |
| [extensions/gateway/workspace.go](../extensions/gateway/workspace.go) | 把宿主允许的服务接入可视化组合 |
