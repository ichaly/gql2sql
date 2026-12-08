# gql2sql

gql2sql 启动时从已有数据库发现表、字段、主键和外键，自动生成 GraphQL 接口。引擎接收标准 `*sql.DB`，无需安装数据库扩展。PostgreSQL、MySQL 和 SQLite 各有独立方言包。运行环境为 Go 1.27.4 或更新版本。

## 接入

```go
pool, err := db.DB() // db 为应用现有的 *gorm.DB；已有 *sql.DB 时直接使用
if err != nil {
    return err
}

engine, err := gql2sql.New(ctx, pool, postgres.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
mux.Handle("/graphql", authenticate(engine))
```

先迁移，再构建 Engine。比如有 `products`、`categories` 两张表，且 `products.category_id` 外键指向 `categories.id`，启动后会生成 `Product`、`Category` 和 `Product.category`。新增表后重新构建或重启实例即可更新自省。数据库连接池由宿主关闭。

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

- PostgreSQL 使用当前 schema，MySQL 使用当前数据库，SQLite 使用 main。生成独立资源时跳过视图、无主键或复合主键表、引擎的 `gql_clock_` 缓存表，以及不符合引擎标识符和主键类型要求的表。类型名按表名单数转 PascalCase，字段保留数据库列名；命名冲突可用 `Overrides` 调整。
- 自动公开支持的标量列，生成查询、计数、分组、数值求和与可执行的写操作。主键和生成列不进入更新输入。删除默认生成，资源可通过 `Operations` 限制操作，执行仍须通过 `Policy`。新增的普通列在下次构建时也会公开，应在迁移发布前配置敏感列的屏蔽规则。
- 默认将 `tenant_id` 作为租户列并从公开字段中移除。其他租户键需要像示例一样声明。只有连接两张公开资源且目标是单列主键的物理外键自动生成关系。`category_id` 生成 `category`；没有 `_id` 后缀时使用列名加 `Ref`。屏蔽关联列会同时移除自动生成的关系。
- 已有应用可继续使用 `Config.Resources` 逐表声明白名单。设置该切片会沿用显式模式；自动发现时使用 `Discovery.Overrides` 只填写例外。

对含 `price` 列和上述分类外键的商品表，可直接执行：

```graphql
query Catalog($after: ID) {
  listProduct(first: 50, after: $after) {
    id
    name
    category { name }
  }
  statsProduct(group: BY_category_id) { group count sum_price }
}
```

列表按主键升序，`after` 为上一页最后一条主键，默认 50 条，上限 200 条。过滤输入支持已开放列的等值条件。主键使用 ID；大整数、十进制数、计数和受影响行数使用字符串传输。统计采用底层数据库的数值语义。普通资源使用单列主键，支持多对一关系和通过中间表的多对多集合。一个关系投影最多对本页发起一次批量查询。配置错误、歧义关系和不支持的公开字段类型会阻止构建。

## 中间表多对多

同一个 Engine 内，若 `user_roles.user_id` 和 `user_roles.role_id` 是指向两张公开表主键的非空外键，且两列共同构成主键或完整唯一索引，启动时会生成 `User.roles` 和 `Role.users`。唯一键也可以包含中间表的租户列。中间表可以带授予时间等其他字段；使用独立单列主键时，它本身仍可作为普通资源查询。复合主键中间表参与联查，不自动生成独立 CRUD。

没有外键时，在 `Config.Many` 中登记一条映射即可生成两个方向。两端的 `Table` 是实体表，`Column` 是中间表的列。下面的配置也适用于中间表没有唯一约束的情况，同一关联的重复行会合并。

```go
Many: []gql2sql.Many{{
    Table: "user_roles",
    From:  gql2sql.End{Table: "users", Column: "user_id"},
    To:    gql2sql.End{Table: "roles", Column: "role_id"},
}},
```

```graphql
query {
  listUser(first: 100) {
    id
    roles(first: 10) { id name }
  }
}
```

集合按目标主键升序，每个父记录独立应用 `first` 和 `after`，默认 50 条，最多 200 条。空关系返回空列表。父资源策略校验集合字段，中间表以自己的资源名校验 `list`、两个关联列的读取及来源列的过滤，目标资源校验 `list`、投影字段及主键过滤。租户和行条件均在 SQL 分页前生效。每种分页参数的关联投影对整批父记录执行一条 SQL，中间表和目标表的联合查询直接读数据库。

自关联或同两张表的多种业务关系可分别使用 `End.Field` 命名两个方向，例如 `following` 和 `followers`。中间表使用自定义租户列时填写 `Many.Tenant`；中间表同时作为独立资源时在资源上配置同一租户列。跨数据库服务的集合和嵌套关联写入不属于这个本地查询接口。

## 身份、权限与事务

所有用户共享一份 schema 和标准自省。宿主负责验证身份并放入请求 context；每次执行重新调用 `Policy`。权限输入包括资源、动作、字段，以及参与过滤、写入和统计的字段。拒绝时返回错误。授权返回值示意：

```go
return gql2sql.Grant{
    Tenant: session.MerchantID,
    Match: map[string]any{"owner_id": session.UserID},
}, nil
```

`Tenant` 和 `Match` 由服务端决定。引擎把它们绑定到查询、统计、更新和删除条件，在新增记录中填入固定值。跨租户关联会再次应用目标资源的策略。允许所有操作的策略会把相应写权限交给调用方，部署时必须提供适当的应用策略。固定客户端可用 `Config.Documents` 限制可执行文档；需要自省的客户端要一并登记其自省文档。

一个独立 mutation 操作中的根字段共用事务；任一字段失败则回滚。调用方已经开启事务时使用 `ExecuteOn`。GORM 事务可直接传 `tx.Statement.ConnPool`。在 GORM transaction 回调里检查 GraphQL 错误并返回 error，让 GORM 执行回滚。查询要求多条 SQL 共享快照时，也可传入隔离级别合适的事务。引擎生成的 SQL 直接走数据库驱动；GORM 的业务钩子、软删除等语义须通过策略或业务动作明确实现。

## 扩展

- `Resource.Loaders` 将计算字段关联到父记录的键。一次调用接收当前 Runner 和一批去重后的键；返回值按键分配，缺项为 null。默认输出 String，可声明 GraphQL 对象类型。加载器应在数据库查询或外部请求中执行相同的身份约束。
- `Config.Actions` 登记带类型、参数和所属资源的业务 mutation。回调接收本次事务和已经计算的 Grant，业务代码负责状态机、行条件及第三方副作用。需要可靠投递的外部操作应使用应用事务 outbox。

## 组合与跨模块鉴权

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

纯网关给每个服务填写 HTTPS 地址即可，无需数据库连接。服务的多个副本共用稳定地址。配置里的关系指向目标资源的公开单列主键，目标须开放 `list<Resource>(ids: [ID!], first: Int)`。网关启动时检查关系两端和批量查询能力。列表查询在当前请求内对同一关联投影的键去重，每 200 个键一批。这个版本支持具体对象上的多对一关系；一对多集合和跨服务聚合需由业务单独提供。

本地引擎沿用已认证的请求 context。远端调用前，宿主可用 `Token(ctx, service, schema) (string, error)` 为具名目标取得凭据。启动自省使用 `schema=true` 的只读身份，业务请求使用当前用户的凭据。目标服务负责验证签名、签发者、受众和有效期，验证用户对当前租户的访问权，再调用 Engine。单租户可省略租户。已有凭据交换或服务身份中间件也可通过 `Transport` 接入。

读取订单关系时，订单策略收到关系名、引用键字段和底层列名。只有通过策略的订单行会参与批量读取。客户服务对列表动作、目标字段、主键过滤和租户独立执行自己的策略。目标行不可见时关系为 `null`，字段拒绝或凭据失效时返回 GraphQL 错误。所有用户共享组合 Schema。网关最多缓存 256 个查询计划，每次请求都重新执行认证与权限检查。

### 可选的 Casbin 权限适配器

`gitee.com/ichaly/gql2sql/auth` 提供共享的 `auth.Config`。宿主从已认证的 context 返回 `auth.Identity{User, Tenant}`，再为每个模块绑定名字。同进程可以共用一个 Casbin SyncedEnforcer；独立部署时，各进程可加载同一策略库。策略存储和多实例变更通知由宿主选择 Casbin Adapter 和 Watcher。引擎每次访问都批量校验操作和所用字段，撤权在本地 Enforcer 加载后生效。

```go
modelConfig, err := model.NewModelFromString(auth.Model)
if err != nil { return err }
enforcer, err := casbin.NewSyncedEnforcer(modelConfig, policyStore)
if err != nil { return err }
permissions := auth.Config{Enforcer: enforcer, Identify: authenticatedIdentity}
ordersConfig.Policy, err = permissions.Policy("orders")
if err != nil { return err }
crmConfig.Policy, err = permissions.Policy("crm")
if err != nil { return err }
```

使用内置模型时，下面四条策略允许租户 A 的 Alice 列出客户姓名并按主键过滤：

```csv
g, user:alice, role:sales, tenant:A
p, role:sales, tenant:A, crm.Customer, list
p, role:sales, tenant:A, crm.Customer.name, read
p, role:sales, tenant:A, crm.Customer.id, filter
```

跨模块读取客户还需授予目标主键的 `read` 以回填关系，并在来源模块授予列表及关系字段、引用键字段和底层列的 `read`。单租户身份的 Tenant 留空，策略域填写 `single`。同一字段可分别授予 `read`、`filter`、`write`、`aggregate`；按 id 获取、更新、删除及游标分页会检查主键的 `filter`。自定义 mutation 的资源动作使用 `action:<名称>`，参数使用 `write`，业务回调负责落实 Grant 和自定义返回内容的可见性。

资源声明的租户列由引擎根据已验证身份限制。若销售只能看到自己的订单，宿主可设置可选的 `Scope(ctx, identity, module, access)`，对这些订单返回 `map[string]any{"owner_id": identity.User}`。这些等值条件与租户条件同时进入 SQL。现有项目也可继续直接提供 `Config.Policy`。

## 缓存与订阅

每个引擎有界缓存已验证的 GraphQL 文档。查询结果缓存默认关闭。启用后仍先鉴权；键包含资源、租户、权限分区、参数化 SQL、绑定值、投影和数据修订。应用使用额外会话级可见性时，必须提供对应的 `Grant.Partition` 并保证数据库会话隔离；无法表达这些依赖时保持结果直读。事务内绕过结果缓存。外部计算字段每次批量加载。每实例缓存最多 256 份基础查询结果，估算超过 1 MiB 的单项跳过缓存。

有可靠修订号时传 `Config.Revision`。仓库自带可选的触发器实现：

```go
clock, err := change.New(postgres.Dialect{},
    gql2sql.Resource{Name: "Product", Table: "products", Tenant: "merchant_id"},
)
if err != nil { return err }
// 在受控迁移中分别调用 clock.Migration("Product")、clock.Migration("Category")，
// 将返回的 SQL 固化到迁移文件并仅执行一次。引擎启动不会执行 DDL。
config.Revision = clock.Revision
```

外部应用通过普通 INSERT、UPDATE、DELETE 写入时，同一事务推进修订；修改租户归属会同时推进旧、新租户。读取缓存前在主库查询修订，因此多个实例可各自保存结果，无需 Redis。版本不可读时直接读取业务表。简单查询本身很便宜时，可按资源关闭此机制。租户键需采用统一的规范值（如规范 UUID），长度不超过 190 字符，且与版本表使用一致的相等语义。

PostgreSQL 触发器也覆盖 TRUNCATE。MySQL 的 TRUNCATE、外键级联、绕开触发器的导入，以及数据库恢复和切换到历史副本，需要由运维迁移主动推进全局修订或重建缓存实例。SQLite 使用会触发隐式删除的 REPLACE 时，应启用递归触发器，或采用普通 UPDATE / UPSERT。无法保证写入覆盖时，保持相关资源直读。迁移角色需要 DDL 权限，写入角色需要能够执行相应触发器和其中的版本更新。

`Config.Refresh` 大于零时，公开 `watch<Resource>` 最新快照订阅。通过 Go channel 或带 `Accept: text/event-stream` 的 HTTP POST 消费。按配置间隔重新鉴权、读取并比较结果。接入变更时钟后，未变化的基础结果可复用；普通账号也可直接轮询。每实例最多 128 条并行订阅。订阅会合并中间状态；持久事件重放和原生 WAL/binlog 消费不在此版本内。

## 验证

```sh
go test -race ./...
./scripts/test.sh
GQL2SQL_SOAK=90s ./scripts/test.sh
```

完整脚本启动隔离的 PostgreSQL 18 和 MySQL 8.4 临时容器，SQLite 使用临时文件，结束后清理。覆盖三库 CRUD、关系、租户、自省、外部写入失效、事务与网关；另有真实 HTTP/SSE、GORM 回滚和 SQL 次数回归。性能测试报告耗时、吞吐和分配，持续压测可通过 `GQL2SQL_P95_BUDGET` 传入目标环境的 p95 上限。微基准与 HTTP 压测的测量口径不同。

实测负载、回归项目和复现口径见[首版验证记录](docs/verification.md)。
