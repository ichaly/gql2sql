# 全文搜索

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## S01 全文匹配 {#s01}

PostgreSQL · [规格回归](../../spec_test.go)已覆盖，其他方言不声明此参数

```graphql
query Search($q: String!) { products(search: $q) { id } }
```

- 变量 `{"q":"tea"}`
- 预期结果　测试文档仅 1 和跨租户 3 含 tea，只返回 1。
- 执行检查　使用指定文本列的 GIN 表达式索引和 english 配置，验证生成 SQL 的 EXPLAIN 计划。参数化检索，拒绝空输入，禁止命中不可搜索列。
- 原文与断言　[Example_queryBySearch](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L635)
