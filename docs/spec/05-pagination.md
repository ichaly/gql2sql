# 分页与游标

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## P01 页长和偏移 {#p01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Page($n: Int!) { products(limit: $n, offset: 1) { id } }
```

- 变量 `{"n":1}`
- 预期结果　返回 2。默认页长 50，0 返回空，负数或超过 200 拒绝。
- 执行检查　先过滤再分页。测试宿主默认 20 和嵌套分页。上游无限分析模式与截断提示单独核对。
- 原文与断言　[TestAnalyticsMode_CustomDefaultLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L50) · [TestAnalyticsMode_ExplicitFalseReturns20](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L38) · [TestAnalyticsMode_OffNestedHasImplicitLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L62) · [TestAnalyticsMode_OffReturns20](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L26) · [TestAnalyticsMode_OnReturnsAll](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L90) · [TestAnalyticsMode_PerDBOverride](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L147) · [Example_queryWithLimitOffsetVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/limit_variable_test.go#L12) · [Example_queryWithLimitVariableCappedAtDefaultLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/limit_variable_test.go#L36) · [Example_queryWithVariableLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L482) · [TestResultTruncatedRoots](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L3018)

## P02 主键续页 {#p02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Next($last: ID!) { products(after: $last, limit: 2) { id } }
```

- 变量 `{"last":"1"}`
- 预期结果　只剩 2。传 2 得空页。
- 执行检查　按主键升序排除起点，拒绝与非零 offset 混用。旧加密格式不要求兼容。
- 原文与断言　[Example_queryWithBackwardCompatibleCursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2492) · [Example_queryWithCursorPagination1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1636) · [Example_queryWithCursorPagination2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1692) · [Example_queryWithCursorShortLastPage](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1803)

## P03 复合排序的续读位置 {#p03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(orderBy: {price: desc}, limit: 1) { id cursor } }
```

- 变量 `{}`
- 预期结果　首行 2。沿用排序，将其 cursor 传给 after 后得 1。
- 执行检查　同条 SQL 产生排序值和唯一键。校验方向、过滤范围与租户，拒绝串用游标。
- 原文与断言　[TestCursorPageAndCursorAreReadTogether](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/cursor_page_read_test.go#L22) · [Example_queryWithNamedCursorInvalidVariable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2462) · [Example_queryWithNamedCursorPagination](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2338) · [Example_queryWithNamedCursorPaginationMultiplePages](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2396)

## P04 嵌套独立翻页 {#p04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ categories { id products(after: 1, limit: 1) { id } } }
```

- 变量 `{}`
- 预期结果　分类 7 下为 2，空分类 8 下为 []。
- 执行检查　每个父行独立限制。额外构造多父页，检验没有全局截断或逐父查询。
- 原文与断言　[Example_queryWithNestedIndependentCursors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2548)
