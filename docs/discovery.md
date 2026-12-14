# 表发现与资源配置

```go
pool, err := db.DB() // db 为应用现有的 *gorm.DB；已有 *sql.DB 时直接使用
if err != nil {
    return err
}

engine, err := gql2sql.New(ctx, pool, postgres.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
mux.Handle("/graphql", authenticate(engine))
```

先迁移，再构建 Engine。比如有 `products`、`categories` 两张表，且 `products.category_id` 外键指向 `categories.id`，启动后会生成 `Products`、`Categories` 和 `Products.category`。新增表后重新构建或重启实例即可更新自省。数据库连接池由宿主关闭。

## 配置发现例外

只在需要例外时填写 `Discovery`。以下示例屏蔽整张表及一个字段，并给没有物理外键的历史列补充多对一关联：

```go
cfg := gql2sql.Config{
    Policy: authorize,
    Discovery: &gql2sql.Discovery{
        Exclude: []string{"audit_logs", "users.password_hash"},
        Overrides: []gql2sql.Resource{
            {Table: "products", Tenant: "merchant_id", Joins: map[string]gql2sql.Join{
                "reviewer": {Column: "reviewer_id", Table: "users"},
            }},
        },
    },
}
```

- PostgreSQL 默认使用当前 schema，MySQL 使用当前数据库，SQLite 使用 main。默认跳过视图、无主键或复合主键表、引擎的 `gql_clock_` 缓存表，以及不符合引擎标识符和主键类型要求的表。类型名保留表名单复数并转 PascalCase，字段转 camelCase。`Config.StripTablePrefixes` 只去掉最长匹配前缀一次。显式指定 `Resource.PublicName` 时直接用该公开名，授权仍使用资源标识 `Resource.Name`。
- 自动公开支持的标量列，生成查询、计数、分组、平均值、求和、最值与可执行的写操作。主键和生成列不进入更新输入。删除默认生成，资源可通过 `Operations` 限制操作，执行仍须通过 `Policy`。新增的普通列在下次构建时也会公开，应在迁移发布前配置敏感列的屏蔽规则。
- 默认将 `tenant_id` 作为租户列并从公开字段中移除。其他租户键需要像示例一样声明。默认发现两张公开资源之间指向单列主键的物理外键。`category_id` 生成 `category`；没有 `_id` 后缀时使用列名加 `Ref`。被引用的对象也会生成按来源表名命名的反向集合，例如 `Categories.products`。指向可见单列主键的关联列在 GraphQL 中使用 ID。屏蔽关联列会同时移除两个方向的自动关系。
- 已有应用可继续使用 `Config.Resources` 逐表声明白名单。设置该切片会沿用显式模式；自动发现时使用 `Discovery.Overrides` 只填写例外。

### 覆盖规则

`Discovery.Overrides` 用物理表名匹配。对自动推断的 `Fields`、`Writable`、`Groups` 和 `Sums`，省略切片表示继承，显式给出切片表示指定范围。例如只开放商品读取和统计，可以保留字段推断，仅设置操作：

```go
Discovery: &gql2sql.Discovery{Overrides: []gql2sql.Resource{{
    Table: "products", Operations: []string{"get", "list", "count", "stats"},
}}},
```

启用 `Discovery.CompositeReads` 后，有复合主键的表也可生成集合查询、聚合与快照订阅，默认排序会补齐全部主键列。按单个 ID 定位、游标翻页和通用写入要求单列主键。PostgreSQL 还会发现整组列都公开的复合外键。启用 `TableRelationNames` 可按目标表名公开无歧义的单列关联。配置和示例见 [PostgreSQL 多 schema 发现](postgres.md) 和 [AdventureWorks](adventureworks.md)。

建表后先完成迁移，再调用 `New`。实例不会监听 DDL，滚动发布时要让所有实例重新生成同一份 schema。发布前用自省检查新增列、写入输入和根操作。拼错排除表名、重复覆盖同一张表或同时使用显式资源和发现配置，会导致构建失败。

[返回模块目录](../README.md)
