# P1 客户端校验模型

[用例目录](README.md) · [自省](20-introspection.md)

以下 SDL 是一份覆盖样例所需字段的测试模型，用于静态校验。代表具备全部候选扩展的实例。各 Case 从根字段沿选集和参数查找对应定义。模型只列出用到的字段，不能用于推断实际数据库能力。P4 从引擎自省获得真实 schema 后，以真实结果验收。负例中被禁止的参数组合仍可能通过类型检查。

```graphql
scalar JSON
enum Direction { asc desc }
enum Group { categoryId }
enum Conflict { get }
enum Key { rank title }
enum Walk { parents children }
input IntFilter { eq: Int gt: Int gte: Int lt: Int lte: Int in: [Int!] isNull: Boolean }
input IdFilter { eq: ID in: [ID!] }
input TextFilter { eq: String in: [String!] contains: String }
input JsonFilter { rank: IntFilter title: TextFilter has: Key }
input Area { west: Float! south: Float! east: Float! north: Float! }
input ProductsWhere {
  id: IdFilter name: TextFilter price: IntFilter categoryId: IdFilter
  category: CategoriesWhere and: [ProductsWhere!] or: [ProductsWhere!] not: ProductsWhere
  doc: JsonFilter tags: TagsFilter inside: Area
}
input TagsFilter { overlaps: [String!] }
input CategoriesWhere { name: TextFilter }
input ProductsOrderBy {
  id: Direction price: Direction countRows: Direction
  category: CategoriesOrderBy rank: Direction
}
input CategoriesOrderBy { name: Direction }
input OrderItemsWhere { orderId: IdFilter line: IntFilter }
type OrderItems { orderId: ID! line: Int! product: Products }
type Tags { id: ID! name: String! }
type Categories {
  id: ID! name: String!
  products(limit: Int, orderBy: [ProductsOrderBy!], after: ID): [Products!]!
  walk(direction: Walk!, depth: Int!): [Categories!]!
}
type Products {
  id: ID! name: String! price: Int categoryId: ID category: Categories
  labels: [Tags!]! tags: [String!]! doc: JSON rank: Int sumRank: String
  countRows: String! sumPrice: String discounted(percent: Int!): Int
  cursor: ID! categoryName: String
}
type PublicProducts { id: ID! name: String! }
type News { id: ID! }
type Feed { subject: Subject }
union Subject = Products | Categories
type CmsCollection { name: String! fields: [CmsField!]! }
type CmsField { name: String! control: String! writable: Boolean! }
type Query {
  products(id: ID, where: ProductsWhere, orderBy: [ProductsOrderBy!],
    limit: Int = 50, offset: Int, after: ID, distinct: [Group!], search: String): [Products!]!
  categories(id: ID): [Categories!]!
  orderItems(where: OrderItemsWhere): [OrderItems!]!
  publicProducts(id: ID): [PublicProducts!]!
  news(id: ID): [News!]!
  feed: [Feed!]!
  bestProducts(min: Int!, options: JSON): [Products!]!
  cms: [CmsCollection!]!
}
input CategoriesInsert { id: ID! name: String! parentId: ID }
input CategoriesLink { connect: ID insert: CategoriesInsert }
input ProductsInsert {
  id: ID! name: String! price: Int category: CategoriesLink tags: [String!]
}
input ProductsPatch { name: String price: Int tags: [String!] category: CategoriesLink mergeDoc: JSON }
input ProductsChange { id: ID! patch: ProductsPatch! }
type Mutation {
  products(id: ID, where: ProductsWhere, insert: [ProductsInsert!], onConflict: Conflict,
    update: ProductsPatch, changes: [ProductsChange!], delete: Boolean, upsert: ProductsInsert): [Products!]!
  categories(insert: [CategoriesInsert!]): [Categories!]!
  publish(id: ID!): Boolean!
}
type Subscription {
  products(id: ID, where: ProductsWhere, orderBy: [ProductsOrderBy!], limit: Int = 50,
    offset: Int, after: ID, distinct: [Group!], search: String): [Products!]!
}
```

同一表输出类型复用于行和聚合时，聚合选择不读取未分组的行字段。示例中的 cursor 是按行投影的续读位置，和只用整数主键的当前 after 实现仍有差异。只读、仅详情、禁用订阅和未安装扩展等场景须分别重建 schema。
