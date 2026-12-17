# 中间表与多对多

没有物理外键时，用一条映射声明用户与角色之间的双向关系：

```go
Many: []gql2sql.Many{{
    Table: "user_roles",
    From:  gql2sql.End{Table: "users", Column: "user_id"},
    To:    gql2sql.End{Table: "roles", Column: "role_id"},
}},
```

```graphql
query {
  users(limit: 100) {
    id
    roles(limit: 10) { id name }
  }
}
```

## 自动识别与分页

同一个 Engine 内，若 `user_roles.user_id` 和 `user_roles.role_id` 是指向两张公开表主键的非空外键，且两列共同构成主键或完整唯一索引，启动时会生成 `Users.roles` 和 `Roles.users`。唯一键也可以包含中间表的租户列。中间表可以带授予时间等其他字段；使用独立单列主键时，它本身仍可作为普通资源查询。复合主键中间表默认参与联查。启用 `CompositeReads` 后还可直接读取中间表的字段和集合。

手动配置中，两端的 `Table` 是实体表，`Column` 是中间表的列。页首配置也适用于中间表没有唯一约束的情况，同一关联的重复行会合并。

集合默认按目标主键升序，每个父记录独立应用 `limit` 和 `after`，默认 50 条，最多 200 条。空关系返回空列表。父资源策略校验集合字段，中间表以自己的资源名校验 `list`、两个关联列的读取及来源列的过滤，目标资源校验 `list`、投影字段及主键过滤。租户和行条件均在 SQL 分页前生效。每种分页参数生成独立的子查询。中间表成员匹配、目标分页和有序 JSON 聚合都与本次操作的其他同库根字段合并执行。

自关联或同两张表的多种业务关系可分别使用 `End.Field` 命名两个方向，例如 `following` 和 `followers`。中间表使用自定义租户列时填写 `Many.Tenant`；中间表同时作为独立资源时在资源上配置同一租户列。跨数据库服务的集合和嵌套关联写入不属于这个本地查询接口。

## 保存一组标签

在一条显式 Many 映射中设置 `Set: "setProductTags"` 后，Mutation 根会出现以下操作。只读取关系时省略 Set 即可。配置也可通过[关系管理接口](admin.md)发布。

```graphql
mutation { setProductTags(changes:[{id: "1", expectedIds: ["2", "4"], ids: ["2", "5"]}]) }
```

单条和多条都用 `changes: [MembershipChangeInput!]!`，每组 1 到 200 条。组内来源主键不可重复。每条的 id 是 From 端主键，ids 是 To 端目标的完整主键集合，使用数据库返回的规范 ID 值。目标输入去重，空列表清空该来源的集合。返回各来源保存后的成员数量之和。每个来源的已有和新集合均以 200 项为限。只增删差集。

```graphql
mutation {
  setProductTags(changes: [
    { id: "1", expectedIds: ["2", "5"], ids: ["5"] }
    { id: "3", expectedIds: [], ids: ["5", "6"] }
  ])
}
```

上例返回 3。两个来源各自保留标签 5 的关联。任一条与原值不符就拒绝整组。超过 200 个来源时在同一突变中按组使用字段别名，整笔提交仍受文档及请求体大小限制。

编辑已有成员时，把打开表单时的完整集合传给 `expectedIds`。首例要求原来只有标签 2 和 4，保存后保留 2、删除 4、增加 5。空数组表示预期没有成员。顺序和重复值不会造成冲突。引擎在事务中锁定记录并核对访问权，若当前集合与预期不同，返回 `membership changed`，客户端应重新读取后再编辑。省略该参数或传 null 时不检查旧集合。检查针对集合内容，期间变化后又恢复为同一集合仍可提交。

宿主可在配置了 `Set` 的映射上注册 Go 回调 `Many.AfterSet`。整组差集写完后、事务提交前，按输入顺序对每个成员集合确有变化的来源调用一次。回调收到当前事务的 `Runner`、来源授权和 `MembershipChange`。其中 `ID` 为来源主键，`Before` 和 `After` 为去重后按字符串升序排列的完整目标编号，空集合可为 nil。使用传入的事务执行附带写入，返回错误会使整笔 mutation 回滚。外部通知应在提交后投递。仅 Go 宿主可以注册回调。

可编辑中间表的两端列和可选的租户列必须非空，两端组合（可含租户）须有完整唯一约束。允许数据库在插入时自动填充独立单列主键。新增关系省略此列，未移除的关系保留原标识。删除再加入时是否复用旧编号取决于数据库的生成规则。并发时 PostgreSQL 和 MySQL 锁定父记录及相关行，SQLite 使用事务写入。宿主自管事务时应传入真正的事务 Runner，在 PostgreSQL 使用 READ COMMITTED 或 SERIALIZABLE，并处理并发冲突后重试整笔事务。

授权分别覆盖来源自定义动作及集合字段写权限、来源主键过滤、目标 list 和目标主键读与过滤，以及中间表 list/create/delete 和相应列权限。必须有权看到全部旧目标和全部新目标。中间表的三种策略需覆盖相同租户分区，附加行条件会使整组替换被拒绝。任一环节失败，独立 mutation 整体回滚。

[返回模块目录](../README.md)

## 关联记录的附加字段

例如 `bindings(rule_id,owner_id,group_id,priority)` 中，`rule_id` 为自动生成的主键，`(owner_id,group_id)` 唯一，`priority` 是可空的整数。给中间表登记独立资源，将其写入限制为附加列的更新。

```go
engine.Resource{
    Table: "bindings", Operations: []string{"list", "get", "update"},
    Writable: []string{"priority"},
}
```

仍用 `Many.Set` 管理两端成员。集合替换只增删差集。新增关系的附加列使用数据库默认值或 NULL，保留关系的值不变。通过中间表查询取得主键，再用普通更新校验原值并调整优先级。

```graphql
mutation {
  bindings(changes: [
    {id: 17, expected: {priority: {isNull: true}}, patch: {priority: 1}}
    {id: 21, expected: {priority: {eq: 1}}, patch: {priority: 2}}
  ]) { ruleId priority }
}
```

按优先级显示时查询 `bindings(orderBy:{priority:asc})`。目标集合的排序仍由目标字段决定。附加列必须可空且列入 `Writable`，不得开放两端列的修改或中间表根字段的新增、删除。删除成员会一并删除其附加值。需要保留历史、校验业务状态或填写额外必填值时应使用业务动作。
