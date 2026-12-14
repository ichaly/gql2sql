# 权限与租户

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## H01 角色合并与行范围 {#h01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products { id } }
```

- 变量 `{}`
- 预期结果　宿主只授予 A 的 1 时仅得 1。授予 1、2 两行时仍不得返回 3。
- 执行检查　身份从上下文获取。由宿主给出最终授权，核对上游多角色合并、分组和优先级差异。
- 原文与断言　[Example_queryBlockWithGraphQLRoles](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2179) · [Example_queryBlockWithRoles](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2139) · [Example_queryWithUser](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L163) · [Example_queryUnionRolesFirstModeUnchanged](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L71) · [Example_queryUnionRolesMergesRules](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L36) · [Example_queryUnionRolesWithGraphQLRolesQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L142) · [Example_queryUnionRolesWithSQLRolesQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L178) · [Example_queryWithGroupsFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L95)

## H02 来源与嵌套授权 {#h02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ categories { id products { id } } }
```

- 变量 `{}`
- 预期结果　禁止读取 2 时，7 下只有 1，8 下为空。禁止整个数据源时返回授权错误。
- 执行检查　对每层附加权限，检查缓存按租户和授权范围隔离。
- 原文与断言　[Example_queryWithRowRulesCarriedToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/source_grants_test.go#L84) · [Example_queryWithSourceAccessGrants](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/source_grants_test.go#L11)

## H03 只读资源 {#h03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(where: {id: {eq: 1}}, delete: true) { id } }
```

- 变量 `{}`
- 预期结果　只读实例不公布写入口。对已有可写 schema 中的只读身份拒绝执行。读取权限不受影响。
- 执行检查　拒绝发生在写 SQL 前。匿名、无角色、已配置角色分别复测。
- 原文与断言　[TestReadOnlyDB_AnonRole](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L201) · [TestReadOnlyDB_NoRolesNoTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L139) · [TestReadOnlyDB_RolesButNoTableConfig](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L167) · [TestReadOnlyDB_WithRolesAndTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L102)

## H04 文档白名单与持久化 {#h04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Allowed { products { id } }
```

- 变量 `{}`
- 预期结果　登记文档按授权返回 1、2，未登记的读写操作拒绝。
- 执行检查　白名单按宿主隔离。APQ 命中仍须授权，未知哈希不得执行。是否支持协议由 P2 核对。
- 原文与断言　[TestAPQ](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L55) · [TestAllowList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L92) · [TestAllowListWithNamespace](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L161) · [TestAllowListWithMutations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L1005)

## H05 分析查询分区约束 {#h05}

三库 · [已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ products(where: {id: {in: [1,2]}}) { id } }
```

- 变量 `{}`
- 预期结果　本例设主键为必选分区过滤键。缺失时拒绝，具备分析豁免时仍过滤租户。
- 执行检查　在数据 SQL 前验证有效约束。另验隐式 created_at、自省提示、单边范围拒绝、逻辑分支、关联键和策略限定。
- 原文与断言　[TestAnalyticsMode_ImplicitPartitionFromCreatedAt](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L69) · [TestAnalyticsMode_PartitionNoneConfigAllowsUnfiltered](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L108) · [TestAnalyticsMode_PartitionRequiredNoFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L29) · [TestAnalyticsMode_PartitionSuppliedSucceeds](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L47) · [TestAnalyticsMode_UnrestrictedBypassesImplicitTemporal](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L87)

## H06 并发与配置复用 {#h06}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Shared($id: ID!) { products(id: $id) { id } }
```

- 变量 `{"id":"1"}`
- 预期结果　并发轮换 A 和 B，前者得到 1，后者得到 []。重用配置创建实例结果稳定。
- 执行检查　复用只读模型，绑定参数和策略状态不得跨请求污染。运行竞态检查。
- 原文与断言　[TestConfigReuse](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L326) · [TestParallelRuns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L376)
