# 查询缓存与失效

引擎默认直读业务表。已验证的 GraphQL 文档始终可以复用，变量绑定和授权每次执行。结果缓存与文档缓存独立。

## 没有触发器时

允许短暂旧数据的普通字典可以显式设置有效期。例如以下配置让国家列表最多沿用 5 秒内的查询结果。

```go
cfg := gql2sql.Config{
    Policy: authorize,
    Discovery: &gql2sql.Discovery{Overrides: []gql2sql.Resource{
        {Table: "countries", CacheTTL: 5 * time.Second},
    }},
}
```

只在没有配置 `Config.Revision` 时使用有效期。零值直读，负数拒绝构建。多表取所有实际依赖中最短的有效期，任一未开启就整次直读。有效期从开始查询算起，命中不会续期。其他进程写入和本进程突变都可能在到期前读到旧值。涉及租户、行权限、权限分区、订阅刷新或需要写后立即可见的业务不能依靠有效期。

## 使用可靠版本源

宿主也可以把覆盖全部写入的版本读取函数赋给 `Config.Revision`，例如[触发器扩展](change.md)返回的函数。引擎每次把本次 SQL 涉及的物理表及各自的授权租户一次传入。外部写入、关联表和权限依赖都需要覆盖，回滚不得推进已提交的版本。

`Config.CacheTables` 可将启用范围限制到指定物理表的根查询。未指定时允许所有符合条件的根查询。只允许商品列表使用缓存时，关联的品牌表依然需要提供版本。一次请求如有多个表查询根，整个批次共用一次版本校验。命中时执行一条版本 SQL，未命中时再执行一条数据 SQL。

## 缓存范围与容量

- 单根普通主键点查直接读取业务表。带关联、筛选或额外权限依赖的查询按实际依赖判断。
- `ExecuteOn`、事务内读取、突变回读、视图、动态 SQL 计算字段和表函数不使用结果缓存。外部加载器始终在本次请求内执行。
- 结果键覆盖实际 SQL、绑定值、物理资源、各层授权范围和版本。额外会话可见性需要正确设置 `Grant.Partition` 并隔离数据库会话。无法表示时不要缓存。
- 每个引擎最多保存 256 份原始结果。单批超过 1 MiB 不保存。版本变化后旧键不再命中，旧数据由 LRU 淘汰。

## 版本源不可用时

版本为空、缺少任一依赖或读取出错时，本次读写都跳过结果缓存，直接执行业务 SQL。错误通过 `Config.OnError` 报告。即使配置过有效期也不会临时改用旧结果。其他可以完整校验的查询照常使用缓存。

```sh
go test -run '^Test(CacheTTL|RevisionBatch|PolicyBeforeCache)$' .
(cd extensions/trigger && go test -run '^Test(ClockMoveRollbackAndRecovery|DependencyGraph|Migration)$' .)
```

[引擎专项](../cache_test.go) · [三库版本与回滚](../extensions/trigger/integration_test.go) · [上游缓存对照](spec/22-compatibility.md#查询缓存作用域) · [返回模块目录](../README.md)
