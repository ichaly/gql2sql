---
pageClass: quick-start
description: 用内存 SQLite 跑通第一条 GraphQL 查询，读取商品、分类和标签，再切换租户验证数据范围。
---

# 快速开始

用 Go 把数据库表变成 GraphQL API。

先用 gql2sql 查询一张商品表。示例自带内存 SQLite，**无需安装数据库**，每次运行都会重建数据。已有数据库可以直接[接入 Go 项目](docs/guide/connect.md)。

## 准备环境

安装 Go 1.27.4 或更高版本和 C 编译器，确认 `go env CGO_ENABLED` 输出 `1`。

```sh
git clone --depth 1 https://github.com/ichaly/gql2sql.git
cd gql2sql
```

## 查询商品

用 `products` 指定商品表，在花括号里选出编号、名称和价格。

```sh
go run ./examples -query '{ products { id name price } }'
```

默认以租户 A 的身份查询。看到这支铅笔，就说明从 GraphQL 到 SQLite 的查询已跑通。

```json
{ "data": { "products": [{ "id": "1", "name": "铅笔", "price": 3 }] } }
```

## 一起读取分类和标签

给 `products` 传入主键 `id: 1`，再选择 `category` 和 `tags`。这次查询只执行一条数据 SQL。

::: code-group

```graphql [GraphQL]
{
  products(id: 1) {
    name
    category { name }
    tags { name }
  }
}
```

```sh [终端运行]
go run ./examples -query '{
  products(id: 1) {
    name
    category { name }
    tags { name }
  }
}'
```

```json [返回结果]
{
  "data": {
    "products": [{
      "name": "铅笔",
      "category": { "name": "文具" },
      "tags": [{ "name": "新品" }]
    }]
  }
}
```

:::

**表操作始终返回列表**。按主键命中时列表只有一项，没有匹配记录时返回 `[]`。商品只有一个分类，所以 `category` 是对象。商品可以有多个标签，所以 `tags` 是列表。

## 切换租户

加上 `-tenant B` 重跑第一条查询。这次只会看到编号为 `"2"` 的钢笔，价格是 `15`。

```sh
go run ./examples -tenant B -query '{ products { id name price } }'
```

`-tenant` 只用于本地演示。实际应用从已验证的会话取得租户，由[权限策略](docs/policy.md)限制每次查询可以读取的行。

## 接下来做什么

- [接入 Go 项目](docs/guide/connect.md)　复用连接池，配置只读权限并执行第一条查询。
- [查询与筛选](docs/guide/read.md)　找出价格不超过 5 元的文具，统计数量和总价。
- [新增、修改与删除](docs/guide/write.md)　在内存库里试一次写入，检查返回的记录。
