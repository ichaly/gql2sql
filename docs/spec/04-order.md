# 排序

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## O01 动态多列排序 {#o01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Sort($by: [ProductsOrderBy!]!) { products(orderBy: $by) { id } }
```

- 变量 `{"by":[{"price":"desc"},{"id":"asc"}]}`
- 预期结果　先 2 后 1。同价按 id 升序。
- 执行检查　只接受枚举和允许列，每项一列。禁止用户字符串作为 SQL 标识符。
- 原文与断言　[Example_queryWithDynamicOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L191) · [Example_queryWithOrderByList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L308)

## O02 关联列排序 {#o02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(orderBy: {category: {name: asc}}) { id } }
```

- 变量 `{}`
- 预期结果　同一分类按主键得 1、2。隐藏分类时仍保留父行。
- 执行检查　只允许单值路径，拒绝直接按集合排序。关联排序列也检查权限。
- 原文与断言　[Example_queryWithNestedOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L279)
