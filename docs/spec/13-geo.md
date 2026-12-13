# 地理空间

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## G01 区域包含 {#g01}

PostgreSQL + PostGIS · 候选扩展，未验收

```graphql
{ products(where: {inside: {west: 0, south: 0, east: 2, north: 2}}) { id } }
```

- 变量 `{}`
- 预期结果　点 (1,1) 的 1 命中，点 (3,3) 的 2 不命中。边界点按严格包含排除。
- 执行检查　要求 PostGIS 和统一坐标系，拒绝倒置范围。验证空间索引与租户过滤。
- 原文与断言　[Example_queryWithGeoContains](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/geo_test.go#L46) · [Example_queryWithGeoFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/geo_test.go#L10)
