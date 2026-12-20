# 关联查询

商品和分类存在同一个数据库里时，可以在商品查询中直接选择分类。先用[商品示例](../index.md)看结果，再根据自己的表结构配置关系。

```sh
go run ./examples -query '{ products { name category { name } } }'
```

```json
{ "data": { "products": [{ "name": "铅笔", "category": { "name": "文具" } }] } }
```

## 本地多对一关联

以 `products.category_id → categories.id` 为例，两个表进入同一引擎后，单列物理外键可直接生成 `Products.category`。如果没有物理外键，可以在自动发现的基础上补一条逻辑关联。

```go
Discovery: &gql2sql.Discovery{Overrides: []gql2sql.Resource{{
    Table: "products",
    Joins: map[string]gql2sql.Join{
        "category": {Column: "category_id", Table: "categories"},
    },
}}},
```

## 关系命名与嵌套读取

`Joins` 的键决定 GraphQL 字段名，目标列为目标资源的单列主键。已有物理外键时可用 `Relations: map[string]string{"category": "category_id"}` 指定公开名。只有数据库位于同一个引擎时才使用这两种配置。

`products { name category { name } }` 在一条 SQL 中先限定商品页，再用相关子查询读取分类。继续选择分类的同库关联时，编译器递归展开其投影。目标不存在或行策略过滤掉目标时关系为 null。来源和目标都会执行访问策略。普通外键还会在目标表上生成反向一对多集合，例如从分类读取 products；集合支持独立过滤、排序和分页。

[中间表集合](many.md) · [跨服务引用](gateway.md) · [SQL 次数回归](../transport_test.go)

[返回模块目录](../README.md)
