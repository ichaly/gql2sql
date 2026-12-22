# 查询缓存与失效

引擎默认直读业务表。重复提交相同的 GraphQL 文档时，引擎可以复用已校验的语法树和对应操作的[执行计划](spec/core-review.md#execution)。每次执行仍会绑定变量、检查权限、生成 SQL。订阅刷新也会重新授权。

## 复用查询文档

频繁按编号查询时，固定查询文本，只改变变量。这样查第 1 件和第 2 件商品可以共用执行计划，数据库仍按本次参数和权限返回结果。

```graphql
query Product($id: ID!) {
  products(id: $id) { id name }
}
```

先传 `{"id": "1"}`，下次传 `{"id": "2"}`。直接把编号拼进查询文本、改变操作名或增删空白都会形成新文档。

同一份 Schema 在进程内最多保留 256 份已校验文档。重复执行的文档优先保留，降低大量一次性查询对常用查询的影响。淘汰文档时一并释放对应的计划。APQ 和字段校验错误各自缓存，无需配置。

## 复用查询数据

**查询结果缓存需要单独启用**，只保存 SQL 返回的原始数据。每次请求仍按当前选择集处理游标、字段别名、外部加载器和最终响应。

## 没有触发器时

所有写入都在同一进程并经过同一组[写入钩子](dbhooks.md#缓存失效)时，在表上登记 `dbhooks.Invalidate()`，设置 `cfg.Writes = hooks` 和 `cfg.Revision = hooks.Revision`。多个进程共用数据库且全部接入钩子时使用[应用推进的共享版本](change.md#由应用推进版本)。只要查询涉及一张没有版本的表，就绕过结果缓存。

允许短暂旧数据的普通字典可以显式设置有效期。例如以下配置让国家列表最多沿用 5 秒内的查询结果。

```go
cfg := gql2sql.Config{
    Policy: authorize,
    Discovery: &gql2sql.Discovery{Overrides: []gql2sql.Resource{
        {Table: "countries", CacheTTL: 5 * time.Second},
    }},
}
```

没有配置 `Config.Revision` 时按有效期决定数据能否复用。零值直读，负数拒绝构建。多表取所有实际依赖中最短的有效期，任一未开启就整次直读。有效期从开始查询算起，命中不会续期。其他进程写入和本进程突变都可能在到期前读到旧值。涉及租户、行权限、权限分区、订阅刷新或需要写后立即可见的业务不能依靠有效期。

## 使用可靠版本源

宿主也可以把覆盖全部写入的版本读取函数赋给 `Config.Revision`，例如[触发器扩展](change.md)返回的函数。引擎每次把本次 SQL 涉及的物理表及各自的授权租户一次传入。外部写入、关联表和权限依赖都需要覆盖，回滚不得推进已提交的版本。

`Config.CacheTables` 可将启用范围限制到指定物理表的根查询。未指定时允许所有符合条件的根查询。只允许商品列表使用缓存时，关联的品牌表依然需要提供版本。一次请求如有多个表查询根，整个批次共用一次版本校验。使用触发器扩展时，命中执行一条版本 SQL，未命中再执行一条数据 SQL。

有版本源时仍逐次读版本。`CacheTTL` 只限制保留时间，取依赖中最短的正数，全部未指定则保留一小时。到期后即使版本相同也会重新读取。版本变化会立即切换结果键。

## 缓存范围与容量

- 单根普通主键点查直接读取业务表。带关联、筛选或额外权限依赖的查询按实际依赖判断。
- `ExecuteOn`、事务内读取、突变回读、视图、动态 SQL 计算字段和表函数不使用结果缓存。外部加载器始终在本次请求内执行。
- 结果键覆盖实际 SQL、绑定值、物理资源、各层授权范围和版本。额外会话可见性需要正确设置 `Grant.Partition` 并隔离数据库会话。无法表示时不要缓存。
- 未指定外接存储时，每个引擎用本地 LRU 保存至多 256 份数据。原始结果总量默认 32 MiB，可用 `Config.CacheBytes` 调整。命中过期条目时移除，达到容量上限时优先淘汰最久未用的条目。单批超过 1 MiB 不写任何存储。
- 一个引擎内相同键的并发未命中合并为一次数据读取。各请求独立授权、读取版本并构建响应。等待者取消可直接结束，发起者取消导致读取失败时仍有效的等待者自行读库。不同进程之间不共享进行中的查询。

## 外接存储

宿主将并发安全的存储传入 `Config.Cache`，并设置 `Config.CacheNamespace`。选择存储本身不会启用缓存。继续按上文配置版本或有效期。共享同一命名空间的实例须使用同一环境、数据库、模式、授权配置及数据版本来源。切库、恢复备份、改授权规则或更换版本源时应切换命名空间。外接存储的连接、超时、容量、凭证与关闭由宿主管理，不能同时设置 `CacheBytes`。

[可选适配器](../extensions/cache/cache.go)通过 `github.com/eko/gocache/lib/v4` 对接存储。例如宿主已有 go-redis/v9 的 `client` 时

```go
import (
    "gitee.com/ichaly/gql2sql/extensions/cache"
    redisstore "github.com/eko/gocache/store/redis/v4"
)

cfg.CacheNamespace = "prod/shop/catalog/schema3/policy7"
cfg.Cache = cache.New(redisstore.NewRedis(client))
```

若宿主统一管理进程内存，也可以注入 Ristretto v2 的 `*ristretto.Cache[string, string]`。适配器按键和值的字节数传递 cost。需要写完立即可读时给存储设置 `store.WithSynchronousSet()`。

```go
import (
    "gitee.com/ichaly/gql2sql/extensions/cache"
    "github.com/eko/gocache/lib/v4/store"
    memstore "github.com/eko/gocache/store/ristretto/v4"
)

cfg.CacheNamespace = "prod/shop/catalog/schema3/policy7"
cfg.Cache = cache.New(memstore.NewRistretto[string, string](memory, store.WithSynchronousSet()))
```

自有存储只需实现 `gql2sql.Cache` 的两个方法。未命中返回空串和 nil。值是可能包含零字节的二进制字符串，须原样保存并遵守传入的剩余有效期，读取不能续期。校验摘要用于识别损坏或错配的数据。结果可能含授权数据，存储只应向可信服务开放。见[两种后端的可执行测试](../extensions/cache/cache_test.go)及[控制台配置](console.md#查询结果缓存)。

```go
type Cache interface {
    Get(ctx context.Context, key string) (string, error)
    Set(ctx context.Context, key, value string, ttl time.Duration) error
}
```

[本机对照基准](spec/24-revisions.md#result-backends)显示，简单列表的直接读取成本已较低。优先用实际数据测量重复聚合、复杂关联和跨实例复用，再决定哪些根表开启缓存。

## 版本源不可用时

版本为空、缺少任一依赖或读取出错时，本次读写都跳过结果缓存，直接执行业务 SQL。错误通过 `Config.OnError` 报告。即使配置过有效期也不会临时改用旧结果。其他可以完整校验的查询照常使用缓存。

读取存储报错或共享数据校验失败时，本次直接查库。写入失败仍返回数据库结果。配置 `OnError` 可接收上述错误。下游 HTTP 响应的缓存由服务方管理，详见 [OpenAPI 游标与授权](extensions.md#远端结果缓存)。

```sh
go test -run '^Test(CacheTTL|CacheBudget|CacheFlight|SharedResults|RevisionBatch|PolicyBeforeCache)$' .
(cd extensions/cache && go test -race ./...)
(cd extensions/trigger && go test -run '^Test(ClockMoveRollbackAndRecovery|DependencyGraph|Migration)$' .)
```

[引擎专项](../cache_test.go) · [三库版本与回滚](../extensions/trigger/integration_test.go) · [上游缓存对照](spec/22-compatibility.md#查询缓存作用域) · [返回模块目录](../README.md)
