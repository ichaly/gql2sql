# 排序与游标分页

列表显示页码时用 `offset`。连续加载下一页时用 `cursor`，客户端不需要自己拼接边界条件。

## 按价格排序

下面取价格最高的 10 件商品。价格相同的商品按名称升序排列，必要时引擎会追加主键，让排序结果稳定。

```sh
go run ./examples -query '{
  products(orderBy: [{price: desc}, {name: asc}], limit: 10, offset: 0) {
    id name price
  }
}'
```

把 `offset` 改成 `10` 可以跳过前 10 条。商品示例中租户 A 只有一条记录，所以第二页是 `[]`。

## 获取第一页

在持续运行的 GraphQL 服务中执行下面的查询。只需多选择一个 `cursor` 字段，每一行都会带上自己的位置。

```graphql
query Page($after: ID) {
  products(orderBy: {price: desc}, limit: 10, after: $after) {
    id name price cursor
  }
}
```

第一次请求不传变量。后续请求保持查询文档不变，把上一页**末行**的 `cursor` 原样传给 `after`。结果为空时停止翻页。

## 返回上一页

把变量和参数都换为 `before`，传入当前页**首行**的 `cursor`。引擎取边界之前最近的 10 条，仍以原来的顺序返回。

```graphql
query Previous($before: ID!) {
  products(orderBy: {price: desc}, limit: 10, before: $before) {
    id name price cursor
  }
}
```

`after` 和 `before` 只能选一个，也不能和非零 `offset` 混用。改变筛选、排序或访问范围时，从第一页重新开始。

## 在命令行验证边界

[商品示例](../../examples/README.md)每次执行都会新建引擎，默认游标密钥也会变化。按主键升序时可以直接用原始主键续读。下面跳过编号 1 的铅笔，租户 A 没有更多记录，因此返回空列表。

```sh
go run ./examples -query '{ products(after: "1", limit: 10) { id name } }'
```

需要跨实例或重启后续读时，同一部署的实例应使用相同的 `Config.CursorKey`，由宿主提供专用的 64 字节随机密钥。分组、关联和页长限制见[读取与分页](../operations.md#读取与分页)。
