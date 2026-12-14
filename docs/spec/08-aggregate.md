# 聚合与分组

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## A01 全局统计 {#a01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products { countRows sumPrice } }
```

- 变量 `{}`
- 预期结果　一项，计数 "2"、合计 "30"。空集返回计数 "0"、合计 null。
- 执行检查　先做行权限，禁止 count 权限自动获得 sum。只保留平铺指标。
- 原文与断言　[TestAnalyticsMode_SingleAggregateQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L110) · [Example_queryWithAggregation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L818) · [Example_queryWithGlobalAggBrokenMdFix](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2827) · [Example_queryWithHasuraCompatibleAggregation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L841)

## A02 显式分组与排名 {#a02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(distinct: [categoryId], orderBy: {countRows: desc}) { categoryId countRows } }
```

- 变量 `{}`
- 预期结果　分类 7 一组，计数 "2"。选未分组 name 报错。
- 执行检查　分组前授权，按聚合值和分组键稳定排序。拒绝通过未分组键关联。
- 原文与断言　[Example_queryWithAggregationBlockedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L919) · [Example_queryWithAggregationOrderedByAggregate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L880) · [TestStage3_DistinctAggregateNestedJoinThroughNonDistinctColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2881)

## A03 按组取首行 {#a03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(distinct: [categoryId], orderBy: {price: desc}, limit: 1) { id } }
```

- 变量 `{}`
- 预期结果　返回 2。价格并列取较小主键。
- 执行检查　每组先排序选代表，再全局分页。不能对完整投影简单去重。
- 原文与断言　[Example_queryWithLimitOffsetOrderByDistinctAndWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L338)
