# 分组与聚合

对于公开了 countryCode 和 price 的商品表，可以直接在 GraphiQL 执行：

```graphql
query {
  products(
    distinct: [countryCode]
    where: {id: {lte: 100}}
    orderBy: {countId: desc}
  ) {
    country: countryCode
    countId
    avgPrice
  }
}
```

先按行权限和 id 过滤，再按国家分组。每行返回非空 id 的数量和非空价格的平均值。按数量降序排列，数量相同时按分组键排序。销量排名等报表可对已注册的聚合字段排序，即使结果中省略该字段，仍会检查其聚合权限。

`countRows` 表示 COUNT(*)，`countId` 统计 id 列非空值。允许的数值度量会生成 `sumPrice`、`avgPrice`、`minPrice` 和 `maxPrice` 等 字段。具体名称、类型、可用于排序的指标都来自同一份 schema。默认把计数和度量作为字符串传输。启用 `Config.NumericScalars` 后，数值主键、精确数值和聚合可通过自省中的 `DatabaseNumber` 输出 JSON 数字。BIGINT 和 DECIMAL 等精确数值列的输入支持数字和十进制数字字符串。大整数和高精度小数需要客户端使用精确数字解析器。默认配置下，空集合的计数为 "0"，其他没有非空输入的聚合为 null。

`distinct` 接受一个或多个已公开分组列，例如 `[countryCode, categoryId]`。如果查询和排序都没有聚合，每组按 `orderBy` 选择一条完整可见记录，再对这些记录排序和分页。排序冲突时取主键升序的第一条。仅选择聚合字段且省略分组时，返回一行全局统计。分组查询中的普通返回列和普通排序列皆须属于分组键，关联读取要求其来源键也已分组。每页限制作用于组。可用 `Resource.Groups` 和 `Resource.Sums` 限定分组和数值度量，宿主 Policy 再检查本次操作。[编译器回归测试](../table_compiler_test.go)
