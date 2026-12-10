# CRUD、分页与自省

对于含有 `price` 列且通过 `category_id` 外键引用分类的商品表，可直接执行：

```graphql
query Catalog($after: ID) {
  listProduct(first: 50, after: $after) {
    id
    name
    category { name }
  }
  statsProduct(group: BY_category_id) { group count sum_price }
}
```

## 分页与操作参数

列表默认按主键升序，`after` 为上一页最后一条主键，默认 50 条，上限 200 条。过滤输入支持已开放列的等值条件。主键使用 ID；大整数、十进制数、计数和受影响行数使用字符串传输。统计采用底层数据库的数值语义。普通资源使用单列主键，支持多对一关系和通过中间表的多对多集合。内置三种方言将每个 get/list 根字段及其同库多层关联编译为一条参数化 SQL。多个独立根字段分别执行，宿主自定义 Loader 和跨服务关系有各自的数据访问。配置错误、歧义关系和不支持的公开字段类型会阻止构建。

| 根字段（以 Product 为例） | 参数与结果 |
|---|---|
| `getProduct` | 以 `id: ID!` 获取可见对象，没有匹配行时返回 null |
| `listProduct` | `where` 中多个等值条件同时生效。主键公开时可传 `ids` 批量选择，最多 200 个 |
| `countProduct` | 可用相同的 `where`，返回符合行权限的总条数，类型为 String |
| `createProduct` | 输入来自可写列。必填且无默认值的普通列在创建输入中必填，无默认值的非生成主键也需提供 |
| `updateProduct` | 以 `id` 定位，用 `input` 提交要更新的列 |
| `deleteProduct` | 以 `id` 定位。三个写入操作均返回受影响行数字符串，例如 `"1"` |

## 搜索、范围与排序

```graphql
query Search {
  listProduct(contains: {name: "笔"}, min: {price: 2}, max: {price: 80},
              order: DESC_price, first: 20, offset: 0) { id name price }
  countProduct(contains: {name: "笔"}, min: {price: 2}, max: {price: 80})
}
```

where、contains、min、max 可组合，各字段之间使用 AND。contains 对文本列进行字面子串匹配，百分号和下划线按普通字符处理，大小写由数据库的 LIKE 和排序规则决定。数值与日期时间字段可使用包含边界的 min/max，参数类型以自省为准。相同过滤可用于列表、计数、统计，已启用的 watch 沿用列表参数。

order 是由公开列生成的枚举，升序使用 ASC_列名，降序使用 DESC_列名。重复的排序值用主键升序区分，空值位置沿用数据库默认。自定义排序使用 first/offset 分页；并发增删可能改变页边界。after 仅用于按主键升序且 offset 为零的列表。显式筛选和排序字段均检查 filter 权限。普通 B 树索引通常无法加速任意位置的子串搜索，大表应在真实数据量下验证执行计划。

## 通过自省确认可用操作

自动发现时，隐藏必填且无默认值的非租户列可能使创建操作无法生成；隐藏主键会移除按键读取、更新、删除和游标参数。可写列为空时没有更新操作。管理后台应从自省中读取可用操作、参数、输入类型和必填性，再按业务权限展示按钮。共享 schema 不描述当前用户能看到哪些行。

```graphql
query Inspect {
  __schema { queryType { fields { name } } mutationType { fields { name } } }
  __type(name: "Product") { fields { name } }
}
```

```graphql
mutation Rename { updateProduct(id: "1", input: {name: "彩色铅笔"}) }
```

[可执行的查询与修改示例](../examples/README.md)

[返回模块目录](../README.md)
