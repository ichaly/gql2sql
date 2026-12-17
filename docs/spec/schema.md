# P1 客户端校验模型

[用例目录](README.md) · [自省](20-introspection.md)

以下 SDL 是一份覆盖样例所需字段的测试模型，用于静态校验。代表具备全部候选扩展的实例。各 Case 从根字段沿选集和参数查找对应定义。模型只列出用到的字段，不能用于推断实际数据库能力。P4 从引擎自省获得真实 schema 后，以真实结果验收。负例中被禁止的参数组合仍可能通过类型检查。

```graphql
scalar JSON
enum SortDirection { asc desc ascNullsFirst ascNullsLast descNullsFirst descNullsLast }
enum Group { categoryId }
enum Conflict { get }
enum ProductsDocKey { rank title }
input ProductsDocInput { rank: Int title: String }
input ProductsDocPatch { rank: Int title: String removeKeys: [ProductsDocKey!] }
enum Walk { parents children }
input IntFilter { eq: Int gt: Int gte: Int lt: Int lte: Int in: [Int!] isNull: Boolean }
input IdFilter { eq: ID in: [ID!] }
input TextFilter { eq: String in: [String!] contains: String like: String iLike: String regex: String iRegex: String }
input JsonFilter { rank: IntFilter title: TextFilter has: [ProductsDocKey!] hasAny: [ProductsDocKey!] isNull: Boolean }
input ProductOptions { active: Boolean! }
input ProductsBounds { west: Float! south: Float! east: Float! north: Float! }
input ProductsRadius { longitude: Float! latitude: Float! meters: Float! }
input ProductsCoordinate { longitude: Float! latitude: Float! }
input ProductsPolygon { rings: [[ProductsCoordinate!]!]! }
input ProductsWhere {
  id: IdFilter name: TextFilter price: IntFilter sortOrder: IntFilter categoryId: IdFilter
  category: CategoriesWhere and: [ProductsWhere!] or: [ProductsWhere!] not: ProductsWhere
  doc: JsonFilter tags: TagsFilter inside: ProductsBounds near: ProductsRadius
  containsPoint: ProductsCoordinate coversPoint: ProductsCoordinate touchesPoint: ProductsCoordinate
  intersectsPolygon: ProductsPolygon overlapsPolygon: ProductsPolygon coveredByPolygon: ProductsPolygon
}
input TagsFilter { overlaps: [String!] containsAll: [String!] containedIn: [String!] isNull: Boolean }
input CategoriesWhere { name: TextFilter parentId: IdFilter walk: CategoriesWalkWhere not: CategoriesWhere }
input CategoriesWalkWhere { direction: Walk! depth: Int! where: CategoriesWhere! }
input ProductsOrderBy {
  id: SortDirection idList: [ID!] price: SortDirection priceList: [Int!] countRows: SortDirection
  name: SortDirection nameList: [String!] sortOrder: SortDirection sortOrderList: [Int!]
  category: CategoriesColumnOrder rank: SortDirection rankList: [Int!] searchRank: SortDirection
}
input CategoriesColumnOrder { id: SortDirection name: SortDirection }
input CategoriesOrderBy { id: SortDirection idList: [ID!] name: SortDirection nameList: [String!] }
input OrderItemsPrimaryKey { orderId: ID! line: Int! }
input OrderItemsWhere { orderId: IdFilter line: IntFilter }
type OrderItems { orderId: ID! line: Int! product: Products }
type Tags { id: ID! name: String! }
type Categories {
  id: ID! name: String! parentId: ID categories: [Categories!]!
  products(limit: Int, orderBy: [ProductsOrderBy!], after: ID, before: ID): [Products!]!
  walk(direction: Walk!, depth: Int!, where: CategoriesWhere, orderBy: [CategoriesOrderBy!],
    limit: Int = 50, offset: Int, after: ID, before: ID): [Categories!]!
}
type Products {
  id: ID! name: String! price: Int sortOrder: Int categoryId: ID category(where: CategoriesWhere): Categories
  labels: [Tags!]! tags: [String!] doc: JSON rank: Int title: String sumRank: String
  countRows: String! sumPrice: String discounted(percent: Int!): Int
  cursor: ID! categoryName: String searchRank: Float
}
type PublicProducts { id: ID! name: String! }
type News { id: ID! }
input FeedSubjectWhere { products: ProductsWhere categories: CategoriesWhere }
input FeedWhere { subject: FeedSubjectWhere and: [FeedWhere!] or: [FeedWhere!] not: FeedWhere }
type Feed { subject: FeedSubject }
union FeedSubject = Products | Categories
enum CmsCollectionName { products categories }
type CmsItemPermissions {
  update: [String!]!
  delete: Boolean!
  memberships: [String!]!
  transitions: [String!]!
}
type CmsTransition { name: String! from: String! to: String! zh: String! en: String! }
type CmsFilterRelation { name: String! target: String! maxDepth: Int! }
type CmsCollection {
  canRead: Boolean! canCreate: Boolean! canDelete: Boolean!
  filterRelations: [CmsFilterRelation!]!
  name: String! typeName: String! fields: [CmsField!]! transitions: [CmsTransition!]!
  stateField: String! editableState: String! publishedValue: String!
}
type CmsField {
  name: String! operators: [String!]! control: String! readable: Boolean! writable: Boolean! creatable: Boolean!
  relation: String! targets: [String!] jsonColumn: String! mergeField: String! groupable: Boolean! metrics: [String!]!
}
type Query {
  products(id: ID, where: ProductsWhere, orderBy: [ProductsOrderBy!],
    limit: Int = 50, offset: Int, after: ID, before: ID, distinct: [Group!], search: String): [Products!]!
  categories(id: ID, where: CategoriesWhere): [Categories!]!
  orderItems(id: OrderItemsPrimaryKey, where: OrderItemsWhere): [OrderItems!]!
  publicProducts(id: ID): [PublicProducts!]!
  news(id: ID): [News!]!
  feed(where: FeedWhere): [Feed!]!
  bestProducts(min: Int!, options: ProductOptions!, where: ProductsWhere, orderBy: [ProductsOrderBy!],
    limit: Int = 50, offset: Int, after: ID, before: ID, distinct: [Group!]): [Products!]!
  cms: [CmsCollection!]!
  cmsItemPermissions(collection: CmsCollectionName!, id: ID!): CmsItemPermissions
}
input CategoriesAttach { ids: [ID!]! expected: CategoriesWhere }
input CategoriesAttachments { categories: CategoriesAttach }
input CategoriesDetachments { categories: CategoriesAttach }
input CategoriesPatch { name: String parentId: ID }
input CategoriesInsert { id: ID! name: String! parentId: ID }
input CategoriesLink { connect: ID insert: CategoriesInsert }
input ProductsInsert {
  id: ID! name: String! price: Int sortOrder: Int category: CategoriesLink tags: [String!] doc: ProductsDocInput
}
input ProductsPatch { name: String price: Int sortOrder: Int tags: [String!] category: CategoriesLink mergeDoc: ProductsDocPatch }
input ProductsChange { id: ID! patch: ProductsPatch! expected: ProductsWhere }
type Mutation {
  products(id: ID, where: ProductsWhere, orderBy: [ProductsOrderBy!], returnRows: Boolean = true, insert: [ProductsInsert!], onConflict: Conflict,
    update: ProductsPatch, moveTo: ID, changes: [ProductsChange!], expectedCount: Int, delete: Boolean, upsert: ProductsInsert): [Products!]!
  categories(id: ID, returnRows: Boolean = true, update: CategoriesPatch, insert: [CategoriesInsert!], attach: CategoriesAttachments, detach: CategoriesDetachments, returning: CategoriesWhere, orderBy: [CategoriesOrderBy!]): [Categories!]!
  publish(id: ID!): Boolean!
}
type Subscription {
  orderItems(id: OrderItemsPrimaryKey, where: OrderItemsWhere): [OrderItems!]!
  bestProducts(min: Int!, options: ProductOptions!, where: ProductsWhere, orderBy: [ProductsOrderBy!],
    limit: Int = 50, offset: Int, after: ID, before: ID, follow: Boolean, distinct: [Group!]): [Products!]!
  products(id: ID, where: ProductsWhere, orderBy: [ProductsOrderBy!], limit: Int = 50,
    offset: Int, after: ID, before: ID, follow: Boolean, distinct: [Group!], search: String): [Products!]!
}
```

同一表输出类型复用于行和聚合时，聚合选择不读取未分组的行字段。示例中的 cursor 是按行投影的续读位置，末行可传给 after，首行可传给 before。follow 仅在支持续页的订阅列表上公开。只读、仅详情、禁用订阅和未安装扩展等场景须分别重建 schema。
