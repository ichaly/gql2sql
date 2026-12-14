# 查询、写入与自省

建表后重新构建引擎，GraphiQL 的 Docs 会列出本次 schema 的资源、输入、运算符、枚举、返回类型和参数说明。根字段及列名使用 camelCase，类型使用 PascalCase，保留单复数。使用标准 GraphQL 变量、别名、片段和条件指令。

```graphql
query Catalog($after: ID) {
  products(limit: 20, after: $after) {
    id
    name
    category { name }
    tags(limit: 3, orderBy: {id: desc}) { name }
  }
  total: products { countRows }
}
```

一次同库查询中的多个根字段、关联、过滤、聚合和分页共同生成一条参数化数据 SQL。纯自省不查业务表。可选的修订号回调、宿主 Loader 和远程网关有各自的 I/O。

## 读取与分页

| 写法 | 含义 |
|---|---|
| `products(id: "1") { name }` | 按主键返回至多一行的列表，不存在或不可见时返回 []。id 不与列表参数混用 |
| `products(where: {id: {in: [1, 2]}}) { id }` | 批量读取匹配的可见行 |
| `products(where: {price: {gte: 5, lte: 80}}) { id }` | 两个边界均包含在内 |
| `products(where: {category: {name: {eq: "文具"}}}) { id }` | 至少存在一条符合条件且可见的关联记录 |
| `products(orderBy: [{price: desc}, {name: asc}], limit: 20, offset: 40) { id }` | 按列表顺序排序，未指定的主键追加为稳定排序键 |
| `products(orderBy: {category: {name: asc}}) { id }` | 按单值关联的列排序。目标行不可见时保留父行，排序值为空。禁止按集合排序 |
| `products(after: "50", limit: 20) { id }` | 从上一页最后一个主键之后取数，要求主键升序、零 offset、无分组 |

每页默认 50 条，宿主可用 `Config.DefaultLimit` 设为 1 至 200，自省会列出配置后的默认值。客户端可显式请求 0 至 200 条。集合关系的分页参数对每个父对象独立生效。比较操作按列类型生成，可通过 `__type` 查看。文字子串使用 `contains`，SQL 通配符模式使用 `like`，空值判断使用 `isNull`。同一列可以写成 `id: {or: [{eq: 1}, {gte: 100}]}`。同一对象中的条件同时生效，`and`、`or` 与 `not` 可嵌套。租户及行权限与客户端条件一起进入 SQL。

单主键表的未分组根列表支持签名游标。例如查询 `products(orderBy: {price: desc}, limit: 20) { id price cursor }`，下一页将末行的 `cursor` 作为 `after` 变量传入，保留排序、筛选和授权范围。最多 12 个可读的本表排序列，含自动追加的主键。不能与非零 offset、关联排序或分组混用。签名保护完整性，排序值未加密。实例重建后必须重新开始。原始主键续读保留前缀 `g2.` 给签名游标。

JSON 和 PostgreSQL JSONB 列使用自省中的 `JSON` 标量，直接读取或替换整个值。写入变量可传对象、数组、字符串、数字和布尔值，例如 `update: {metadata: $payload}`。可空列写入 `null` 会清空该列，`isNull` 按数据库 NULL 过滤。

## 写入

```graphql
mutation Rename($id: ID!, $name: String!) {
  products(update: {name: $name}, where: {id: {eq: $id}}) { id name }
}
```

每个表 mutation 选择一个动作。schema 根据表结构、可写字段和允许的操作生成参数。更新和删除要求 `id` 或有效的 `where`，二者互斥。返回值为当前身份可读的行列表，可选择普通字段和关联。根对象的聚合使用集合查询。

| 参数 | 返回和约束 |
|---|---|
| `insert` | 创建后返回记录。传单个对象或对象列表。批量模式下每行须提供主键和相同的列集合，三个数据库都能用一条 INSERT 写入并准确回读 |
| `changes` | 传 1 至 200 项，例如 `[{id: 1, patch: {price: 11}}, {id: 2, patch: {price: 22}}]`。一次批量更新，重复或不可用的键、空补丁均使整批失败 |
| `update` | 更新匹配行，省略的列保留原值，可空列传 `null` 时清空。返回修改后的记录 |
| `upsert` | 提供主键和创建输入，已有可更新记录时修改，否则尝试创建。需要创建和更新权限。唯一约束冲突会回滚 |
| `delete: true` | 删除匹配行，返回删除前的可见数据 |

按主键修改或删除单行可以使用 `products(id: $id, update: {name: $name}) { id name }`。返回零或一行的列表，动作和返回字段沿用原有权限。

同一 mutation 的根字段在同一事务中依次执行。数据库支持且读取权限允许时，普通更新和删除直接使用 RETURNING。需要稳定记录集合、关联投影或方言缺少 RETURNING 时，在该事务内定位或回读记录。显式传入已有事务时，调用者负责提交或回滚。[事务与 GORM](transactions.md)

跨表业务写入可以注册具名 mutation，多对多成员变更可以声明专用操作。[自定义动作](extensions.md) · [多对多成员](many.md)

## 关联写入

对于指向其他表单列主键的可写单值关系，输入使用关系名。以下两个例子分别演示新建时同时新增分类，以及更新时绑定已有分类。普通列、筛选条件与查询结果仍使用 `categoryId`。

```graphql
mutation Create {
  products(insert: {id: 4, name: "米", category: {insert: {id: 9, name: "粮食"}}}) {
    id category { name }
  }
}
mutation Reassign {
  products(id: 1, update: {category: {connect: 8}}) { id category { name } }
}
```

新增时 `connect` 和 `insert` 互斥。更新和 upsert 只允许绑定已有目标，清空可空关联传 `category: null`。写入前检查目标身份和行范围，同一列的多个目标合并核对。嵌套新增最多八层，每批仍遵循相同列和显式主键要求。自引用父键沿用列名，如 `parentId`。批量新增时按依赖排序，拒绝批内环。现有树的任意换父防环仍需业务约束。多对多成员使用[显式成员动作](many.md)。

## GraphiQL 自省

```graphql
query Docs {
  __schema {
    queryType { fields { name description args { name description defaultValue } } }
    mutationType { fields { name description args { name description } } }
    subscriptionType { fields { name description } }
  }
  __type(name: "Products") { fields { name description } }
}
```

普通字段和聚合字段共用表的输出类型。组合约束在相应参数说明中列出，并在编译阶段校验。例如按国家分组时，普通返回列和排序列应属于分组键。业务角色仍需独立授权；自省展示本实例已注册的能力。[统计](stats.md) · [订阅与传输](subscriptions.md)
