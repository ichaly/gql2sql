# 计数、分组和求和

统计商品总量，并分别计算各分类的条数和价格合计：

```graphql
query Summary {
  total: countProduct
  byCategory: statsProduct(group: BY_category_id, first: 20) {
    group
    count
    sum_price
  }
}
```

## 统计字段与返回值

只需总数时调用 `countProduct(where: ...)`。需要金额、数量或者按分类汇总时调用 `statsProduct`。发现模式从公开列推断可分组字段，从非主键数值列推断可求和字段。显式设置 `Resource.Groups`、`Resource.Sums` 可分别缩小范围；两者均为空时没有统计根字段。

`group` 接受一个枚举值，枚举成员可通过自省取得。提供分组时按该列排序，每个分组一行；省略分组时汇总符合条件的全部记录。`first` 控制返回的汇总行数，范围 0 至 200，默认 50。只会计算投影中选择的求和字段。过滤条件与行权限在聚合前进入 SQL，统计聚合字段会交给 Policy 校验。

返回的 count 和非空 sum 都是字符串；没有匹配记录且不分组时 count 为 "0"，SQL SUM 为 null。group 也是可空字符串。SQL 引擎决定小数精度和空值排序。当前没有跨服务聚合、多维 group 或自定义聚合表达式。

[运行商品样例](../examples/README.md) · [返回模块目录](../README.md)
