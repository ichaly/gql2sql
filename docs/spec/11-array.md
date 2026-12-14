# 数组

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

PostgreSQL 使用原生 text[] 和 integer[]，SQLite、MySQL 使用声明元素类型的 JSON 列。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## B01 数组交集 {#b01}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
query Tags($v: [String!]!) { products(where: {tags: {overlaps: $v}}) { id } }
```

- 变量 `{"v":["茶叶"]}`
- 预期结果　返回 1。空数组无匹配。
- 执行检查　绑定有类型的数组，文本和数字分开测试，拒绝元素类型不匹配。
- 原文与断言　[Example_queryWithWhereInWithStaticArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L49) · [Example_queryWithWhereInWithStaticNumericArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L111) · [Example_queryWithWhereInWithVariableArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L16) · [Example_queryWithWhereInWithVariableNumericArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L78)

## B02 清空与替换 {#b02}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
mutation { products(id: 1, update: {tags: []}) { tags } }
```

- 变量 `{}`
- 预期结果　返回 [{"tags":[]}]。改传 ["春"] 则整体替换。
- 执行检查　区分未提供、空数组和 null，按列可空性校验。
- 原文与断言　[Example_setArrayColumnToEmpty](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L264) · [Example_setArrayColumnToValue](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L234)

## B03 数组外键关系 {#b03}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
{ products(id: 1) { labels { id } } }
```

- 变量 `{}`
- 预期结果　本例排除中间表，将整数列 scores 的 [9,9] 映射到标签 9，只出现一次。
- 执行检查　只替换物理关系来源，公开字段仍是 labels。关联写入沿用 N01 的授权与原子性。
- 原文与断言　[TestInsertIntoTableAndConnectToRelatedTableWithArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L72) · [TestQueryParentAndChildrenViaArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L12) · [TestVeryComplexQueryWithArrayColumns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L127)
