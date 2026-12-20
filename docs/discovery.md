# 表发现与资源配置

引擎构建时读取数据库结构，生成客户端可以自省的 Schema。以 `order_items` 表的 `unit_price` 列为例，客户端会看到 `orderItems { unitPrice }`。字段使用小驼峰，单复数保持原样。

## 从现有连接池构建

使用已有的 PostgreSQL 连接池和宿主的 `authorize` 策略。默认会发现支持的表和列，接入真实数据前先核对公开范围。只想开放少量指定表时，参考[白名单示例](guide/connect.md#运行只读查询)。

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

发现过程按表集合分别读取列、外键和需要的唯一索引，表数增加不会增加这三类目录 SQL 的次数。全文搜索等显式配置可能另做检查。自定义方言接入见[数据库元数据](catalog.md#接入自定义方言)。

## 配置发现例外

只在需要例外时填写 `Discovery`。以下示例屏蔽整张表、指定表的字段及各表同名字段，并给没有物理外键的历史列补充多对一关联：

```go
cfg := gql2sql.Config{
    Policy: authorize,
    Discovery: &gql2sql.Discovery{
        Exclude: []string{"audit_logs", "users.private_note", "*.password_hash"},
        Overrides: []gql2sql.Resource{
            {Table: "products", Tenant: "merchant_id", Joins: map[string]gql2sql.Join{
                "reviewer": {Column: "reviewer_id", Table: "users"},
            }},
        },
    },
}
```

- PostgreSQL 默认读取当前 schema，MySQL 读取当前数据库，SQLite 读取 main。自动发现默认跳过视图、无主键或复合主键表，以及名称或主键类型不受支持的表。
- `__gql2sql_` 是唯一的内部表前缀，匹配时忽略大小写。配置表 `__gql2sql_config` 和版本表 `__gql2sql_revisions` 不进入业务目录，也不能显式注册。其他表按普通发现规则处理。
- 类型名保留表名单复数并转 PascalCase，字段转 camelCase。`Config.StripTablePrefixes` 只去掉最长匹配前缀一次。显式指定 `Resource.PublicName` 时直接用该公开名，授权仍使用资源标识 `Resource.Name`。
- 自动公开支持的标量列，生成查询、计数、分组、平均值、求和、最值与可执行的写操作。主键和生成列不进入更新输入。通过 `Operations` 限制操作，执行仍须通过 `Policy`。新增的普通列在下次构建时也会公开，应在迁移发布前配置敏感列的屏蔽规则。
- 默认将 `tenant_id` 作为租户列并从公开字段中移除。其他租户键需要像示例一样声明。默认发现两张公开资源之间指向单列主键的物理外键。`category_id` 生成 `category`；没有 `_id` 后缀时使用列名加 `Ref`。被引用的对象也会生成按来源表名命名的反向集合，例如 `Categories.products`。指向可见单列主键的关联列在 GraphQL 中使用 ID。屏蔽关联列会同时移除两个方向的自动关系。
- 只允许指定表时，用 `Config.Resources` 逐表声明白名单。采用自动发现时，用 `Discovery.Overrides` 配置例外。两者互斥。

`*.password_hash` 按物理列名精确匹配，作用于自动发现的表和已登记视图。允许当前没有匹配列，后续重建时新增表也受约束。普通 `users.private_note` 仍检查列是否存在。排除规则在推导关联、筛选、排序和写入输入前生效。与显式公开列或独立表函数结果列冲突时构建失败。规则不解析正则表达式，不会识别改名后的敏感数据或自定义业务动作返回的内容。

### 覆盖规则

`Resource.Name` 默认把完整物理表名转为 PascalCase，保留前缀和单复数。宿主策略通过 `Access.Resource` 读取它。去前缀和 `PublicName` 只影响 GraphQL 公开名。下表假设配置了 `StripTablePrefixes: []string{"app_"}`。

| 物理表 | 权限资源标识 | GraphQL 根字段 |
|---|---|---|
| `user` | `User` | `user` |
| `users` | `Users` | `users` |
| `app_order_items` | `AppOrderItems` | `orderItems` |

需要固定权限标识时显式填写 `Name`。同一实例的资源标识必须唯一。例如 PostgreSQL 的 `da` 和 `DA` 都会得到 `Da`。同时公开两张表时，给其中一张指定独立的 `Name` 和 `PublicName`。

`Discovery.Overrides` 用物理表名匹配。对自动推断的 `Fields`、`Writable`、`Groups` 和 `Sums`，省略切片表示继承，显式给出切片表示指定范围。例如只开放商品读取和统计，可以保留字段推断，仅设置操作：

```go
Discovery: &gql2sql.Discovery{Overrides: []gql2sql.Resource{{
    Table: "products", Operations: []string{"get", "list", "count", "stats"},
}}},
```

### 声明可用操作

`Operations` 是标准操作白名单，取值为 `get`、`list`、`count`、`stats`、`create`、`update`、`delete`。省略时，自动发现的普通表默认支持删除，显式注册的 `Config.Resources` 默认禁止删除。指定列表后只开放列出的操作，仍须满足主键、可写列、只读模式等约束。视图始终只读。

下面的显式资源允许查询和删除。请求删除时，引擎还会核对当前用户的 [Policy](policy.md) 和行范围。

```go
Resources: []gql2sql.Resource{{
    Table: "products", Fields: []string{"id", "name"},
    Operations: []string{"get", "list", "delete"},
}},
```

### 复合主键与关联

启用 `Discovery.CompositeReads` 后，有复合主键的表也可生成集合查询、聚合与快照订阅，默认排序会补齐全部主键列。全部主键列公开且为受支持的标量时，`id` 接受[完整复合主键](operations.md#复合主键查询)。游标翻页和通用写入仍要求单列主键。SQLite、MySQL 和 PostgreSQL 按表集合批量读取外键约束，按约束及列序区分单列和复合外键。复合外键仅当整组列都公开时生成正反向关联。两端均有单列主键且允许读取和更新时，可沿[复合外键](transactions.md#复合外键)更新关联记录。SQLite 省略目标列时按目标表主键顺序配对。启用 `TableRelationNames` 可按目标表名公开无歧义的单列关联。配置和示例见 [PostgreSQL 多 schema 发现](postgres.md) 和 [AdventureWorks](adventureworks.md)。

建表后先完成迁移，再调用 `New`。实例不会监听 DDL，滚动发布时要让所有实例重新生成同一份 schema。发布前用自省检查新增列、写入输入和根操作。拼错排除表名、重复覆盖同一张表或同时使用显式资源和发现配置，会导致构建失败。

[返回模块目录](../README.md)

## 恢复物理目录 {#catalog}

迁移完成后，在结构稳定的数据库上采集一次。宿主指定数据源标识和迁移版本，标识应区分数据库及搜索路径，避免包含连接凭证。以下例子额外采集一个视图。没有视图时省略最后一个参数。

```go
version := catalog.Version{Source: "shop-public", Revision: "42"}
raw, err := version.Capture(ctx, pool, dialect, "active_products")
if err != nil { return err }
```

把返回的二进制文件作为受信任的部署产物保存。它包含物理表名、列、注释和约束，即使字段未对外公开也可能在文件中。不要公开分发。校验和只能发现损坏，来源可信性由部署流程保证。

启动时从宿主配置取得预期版本，读取文件并恢复到当前连接池。视图仍需在资源配置中声明字段与主键。

```go
cfg.Catalog, err = version.Restore(pool, dialect, raw)
if err != nil { return err }
api, err := gql2sql.New(ctx, pool, dialect, cfg)
if err != nil { return err }
```

恢复时不查询数据库，无法检测宿主漏报的结构变更。每次迁移或切换数据源都要更新版本或标识并重新采集。方言、版本或已绑定的连接池不匹配、文件损坏、缺少所需表时返回错误。PostgreSQL 多 schema 的绑定由 `WithSchemas` 在恢复前读取并核对。函数、全文和空间能力仍有独立的实时检查。

引擎根据当前配置重新生成 GraphQL schema，继续按请求授权并实时读取行。公开接口另见[导出自省文件](operations.md#导出自省文件)。
