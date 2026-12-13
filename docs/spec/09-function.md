# 数据库函数与表达式

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## X01 受控计算列 {#x01}

三库 · 候选扩展，未验收

```graphql
{ products(id: 1) { discounted(percent: 20) } }
```

- 变量 `{}`
- 预期结果　八折得到 8。越界折扣拒绝。
- 执行检查　绑定参数，限制函数签名与底层价格列，拒绝原始 SQL 表达式。
- 原文与断言　[Example_queryWithFunctionAndDirectives](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L450) · [Example_queryWithFunctionFields](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L140) · [Example_queryWithFunctionFieldsArgList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L174) · [Example_queryWithExprBare](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2680) · [Example_queryWithExprMul](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2642) · [Example_queryWithExprRoleAllowlist](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2782) · [Example_queryWithFunctionsBlocked](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L949) · [Example_queryWithFunctionsWithWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L979)

## X02 关联表达式 {#x02}

三库 · 候选扩展，未验收

```graphql
{ products(id: 1) { categoryName } }
```

- 变量 `{}`
- 预期结果　返回饮品。目标不可见时为 null。
- 执行检查　与关联字段共用授权路径，不能通过计算列泄漏不可见名称。
- 原文与断言　[Example_queryWithExprRelatedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2720)

## X03 表返回函数 {#x03}

PostgreSQL · 候选扩展，未验收

```graphql
{ bestProducts(min: 15, options: {active: true}) { id } }
```

- 变量 `{}`
- 预期结果　测试函数只返回当前租户价格至少 15 的上架商品 2。
- 执行检查　按登记参数绑定 JSONB，校验返回列。标量行、集合及自定义结果分别核对原例，无法施加行权限时不注册。
- 原文与断言　[Example_queryWithFunctionReturingTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L208) · [Example_queryWithFunctionReturingTablesWithArgs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L238) · [Example_queryWithFunctionReturingTablesWithNamedArgs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L270) · [Example_queryWithFunctionReturingUserDefinedTypes](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L302) · [Example_queryWithFunctionReturningSetofTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L363) · [Example_queryWithFunctionReturningTableBlockedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L424) · [Example_queryWithFunctionReturningTableLike](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L332) · [Example_queryWithFunctionReturningTableRow](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L394) · [Example_queryFunctionWithJsonbParam](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2313)
