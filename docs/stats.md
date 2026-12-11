# 分组与聚合

对于公开了 country_code 和 price 的商品表，可以直接在 GraphiQL 执行：

```graphql
query {
  products(
    distinct: [country_code]
    where: {id: {lteq: 100}}
    order_by: {count_id: desc}
  ) {
    country: country_code
    count_id
    avg_price
  }
}
```

先按行权限和 id 过滤，再按国家分组。每行返回非空 id 的数量和非空价格的平均值。按数量降序排列，数量相同时按分组键排序。销量排名等报表可对已注册的聚合字段排序，即使结果中省略该字段，仍会检查其聚合权限。

`count_rows` 表示 COUNT(*)，`count_列名` 统计该列非空值。允许的数值度量会生成 `sum_`、`avg_`、`min_` 和 `max_` 字段。具体名称、类型、可用于排序的指标都来自同一份 schema。计数和度量以字符串传输，保留数据库的数值精度；空集合的计数为 "0"，其他没有非空输入的聚合为 null。

`distinct` 接受一个或多个已公开分组列，例如 `[country_code, category_id]`。仅选择聚合字段且省略分组时，返回一行全局统计。分组查询中的普通返回列和普通排序列皆须属于分组键，关联读取要求其来源键也已分组。每页限制作用于组。可用 `Resource.Groups` 和 `Resource.Sums` 限定分组和数值度量，宿主 Policy 再检查本次操作。[编译器回归测试](../table_compiler_test.go)
