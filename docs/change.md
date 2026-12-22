# trigger 数据版本扩展

可选模块 `gitee.com/ichaly/gql2sql/extensions/trigger` 只维护和读取数据版本。所有跟踪的表共用一张内部表 `__gql2sql_revisions`。仅使用[按时间缓存](cache.md#没有触发器时)时无需安装本模块。

有原生 SQL 或外部系统写入时，按下文安装数据库触发器。所有写入都经过 [dbhooks](dbhooks.md) 时，也可以[由应用推进版本](#由应用推进版本)，无需创建触发器。

## 安装和使用

先建业务表。将允许跟踪的物理表和实际租户列传给迁移任务，普通表省略 `Tenant`。以下示例中商品按商户隔离，品牌为全局字典。

```go
resources := []gql2sql.Resource{
    {Table: "products", Tenant: "merchant_id"},
    {Table: "brands"},
}
if err := trigger.Migrate(ctx, db, dialect, resources...); err != nil {
    return err
}
```

开发时可在初始化后显式调用，生产建议使用有建表、函数和触发器权限的独立迁移任务。重复调用会核验现有定义，缺失或配置变更时修复并替换该表的安装标识。从配置移除资源不会自动删除旧触发器或版本记录。引擎初始化和查询都不会安装触发器。

应用使用同一资源范围打开版本源。以下代码只让商品根查询使用结果缓存。按商品查品牌时同时读取两个版本，只查商品名称时只读取商品版本。

```go
read, err := trigger.Open(ctx, db, dialect, resources...)
if err != nil {
    return err
}
cfg.CacheTables = []string{"products"}
cfg.Revision = read
```

`Open` 只读核验实际触发器和全局就绪行。运行账号需要读取相关元数据和版本表的权限。校验失败时先修复再启用。只需要版本通知时可直接调用 `read(ctx, db, gql2sql.Dependency{Table: "products", Tenant: merchantID})`，无需设置 `cfg.Revision`。返回的字符串只用于判断是否变化。

## 由应用推进版本

多个进程都通过写入钩子修改相同的表时，可用 `trigger.Manual` 创建共享版本源。它复用 `__gql2sql_revisions`，每张表使用一个带 `hook:` 前缀的全局版本。租户仍按原有权限隔离，任一租户写入会让该表所有租户的缓存失效。

```go
clock, err := trigger.Manual(ctx, db, dialect, gql2sql.Resource{Table: "notes"})
if err != nil {
    return err
}
```

在发布迁移任务中执行 `clock.Migrate(ctx)`，检查返回错误。这个调用只建立版本表和缺失的版本记录，不创建触发器。运行时按同样的表清单创建版本源，连接到表规则和引擎。

```go
notes, err := dbhooks.New("notes", dbhooks.Invalidate(clock))
if err != nil {
    return err
}
cfg.Writes = gqlhooks.New(notes)
cfg.Revision = clock.Revision
```

每个写进程都要使用同一套表规则。每张表第一次写入成功后，在同一事务中推进一次版本。回滚时两个修改一起撤销。缺少版本记录时，查询直读，受管写入失败。多表版本一次读取，参见[跨进程验证](../tests/graphjin/hook_clock_test.go)。

直接 SQL、未接入的实例或数据库级联写入无法被应用钩子自动发现。这类表使用数据库触发器。不要在同一张表混用两种版本源。切换来源时先协调所有写入方和读端，并更换缓存命名空间。

## 补齐多表依赖

自动发现或存在中间表时，可在独立迁移任务中通过 `Config.Extensions` 取得已编译的 `*gql2sql.Schema`，调用 `schema.Dependencies("products")` 获取应跟踪的物理表和租户列。它只遍历已注册的关系、多态目标、权限父表和中间表，循环只访问一次。核对这张清单在迁移授权范围内后再传给 `Migrate` 和 `Open`。见[可运行示例](../extensions/trigger/migration_test.go)。

显式传入的资源声明了关系时，缺少目标表会在迁移前报错。动态权限或外部写入还需要宿主补齐真实依赖。运行中发现版本缺失会整次直读，不会拼接部分缓存。手动更换触发器前先停用相关缓存。运行中每次读取校验版本，不逐次重查数据库目录。

## 写入如何推进版本

一张表有一条全局记录，每个实际写过的租户额外有一条记录。普通 INSERT、UPDATE、DELETE 与版本更新同事务提交。同租户更新一次，迁移租户同时推进两端。租户键使用非空、规范且比较语义一致的值，跨库场景控制在 190 个字符内。不直接修改、删除或重置租户版本。

| 数据库 | 写入行为与限制 |
|---|---|
| PostgreSQL | 普通表按语句推进，租户表按行推进。TRUNCATE 推进全局版本。共享表和触发器函数位于 public，资源名含物理模式。保持各连接的模式配置一致 |
| MySQL | 行级触发器。InnoDB 级联不触发子表触发器，必须登记会修改子表的父表，扩展合并读取相关祖先版本。有租户的父表需有对应的租户外键约束。TRUNCATE 不触发更新 |
| SQLite | 行级触发器。整表删除使用 DELETE。REPLACE 可能隐式删除旧行，优先使用 UPSERT，否则须确保所有写连接启用递归触发器 |

恢复历史副本、MySQL TRUNCATE 或绕过触发器导入时，先停用缓存并重新建立版本基线。使用外接缓存时还要轮换 `CacheNamespace` 或清理对应的共享键。只重启应用会保留 Redis 中的旧数据。幂等迁移不会主动改变完好资源的版本。

[版本表设计与测量](spec/24-revisions.md) · [扩展源码](../extensions/trigger/trigger.go) · [缓存条件](cache.md) · [返回模块目录](../README.md)
