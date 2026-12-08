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
  listUser(first: 100) {
    id
    roles(first: 10) { id name }
  }
}
```

## 自动识别与分页

同一个 Engine 内，若 `user_roles.user_id` 和 `user_roles.role_id` 是指向两张公开表主键的非空外键，且两列共同构成主键或完整唯一索引，启动时会生成 `User.roles` 和 `Role.users`。唯一键也可以包含中间表的租户列。中间表可以带授予时间等其他字段；使用独立单列主键时，它本身仍可作为普通资源查询。复合主键中间表参与联查，不自动生成独立 CRUD。

手动配置中，两端的 `Table` 是实体表，`Column` 是中间表的列。页首配置也适用于中间表没有唯一约束的情况，同一关联的重复行会合并。

集合按目标主键升序，每个父记录独立应用 `first` 和 `after`，默认 50 条，最多 200 条。空关系返回空列表。父资源策略校验集合字段，中间表以自己的资源名校验 `list`、两个关联列的读取及来源列的过滤，目标资源校验 `list`、投影字段及主键过滤。租户和行条件均在 SQL 分页前生效。每种分页参数的关联投影对整批父记录执行一条 SQL，中间表和目标表的联合查询直接读数据库。

自关联或同两张表的多种业务关系可分别使用 `End.Field` 命名两个方向，例如 `following` 和 `followers`。中间表使用自定义租户列时填写 `Many.Tenant`；中间表同时作为独立资源时在资源上配置同一租户列。跨数据库服务的集合和嵌套关联写入不属于这个本地查询接口。

[返回模块目录](../README.md)
