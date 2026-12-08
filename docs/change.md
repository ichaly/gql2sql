# change 数据修订时钟

有可靠修订号时传 `Config.Revision`。仓库自带可选的触发器实现：

```go
clock, err := change.New(postgres.Dialect{},
    gql2sql.Resource{Name: "Product", Table: "products", Tenant: "merchant_id"},
)
if err != nil { return err }
// 在受控迁移中调用 clock.Migration("Product")，
// 将返回的 SQL 固化到迁移文件并仅执行一次。引擎启动不会执行 DDL。
config.Revision = clock.Revision
```

## 写入如何推进版本

外部应用通过普通 INSERT、UPDATE、DELETE 写入时，同一事务推进修订；修改租户归属会同时推进旧、新租户。读取缓存前在主库查询修订，因此多个实例可各自保存结果，无需 Redis。版本不可读时直接读取业务表。简单查询本身很便宜时，可按资源关闭此机制。租户键需采用统一的规范值（如规范 UUID），长度不超过 190 字符，且与版本表使用一致的相等语义。

## 方言差异与迁移权限

PostgreSQL 触发器也覆盖 TRUNCATE。MySQL 的 TRUNCATE、外键级联、绕开触发器的导入，以及数据库恢复和切换到历史副本，需要由运维迁移主动推进全局修订或重建缓存实例。SQLite 使用会触发隐式删除的 REPLACE 时，应启用递归触发器，或采用普通 UPDATE / UPSERT。无法保证写入覆盖时，保持相关资源直读。迁移角色需要 DDL 权限，写入角色需要能够执行相应触发器和其中的版本更新。

部署时先登记需要缓存的资源及其真实租户列。对每个登记名生成一次有序 SQL，保存到迁移文件，并按原顺序执行；最后一条写入就绪标记。应用运行时只需使用相同映射并配置 Revision。未登记的表仍可查询，直接读取数据库。触发器推进的是数据版本，没有逐条事件载荷或消费位点。

[缓存命中条件](cache.md) · [迁移生成器](../change/change.go)

[返回模块目录](../README.md)
