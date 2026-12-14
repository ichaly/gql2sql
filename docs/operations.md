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

## 分区读取约束

`Resource.PartitionKey` 留空时不限制读取范围。填写公开列的数据库原名可要求查询限定该列。设为 `gql2sql.TemporalPartition` 时，构建阶段按 created_at、event_time、updated_at、timestamp、ingested_at 的顺序选取第一个公开的日期或时间戳列，忽略列名大小写。找不到时构建失败。自省中 `where` 的说明给出实际 GraphQL 字段名。

等值、非空 `in` 或同时具有上下界的范围有效。每个 `or` 分支都要满足约束，`limit`、排序和单边范围不能替代分区条件。按分区主键读取、关联键等值限定或策略已限定该列时无需重复传入。策略设置 `Grant.AllowUnboundedRead` 仅豁免分区检查，租户和行权限继续生效。

## 只读计算字段

通过 `Resource.Computed` 明确登记字段。以下配置选取单值关联上的列，并把本地价格计算为折后整数。列名使用物理名，关联名和计算字段名使用自省中的公开名。

```go
Computed: map[string]engine.Computed{
    "coverDescription": {
        Relation: "asset", Column: "description", Description: "商品封面描述。",
    },
    "discounted": {
        Column: "price", Type: gql.Int, Description: "折后价格。",
        Args: map[string]engine.Parameter{
            "percent": {
                Type: gql.Int, Description: "优惠百分比，0 至 100。",
                Valid: func(v any) bool {
                    n, ok := v.(int)
                    return ok && n >= 0 && n <= 100
                },
            },
        },
        SQL: func(price string, bind func(string) string) string {
            return "ROUND(" + price + " * (100.0 - " + bind("percent") + ") / 100.0)"
        },
    },
},
```

`SQL` 仅由可信宿主编写，必须只引用传入的列。每次使用参数时按 SQL 出现顺序调用一次 `bind`，不要复用问号占位符。客户端只能提供自省声明的必填标量参数。字段用于读取行，不能写入、筛选、排序或用于分组。宿主策略检查计算字段和来源列，关联还检查关联名、连接键及目标读取权限。目标行不可见时保留主记录并返回 null。

无参数计算字段可通过 `cms.Collection.Fields` 按公开名登记中英文标签。工作台只在相关字段有读取权限时列出。见[商品规格](cms.md#商品规格)。

## PostgreSQL 表返回函数

在返回表的 `Resource.Functions` 中按公开根字段名登记 `TableFunction`。函数与表须同 schema，要求当前连接可执行、按调用者权限运行、稳定或不可变，且返回 `SETOF` 对应表。构建时核对准确签名。只登记经宿主审核、按原表语义返回真实行的函数。外层行权限不能防止函数内部读取或泄露其他数据。

`Args` 按位置声明必填参数。GraphQL 的 Int、Float、Boolean、String 和输入对象分别绑定 PostgreSQL 的 int4、float8、bool、text 和 jsonb。用 `Filters` 显式列出函数内部筛选所用的公开列，无筛选列时传空切片。策略通过 `Access.Function` 和 `Access.Filters` 检查函数和依赖列，沿用列表、计数或统计权限。

[示例函数](spec/09-function.md#x03)返回列表，支持筛选、关联、聚合、分页和订阅。函数名及参数参与游标签名。函数可能读取其他表，因此绕过单表结果缓存。修改函数后重新构建引擎。

## PostGIS 矩形筛选

将 `Resource.Point` 设为数据库中一个 `geometry(Point,4326)` 列名后，`where.inside` 接受 west、south、east、north 四个必填浮点数。经度范围为 -180 至 180，纬度范围为 -90 至 90。西界必须小于东界，南界必须小于北界。跨日期变更线的区域应拆成两个矩形。边界点不命中。

[区域包含示例](spec/13-geo.md#g01)使用参数绑定和严格包含判断。物理列参与筛选授权，启用筛选不会公开原始坐标。可在该列创建 GiST 索引。PostgreSQL 自动发现会排除扩展拥有的表。

## PostgreSQL 全文检索

在资源中指定 `Search: engine.Search{Column: "description", Config: "english"}`。只允许已公开的单个 text 或 varchar 列，配置名须存在于 PostgreSQL 的 pg_catalog。数据库管理员可创建匹配的 GIN 表达式索引。

```sql
CREATE INDEX product_search ON products
USING gin (to_tsvector('pg_catalog.english'::regconfig, coalesce(description,'')));
```

查询 `products(search: "green tea") { id }` 按 `plainto_tsquery` 匹配分词后的全部有效词。不得传空白字符串。列过滤权限和租户条件照常生效。可以叠加 `where` 和排序，更改搜索词后需从第一页重新读取。未配置时自省没有 `search` 参数。示例中的 english 用于英文词形归并，不提供中文分词。

## 多态关联

一个字段可能指向不同集合时，在来源资源声明类型列、目标编号列和固定映射。以下配置用于 [R04](spec/06-relation.md#r04)。

```go
engine.Resource{
    Table: "feed",
    Writable: []string{},
    Operations: []string{"list", "get", "count"},
    Polymorphic: map[string]engine.Polymorphic{
        "subject": {
            Kind: "kind", ID: "item_id",
            Targets: map[string]string{"product": "products", "category": "categories"},
        },
    },
}
```

类型列使用文本，严格区分大小写。目标表须有可读的单列键，且与来源编号同属整数、文本或 UUID 类型。两个来源列必须公开且禁止通用写入，变更关联由宿主负责。自省中的 `FeedSubject` 是 `Products` 和 `Categories` 的联合类型，使用 `__typename` 和类型片段读取目标记录。该字段不接受表名、筛选、聚合或分页参数。

各分支先按类型解析字段和指令，再分别授权。拒绝读取字段会使查询失败。类型未登记、空引用、目标缺失或被行策略过滤时返回 null。每条请求最多展开 128 个多态分支。分支选择在同一条数据 SQL 内完成，目标越多，生成的表达式越多。

## 只读 SQL 视图

自动发现只发布符合要求的表。要开放数据库中已建好的视图，在 `Discovery.Overrides` 中显式登记物理视图名和允许读取的列。例如下面的视图来自 CMS 示例，实例已配置去掉 `app_` 前缀。

```go
engine.Resource{
    Table: "app_low_stock",
    View: &engine.View{Key: "id"},
    Fields: []string{"id", "name", "stock"},
    Tenant: "tenant_id",
}
```

查询、订阅、授权和排序沿用普通集合。声明的键须在视图中唯一且非空，并包含在公开列中。根字段按 `id` 查询时最多读两条可见记录，若命中两条则报错。使用 `&engine.View{}` 表示无键，只提供集合读取，分页时应指定稳定排序。无键视图不能登记为需要详情页的 CMS 集合。

视图不生成表写入，配置可写列或删除权限会导致构建失败。宿主应单独授权视图，并在视图里保留租户隔离所需的列。引擎不推断基础表的授权规则，也不使用单表修订号缓存视图结果。PostgreSQL 可用 `postgres.WithSchemas` 绑定来源，所选 schema 内同名表或视图会在构建时被拒绝。

## JSON 对象字段

默认情况下，JSON 和 PostgreSQL JSONB 列使用自省中的 `JSON` 标量，直接读取或替换整个值。写入变量可传对象、数组、字符串、数字和布尔值，例如 `update: {metadata: $payload}`。可空列写入 `null` 会清空该列，`isNull` 按数据库 NULL 过滤。

对只存对象或 SQL NULL 的列，在 `Resource.JSONKeys` 按物理列名和键名声明成员。以下片段中的 `gql` 是 `github.com/gql-go/graphql`。

```go
JSONKeys: map[string]map[string]engine.JSONKey{
    "specs": {
        "weight_grams": {Type: gql.Int, Aggregate: true},
        "material":     {Type: gql.String},
    },
},
```

自省公开 `material` 和 `weightGrams` 两个可空字段，支持排序和游标。过滤用 `where: {specs: {has: material, weightGrams: {gte: 100}}}`。缺键、JSON null、类型不匹配及超出 Int 范围的数字返回 null。`has` 只检查键是否存在。仅启用聚合的整数键生成求和字段。

配置后新增用 `specs: {material: "钛", weightGrams: 180}`，更新用 `mergeSpecs: {weightGrams: 165}`。非空补丁在数据库内合并，未提交的成员保持原值，显式传入成员 null 写入 JSON null。策略同时收到 `specs` 和物理路径，例如 `specs.weight_grams`。整列读取包含未登记的历史键，务必限制整列访问并在库中约束对象类型。公开字段重名、非标识符键和不支持的标量在构建时拒绝。

## 数组

PostgreSQL 自动识别一维 `text[]`、`varchar[]` 和 `integer[]`。MySQL 和 SQLite 的 JSON 列需在资源中指定元素类型。三库可共用以下配置。

```go
Arrays: map[string]engine.Array{
    "tags":      {Type: gql.String},
    "label_ids": {Type: gql.Int, Table: "labels"},
},
```

`tags` 的自省类型为 `[String!]`，列非空时外层也为非空。通过 `where: {tags: {overlaps: ["春", "夏"]}}` 查有交集的行。空列表无匹配，`isNull` 检查 SQL NULL。更新时省略字段保留原值，传 `[]` 清空，传 `null` 仅适用于可空列。列内数据应为同类型、无空元素的一维列表。JSON 存储需由宿主约束数据格式。

指定目标表后只公开目标集合名，例如 `labels { id name }`。新增和更新用 `labels: [9, 12]` 整体绑定现有主键，空列表解除全部关联。目标必须是另一个可查询集合，具备单列匹配类型主键。写入前按权限批量核对目标，读取同一目标只返回一次。数组没有普通外键的级联删除保证。需要数据库约束时使用中间表。

## 递归关系

表有一个可见、指向本表单列主键的外键时，`walk` 会出现在输出类型中。方向由 `Walk` 枚举限定，深度为 1 至 16。按主键排序，默认条数沿用实例设置，使用 `limit` 和 `offset` 分页。起点不在结果中，重复到达同一键只返回一条。不可见的中间节点会阻断该分支。

```graphql
query Tree($id: ID!, $depth: Int!) {
  categories(id: $id) {
    parents: walk(direction: parents, depth: $depth) { id parentId name }
    children: walk(direction: children, depth: $depth, limit: 20) {
      id
      products { countRows }
    }
  }
}
```

`walk` 在同一条 SQL 内使用递归公共表表达式筛选可见主键。聚合、关联和返回字段复用普通列表查询。多条指向自身的外键没有默认遍历方向，仍可用各自的普通关联查询。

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
| `onConflict: get` | 配合显式主键的单行 `insert`。已有同一主键时保留原值并按读取权限回读。没有可见记录时返回空列表，其他唯一约束冲突仍会报错 |
| `upsert` | 提供主键和创建输入，已有可更新记录时修改，否则尝试创建。需要创建和更新权限。唯一约束冲突会回滚 |
| `delete: true` | 删除匹配行，返回删除前的可见数据 |

例如 CMS 示例中的商品价格为必填字段，冲突处理仍需完整的新增输入。

```graphql
mutation { products(insert: {id: 1, name: "新茶", price: 20}, onConflict: get) { name } }
```

需要创建和读取权限。即使创建输入含有嵌套新增，遇到已有主键也不会留下新子项。仅支持该能力的方言会在自省里声明 `onConflict`。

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

## 按版本分段读取文件

通过可选包 `gitee.com/ichaly/gql2sql/extensions/files` 声明公开查询名与物理列。示例使用报告表，完整测试见 [TestFileChunks](../file_chunks_test.go)。

```go
parts := files.Chunks{
    Table: "reports", Name: "reportPart", Data: "body", Version: "rev",
    MIME: "kind", Size: "bytes_total",
}
cfg.Extensions = append(cfg.Extensions, parts.Register)
```

资源需支持按单列主键读取并公开这些列。版本必须随原件变化。大小记录原始字节数，范围为 1 至 2147483647。内联文本格式为 `data:<MIME>;base64,<标准 Base64>`。使用外部文本存储时，配置 `Read` 按已授权的存储键和版本读取指定字节范围，返回这一段的标准 Base64。保持存储键不可变，禁止用请求参数直接构造存储路径。

每段调用一次 `get` 策略，检查读取列、主键和版本过滤权限，执行包含租户、行约束、主键和版本的单条 SQL。版本失效或记录不可见返回空，权限拒绝返回错误。每段最多 768 KiB 原始数据。首段传 `offset: 0`，按返回的 `nextOffset` 继续，直到等于 `size`。中途失效时丢弃所有已读分段。参见 [CMS 示例](cms.md#按版本下载原件)。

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
