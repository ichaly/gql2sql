# 递归

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## T01 上下级与深度 {#t01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ categories(id: 8) { walk(direction: parents, depth: 2) { id } } }
```

- 变量 `{}`
- 预期结果　父级只含 7。反向从 7 找 children 得 8。
- 执行检查　递归逐层过滤，排除起点并按键去重，深度范围为 1 至 16，越界在 SQL 执行前拒绝。非起点上的环最多展开至深度上限。
- 原文与断言　[Example_queryWithRecursiveRelationship1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2001) · [Example_queryWithRecursiveRelationship2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2039)

## T02 递归聚合 {#t02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ categories(id: 7) { walk(direction: children, depth: 1) { id products { countRows } } } }
```

- 变量 `{}`
- 预期结果　8 下汇总为 [{"countRows":"0"}]。
- 执行检查　先确定可见节点再聚合，重复路径不应重复计数。
- 原文与断言　[Example_queryWithRecursiveRelationshipAndAggregations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2072)
