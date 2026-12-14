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
mutation { setProductTags(id: "1", ids: ["2", "5"]) }
```

id 是 From 端主键，ids 是 To 端目标的完整主键集合，使用数据库返回的规范 ID 值。输入去重，空列表清空集合，返回保存后的不同目标数量。已有和新集合均以 200 项为限。写入只增删差集，重复提交同一组 ID 结果相同。

可编辑中间表仅含两端列和可选的租户列，所有列必填，两端组合（可含租户）具有完整唯一约束。含授予时间、状态等业务数据的记录请用业务动作处理。并发时 PostgreSQL 和 MySQL 锁定父记录及相关行，SQLite 使用事务写入。宿主自管事务时应传入真正的事务 Runner，在 PostgreSQL 使用 READ COMMITTED 或 SERIALIZABLE，并处理并发冲突后重试整笔事务。

授权分别覆盖来源自定义动作及集合字段写权限、来源主键过滤、目标 list 和目标主键读与过滤，以及中间表 list/create/delete 和相应列权限。必须有权看到全部旧目标和全部新目标。中间表的三种策略需覆盖相同租户分区，附加行条件会使整组替换被拒绝。任一环节失败，独立 mutation 整体回滚。

[返回模块目录](../README.md)
