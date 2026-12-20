# 新增、修改与删除

把查询改为 `mutation`，继续使用 `products`。每个根字段只选一种写入动作，花括号中列出想读回的字段。

下列命令都在[商品示例](../../examples/README.md)的内存库里运行。每条命令都从相同的初始数据开始，可以独立尝试。

## 新增一件商品

给 `insert` 传入名称和价格。示例会自动填充当前租户和主键。

```sh
go run ./examples -query 'mutation {
  products(insert: { name: "尺子", price: 5 }) { id name price }
}'
```

```json
{ "data": { "products": [{ "id": "3", "name": "尺子", "price": 5 }] } }
```

## 修改指定记录

用 `id` 指定铅笔，`update` 只写需要改变的字段。读回价格可以确认它保持原值。

```sh
go run ./examples -query 'mutation {
  products(id: 1, update: { name: "彩色铅笔" }) { id name price }
}'
```

```json
{ "data": { "products": [{ "id": "1", "name": "彩色铅笔", "price": 3 }] } }
```

## 删除并检查结果

`delete: true` 会返回删除前的可见记录。这里按名称筛选，用 `expectedCount` 确保恰好匹配一条可写记录。

```sh
go run ./examples -query 'mutation {
  products(
    where: { name: { eq: "铅笔" } }
    expectedCount: 1
    delete: true
  ) { id name }
}'
```

```json
{ "data": { "products": [{ "id": "1", "name": "铅笔" }] } }
```

把 `expectedCount` 改为 `2` 再执行，数量不符会产生错误，整个突变回滚。按主键写入时直接传 `id`，不要同时传 `where`。

## 一次写入多条数据

同一张表批量新增时给 `insert` 传对象列表。需要同时创建父子记录时使用[关联写入](../operations.md#关联写入)。同一数据库中的多个写入根字段按文档顺序执行，共用[一个事务](../transactions.md#提交与回滚)。

如果只允许写入，按[写入后不回读](../operations.md#写入后不回读)配置返回值，避免给调用者额外的读取权限。
