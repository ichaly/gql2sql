# 查询与筛选

从[快速开始](../../index.md)的商品库中找到想要的记录。下列示例都能在仓库根目录运行，每条命令使用一份全新的数据。

## 按主键查询

已知编号就传 `id`。用别名给同一个表的两次查询分别命名，返回值会保留这两个名字。

```sh
go run ./examples -query '{
  pencil: products(id: 1) { id name }
  missing: products(id: 99) { id name }
}'
```

```json
{
  "data": {
    "pencil": [{ "id": "1", "name": "铅笔" }],
    "missing": []
  }
}
```

匹配不到记录时读取 `[]` 即可。执行失败时先检查 `errors`，例如没有读取权限和查询字段写错都会产生错误。

## 按条件筛选

用 `where` 查找名称包含“笔”、价格不超过 5 元的商品。同一个对象里的条件要同时满足。

```sh
go run ./examples -query '{
  products(where: { name: { contains: "笔" }, price: { lte: 5 } }) {
    name
    price
  }
}'
```

租户 A 能看到铅笔。给命令加上 `-tenant B`，钢笔的价格为 15，结果为空列表。

| 想找的商品 | `where` 的写法 |
| --- | --- |
| 指定的多个编号 | `{ id: { in: [1, 2] } }` |
| 价格在 3 到 10 元之间，含两端 | `{ price: { gte: 3, lte: 10 } }` |
| 名称含“笔”或“尺” | `{ or: [{ name: { contains: "笔" } }, { name: { contains: "尺" } }] }` |
| 属于文具分类 | `{ category: { name: { eq: "文具" } } }` |

## 同时返回明细和汇总

用 `category.name` 筛选文具，分别选择明细和汇总字段。两个根字段使用各自的条件，所以给两处都加上分类限制。

```sh
go run ./examples -query '{
  products(where: { category: { name: { eq: "文具" } } }) {
    name price
  }
  summary: products(where: { category: { name: { eq: "文具" } } }) {
    countRows sumPrice
  }
}'
```

```json
{
  "data": {
    "products": [{ "name": "铅笔", "price": 3 }],
    "summary": [{ "countRows": "1", "sumPrice": "3" }]
  }
}
```

示例配置下，计数和求和以字符串返回。需要按分类统计时，继续看[分组与聚合](../stats.md)。

## 查看可用字段

在 GraphiQL 的 Docs 面板中打开 `Query → products`，查看参数、输入类型和示例。也可以在终端用自省查询列出 `Products` 的输出字段。

```sh
go run ./examples -query '{ __type(name: "Products") { fields { name } } }'
```

示例隐藏了成本列，所以列表里能找到 `price`，找不到 `costPrice`。表结构、命名或配置有变化时，先更新引擎，再刷新客户端的 [Schema](../operations.md#graphiql-自省)。
