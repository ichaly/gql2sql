# 查询、写入与自省

第一次使用可以先运行[商品查询](../index.md)。查找参数时，从 [API 速查](reference.md)进入，或直接选择下面的主题。

| 任务 | 相关说明 |
| --- | --- |
| 读取数据 | [条件筛选](guide/read.md)、[排序与分页](#读取与分页)、[关联条件](#关联条件)、[全文检索](#全文检索) |
| 分析数据 | [分组](#聚合分组)、[日期统计](#日历统计)、[窗口计算](#窗口计算字段) |
| 修改记录 | [写入参数](#写入)、[关联写入](#关联写入)、[不回读结果](#写入后不回读) |
| 集成客户端 | [字段校验](#字段校验)、[持久化查询](#自动持久化查询)、[导出自省](#导出自省文件) |

## 查询示例

建表后重新构建引擎，GraphiQL 的 Docs 会列出本次 schema 的资源、输入、运算符、枚举、返回类型和参数说明。根字段及列名使用 camelCase，类型使用 PascalCase，保留单复数。使用标准 GraphQL 变量、别名、片段和条件指令。

Go 宿主执行查询和突变用 `Engine.Execute`，接收订阅用 `Engine.Subscribe`。已有外部事务时才用 `ExecuteOn`，由调用方决定提交和回滚。需要启动前检查订阅根参数时，用 [`PrepareSubscription`](extensions.md) 检查后在同一份计划上调用 `Start`。

支持列表或统计的表会在查询根的 `description` 提供可复制的[查询示例](spec/20-introspection.md#查询示例)。例如登记分类显示名后，商品查询可以同时读取分类名称。关联字段的说明也会给出从根开始的完整文档。公开名和页长以当前实例为准。示例不读取业务数据，执行时仍须符合权限和已登记文档等要求。

```graphql
query Catalog($after: ID, $before: ID) {
  products(limit: 20, after: $after, before: $before) {
    id
    cursor
    name
    category { name }
    tags(limit: 3, orderBy: {id: desc}) { name }
  }
  total: products { countRows }
}
```

一次同库查询中的多个根字段、关联、过滤、聚合和分页共同生成一条参数化数据 SQL。纯自省不查业务表。需汇总多列运算结果时可用 [aggregate 表达式](stats.md#多列聚合)，例如 `products { amount: aggregate(expr: {sum: {mul: [{column: price}, {column: stock}]}}) }`。可选的修订号回调、宿主 Loader 和远程网关有各自的 I/O。

## 字段校验

普通业务引擎的首条校验错误若为未知字段，先保留 GraphQL 自带的拼写建议。没有建议且输入至少三个字符时，若只匹配一个公开字段的部分名称，会在错误中提示该名称。没有唯一建议时（包括查询根已有拼写建议但部分名称匹配多个公开字段），`errors[0].extensions.availableFields` 按名称列出至多 24 个公开字段，`remaining` 表示未列出的数量。这些提示不改变文档有效性，也不为客户端自动改名。启用管理控制台的引擎不附加这些提示。

如果首条参数校验错误包含未知的输入字段，普通业务引擎会为出错的字面量对象提供同样的 `availableFields` 与 `remaining`。候选来自该位置的输入类型。例如 `products(id: 1, update: {stok: 3})` 按 ProductsPatch 提示，嵌套的 patch 仍按对应补丁类型提示。候选只说明 schema 能识别哪些字段，不代表当前账号获准写入。变量值的错误沿用标准校验，客户端可通过自省查询变量声明类型的 inputFields。

重复提交同一份文档且唯一的校验错误是未知输出字段时，引擎会复用该错误的拼写建议。每个 schema 最多记住 64 份文档的此类诊断，与有效文档和 SQL 结果分开保存。诊断只使用发布的 schema，不推断调用者的读取权限。建议不会触发额外查询，也不会自动执行修订文档。修正字段后，新的请求仍须通过文档登记、校验与权限检查。

普通业务引擎校验 `where` 字面量时，如果把形如 `{max:id}` 的聚合表达式放到只接受标量的比较符中，首条错误的 `extensions.hint` 会建议先查值，再把结果传给比较符。例如先查 `users(orderBy:{id:desc},limit:1){id}`，有结果时再将首项的 `id` 传入 `gte`。原错误和位置保留，校验失败不会执行 SQL。

普通字符串内，`"😀"` 和 `"\uD83D\uDE00"` 匹配同一值。未配对的 UTF-16 代理项在 SQL 前拒绝。块字符串中的反斜线按 GraphQL 块字符串规则处理。登记文档和持久化查询摘要始终核对客户端提交的原文，改写转义也会改变摘要。

## 按条件显示字段

宿主可用 `Resource.Conditional` 指定允许逐行判断的物理标量列或已注册的计算字段名。计算字段保留自身的必填参数，启用条件时 `where` 为保留参数。例如为 offers 登记 `id` 和 `unit_price`。这些字段的输出类型变为可空，字段参数 `where` 使用本表已有筛选类型。条件不成立时保留行和字段键，值为 null。省略参数读取原值。列权限和筛选权限始终生效。该能力只控制显示，不能代替授权。

```graphql
query Show($test: OffersWhere!) {
  offers(orderBy: {id: asc}) {
    id
    low: unitPrice(where: $test)
    high: unitPrice(where: {not: {unitPrice: {lt: 15}}})
  }
}
```

传入 `{"test":{"unitPrice":{"lt":15}}}` 分别显示低价与其他报价。使用 `not` 时遵循 SQL 的空值语义。字段条件必须非空，只用于非聚合行。排序和游标始终使用授权后的原始键，字段条件不满足分区范围要求。

单值关联上的 `where` 仅筛选目标。例如 `products { id category(where: {name: {eq: "饮品"}}) { id } }` 保留每个商品，分类不匹配或不可见时返回 null。需要筛掉商品时，把关联条件放在 `products(where: {category: {name: {eq: "饮品"}}})`。目标启用全文搜索时也可在关联上传入 `search`。

## MySQL 布尔列迁移

MySQL 将 BOOL、BOOLEAN 和有符号 TINYINT(1) 报告为同一种列。目录统一映射为 GraphQL Boolean，普通 TINYINT 和无符号 TINYINT(1) 仍是 Int。需要数字语义的列应使用普通 TINYINT。升级时重新采集目录快照，核对已保存请求中的布尔变量和数值聚合。映射复用原有元数据查询，不增加请求 SQL。

## 读取与分页

变量按自省声明的输入类型传值。[ID 变量](spec/18-variable.md#id-与整组条件)使用字符串或整数，长编号建议用字符串。布尔值和小数不能代替 ID。标准 `Float` 接收有限的 JSON 数字（含整数）。例如价格阈值用 `{"min": 50.5}`，字符串 `"50.5"` 和布尔值会在执行 SQL 前被拒绝。规则也适用于输入对象和列表内的浮点字段。自定义 `DatabaseNumber` 仍支持精确十进制字符串。

| 写法 | 含义 |
|---|---|
| `products(id: "1") { name }` | 按主键返回至多一行的列表，不存在或不可见时返回 []。id 不与列表参数混用 |
| `products(where: {id: {in: [1, 2]}}) { id }` | 批量读取匹配的可见行 |
| `products(where: {price: {gte: 5, lte: 80}}) { id }` | 两个边界均包含在内 |
| `products(where: {category: {name: {eq: "文具"}}}) { id }` | 至少存在一条符合条件且可见的关联记录 |
| `products(orderBy: [{price: desc}, {name: asc}], limit: 20, offset: 40) { id }` | 按列表顺序排序，未指定的主键追加为稳定排序键 |
| `products(orderBy: {category: {name: asc}}) { id }` | 按单值关联的列排序。目标行不可见时保留父行，排序值为空。禁止按集合排序 |
| `products(after: "50", limit: 20) { id }` | 从上一页最后一个主键之后取数，要求主键升序、零 offset、无分组 |

普通查询每页默认 50 条。宿主用 `Config.MaxLimit` 设置页长上限（1 至 200，默认 200），用 `Config.DefaultLimit` 设置默认页长（至少 1，不能超过上限）。未设置默认页长时取 50 和上限中的较小值。自省中 `limit` 的默认值与说明反映实例配置。

例如设置 `MaxLimit: 20` 后，请求 `limit: 50` 最多返回 20 条，下一页应从第 20 条的游标续读。字面量与变量仍须在 0 至 200 之间。0 返回空列表。上限在 SQL 分页时生效，限制每个根列表、每个父对象的关联列表和分组结果。聚合仍计算全部匹配行。订阅使用同一规则。写入回读的根列表保留所有受影响行。

比较操作按列类型生成，可通过 `__type` 查看。文字子串使用 `contains`，SQL 通配符模式使用 `like`，空值判断使用 `isNull`。同一列可以写成 `id: {or: [{eq: 1}, {gte: 100}]}`。同一对象中的条件同时生效，`and`、`or` 与 `not` 可嵌套。租户及行权限与客户端条件一起进入 SQL。

单主键表的根列表、关联列表和有维度的分组统计支持加密游标。例如查询 `products(orderBy: {price: desc}, limit: 20) { id price cursor }`，下一页传末行的 `cursor` 给 `after`，上一页传首行的 `cursor` 给 `before`，保留排序、筛选和授权范围。两者互斥，均不包含边界行。上一页取边界之前最近的 limit 条，返回顺序与原列表一致。主键升序时两者也接受原始主键。整数主键使用十进制，可带正负号。空串、小数、科学计数法及超出 64 位整数表示范围的输入在执行 SQL 前拒绝。文本主键保留原文。快照订阅可使用 before，连续读取模式 follow 仅向后推进。最多 12 个可读排序键，含自动追加的主键。可按单值关联列续读，例如 `orderBy: {category: {name: ascNullsLast}}`。隐藏的关联目标按空值处理，游标绑定关联行授权范围。不能与非零 offset 混用。原始主键续读保留前缀 `g2.` 给加密游标。

分组示例为 `products(orderBy: {sumStock: descNullsLast}, limit: 10) { categoryId sumStock cursor }`。同值时引擎追加分组键以保证顺序稳定。分组只接受加密游标，续页须保留维度、时间粒度和时区。按 `aggregate` 排序时只选择一个公式，翻页可换响应别名，须保持公式、常量和关联授权一致。无维度的总计、分组递归、分组连续订阅与明细去重不能使用游标。数据发生变化时，跨页结果可能随之改变。

根列表和嵌套列表各有自己的 `after` 与 `before`。例如读取 `authors(limit: 5) { id cursor articles(limit: 10) { id cursor } }`，用外层末行的游标翻作者页，用内层末行的游标翻文章页。单个关联字段的游标对所有父行应用同一个排序位置，每个父行单独限制页长。要继续某一位作者的文章，按该作者主键限定外层，见[查看引用](cms.md#查看引用)。不同关联字段之间、关联和根列表之间不可互换令牌。单值关系和写入结果不能生成续页令牌。

关联筛选会影响哪些记录能进入列表。游标因此绑定筛选路径上的目标表授权和多对多中间表授权。多对多子列表的游标也绑定该中间表授权。仅用于展示的子列表不会改变父列表游标。上述授权发生变化时，从第一页重新查询。升级前签发的关联筛选和多对多子列表游标也需重新获取。

默认每个引擎实例生成独立密钥。需要跨副本或重启续读时，为同一部署的实例提供相同的 `Config.CursorKey`，使用 `crypto/rand` 生成并安全保存 64 字节的专用密钥。不要跨数据库或应用共用。轮换密钥、切换授权范围或从旧签名格式升级后需重新分页。[Tink AES-SIV](https://developers.google.com/tink/deterministic-aead) 使用确定性认证加密，相同范围内相同位置生成相同令牌，可观察到相等关系，快照订阅不会因为重新编码而重复推送。

订阅列表默认返回窗口快照。追加型数据可用 `follow: true` 从上一批末行向后读取，每轮最多一页。详情见[游标续读](spec/16-subscription.md#l02)。

`SortDirection` 的 `asc` 和 `desc` 使用数据库默认空值位置。需要跨库一致时，指定 `ascNullsFirst`、`ascNullsLast`、`descNullsFirst` 或 `descNullsLast`。例如 `orderBy: {weightGrams: descNullsLast}` 按重量从大到小，缺少重量的商品放在末尾。翻页时保留原方向和空值位置。

文本列用 `contains`、`startsWith`、`endsWith` 匹配字面子串、前缀和后缀。`%`、`_`、`!` 直接作为普通字符传入。需要通配符时用 `like`。默认比较沿用数据库 LIKE 和排序规则。对应的 `iContains`、`iStartsWith`、`iEndsWith`、`iLike` 在两端调用数据库 LOWER，SQLite 默认只转换 ASCII。

例如，查找名称以 `tea_` 开头且不以 `%` 结尾的商品。下划线和百分号都按原字符匹配。

```graphql
query LiteralPrefix {
  products(where: {name: {iStartsWith: "tea_", not: {endsWith: "%"}}}) { id name }
}
```

`regex` 区分大小写，`iRegex` 忽略大小写。PostgreSQL 和 MySQL 使用各自的正则语法。用 `where: {name: {not: {iLike: "test%"}}}` 排除匹配项。

文本比较变量的类型取决于当前列的自省。PostgreSQL 使用 `SimilarTextComparison`，MySQL 和启用正则的 SQLite 使用 `RegexTextComparison`，普通 SQLite 使用 `TextComparison`。在支持正则的实例上，原先直接声明 `$filter: TextComparison` 的客户端须按自省更新变量类型。整表 `where` 变量及内联条件不受影响。见[跨数据库组合](gateway.md#组合不同数据库)。

SQLite 默认不公开正则。需要时导入 `gitee.com/ichaly/gql2sql/dialect/sqlite/extended`，用 `sql.Open(extended.Driver, dsn)` 创建连接池，构建引擎时传入 `extended.Dialect{}`。这一组合使用 go-sqlite3 的连接钩子，要求 CGO。语法同 Go regexp，每个连接缓存最近 8 个模式，编译输入最多 4096 字节，忽略大小写时包含自动添加的 `(?i)`。列值为 NULL 时匹配结果为 NULL。正则逐行计算，大表先用索引条件缩小范围。

```graphql
query Match($pattern: String!) {
  products(where: {name: {iRegex: $pattern}}) { id }
}
```

变量示例为 `{"pattern":"^product 3"}`。

## 列间比较

例如报价表 `offers` 的 `vendor` 关联指向供应商。一条查询可以同时筛选价格小于本行编号的报价，以及价格低于供应商底价的报价。

```graphql
query CompareOffers($field: OffersNumericOperand!) {
  local: offers(where: {compare: {price: {lt: $field}}}) { id }
  belowFloor: offers(where: {compare: {price: {via: {vendor: {lt: floorPrice}}}}}) { id }
}
```

变量为 `{"field":"id"}`。在自省中展开 `OffersWhere.compare` 选择左列，再选择比较运算符和右列枚举。使用 `via` 可从一条可见的单值关联读取右列。字段使用公开名。每个 `compare` 只比较一对列，多项用 `and`、`or`、`not` 组合。查询、条件更新、删除和订阅共用此输入。

数字列可跨数字类型比较，其他列按文本、布尔、日期时间、时间、UUID 和货币分组。布尔只支持 `eq`、`neq`，其余组另有 `lt`、`lte`、`gt`、`gte`。数组、JSON 成员、外部转换输入和多值关联不参与。任一侧为空、关联缺失或目标被行条件过滤时比较为 SQL 未知，取反也不会匹配。权限不足会拒绝整条请求。

## 关联条件

同一关联组用一次 `EXISTS` 匹配一条可见记录。要允许不同的关联记录分别满足条件，将它们写成独立的组。例如在 CMS 示例中查找同时带两个标签的商品：

```graphql
query TaggedProducts {
  products(where: {and: [
    {tags: {name: {eq: "手作"}}}
    {tags: {name: {eq: "精选"}}}
  ]}) { id name }
}
```

`not: {tags: {name: {eq: "手作"}}}` 表示没有可见的「手作」标签，也包含无标签的商品。引擎的 `Table.FilterLinks()` 列出可筛选的关联，`Table.CanFilter(ctx, name)` 按公开名检查单个字段或单段关联的列表筛选权限。CMS 通过 `cms { name filterRelations { name target } fields { name operators } }` 获取可选路径。完整查询仍检查字段组合、行范围、分区和中间表权限。

## 分区读取约束

普通模式下，`Resource.PartitionKey` 留空时不限制读取范围。填写公开列的数据库原名可要求查询限定该列。设为 `gql2sql.TemporalPartition` 时，构建阶段按 created_at、event_time、updated_at、timestamp、ingested_at 的顺序选取第一个公开的日期或时间戳列，忽略列名大小写。找不到时构建失败。自省中 `where` 的说明给出实际 GraphQL 字段名。

等值、非空 `in` 或同时具有上下界的范围有效。每个 `or` 分支都要满足约束，`limit`、排序和单边范围不能替代分区条件。按分区主键读取、关联键等值限定或策略已限定该列时无需重复传入。策略设置 `Grant.AllowUnboundedRead` 仅豁免分区检查，租户和行权限继续生效。

## 复合主键查询

启用 `Discovery.CompositeReads` 后，自省会为所有键列均可见且类型受支持的复合主键生成输入对象。每个成员必填，名称和类型沿用该列的 GraphQL 定义。查询和快照订阅仍返回列表。单列主键继续使用 `ID`。

```graphql
query Variant($key: ProductVariantsPrimaryKey!) {
  productVariants(id: $key) { variantName sku }
}
```

例如传入 `{"key":{"productId":1,"variantId":2}}`。按完整键定位执行 `get` 授权，所有键列都列入过滤权限检查。找不到或超出行范围时返回空列表。只知道部分键值时使用 `where` 查询列表。不能把 `id` 和列表参数混用。

## 按输入列表排序 {#按主键列表排序}

有主键的列表资源在 `orderBy` 中为可排序的标量列提供公开名加 `List` 的字段。以下示例按 3、2、1、5 的顺序读取有权限的记录。

```graphql
query PinnedVisits {
  visits(orderBy: {idList: [3, 2, 1, 5]}, where: {id: {in: [3, 2, 1, 5]}, createdAt: {lt: "2026-01-01"}}) {
    id
  }
}
```

也可以按业务状态排序，例如 `articles(orderBy: [{statusList: ["review", "draft", "published"]}, {id: desc}])` 先返回待审核的文章，同一状态按编号倒序。每次排序只能指定一个列表，传入 1 至 200 项。重复值按首次出现的位置排序。只传排序时，未列出的记录排在后面，再按后续排序项和主键决定顺序。只需要列表中的记录时同时传 `in`。更改列表列名或值的顺序后须重新分页，不可用在分组聚合中。

## 聚合分组

同时选择指标和普通列时，按实际选中的普通列分组。同一列的多个别名只占一个分组键，片段和条件指令先求值。选择关联时还按关联所需的本表键分组，即使查询没有返回这个键。只选指标时汇总所有可见记录。排序字段本身不会增加分组键。

例如，传入变量 `{"end":"2026-01-01"}`，按团队统计截止时间前的访问次数。

```graphql
query TeamVisits($end: String!) {
  visits(where: {createdAt: {lt: $end}}, orderBy: {countRows: desc}) {
    teamId
    countRows
  }
}
```

分组范围由资源的 `Groups` 限定，可自省查看 `distinct` 参数对应的枚举。显式提供 `distinct` 时固定分组键，可以按不输出的列分组，额外选择未分组的普通列会报错。没有聚合时 `distinct` 仍表示每组取一条记录。服务端以 `stats` 检查分组，分组键进入 `Access.Measures`。只有计数权限不能按列分组。

### 日期极值

启用 `stats` 并把日期或时间戳列加入 `Groups` 后，可以用 `accounts { minCreatedAt maxCreatedAt }` 查询当前授权范围内的最早和最晚时间。没有非空值时返回 `null`。如需按最新数据计算最近两天，先读 `maxCreatedAt`，再按业务时区减两天，将结果传给 `where.createdAt.gte`。空集无需发起第二次查询。

### 方差与标准差

```graphql
query PriceVariation {
  products(orderBy: { varPopPrice: desc }) {
    categoryId
    varPopPrice
    varSampPrice
    stddevPopPrice
    stddevSampPrice
  }
}
```

按分类比较价格的离散程度。总体方差按非空数 n 计算，样本方差按 n − 1 计算，标准差取相应方差的平方根。无非空输入时四项都返回 null，只有一个非空值时总体指标为 0，样本指标为 null。省略分组字段可统计整个结果集。

启用 `stats` 后，`Sums` 中的列可选择这些指标或按指标排序。PostgreSQL 和 MySQL 使用内置聚合函数。SQLite 需使用上文的 `extended.Driver` 和 `extended.Dialect{}`，普通 SQLite 的自省中没有这些字段。SQLite 扩展用双精度浮点数单遍计算，极大整数和高精度小数会受舍入影响。

### 去重聚合

`countRows` 统计可见行数，`countCategoryId` 统计分类非空的行数，`countDistinctCategoryId` 统计出现过的不同分类数。比如分类为 7、7、8、null 时，三项依次为 4、3、2。没有非空值时去重计数为 0。文本是否相同由数据库的比较规则决定。

```graphql
query DistinctPrices {
  products {
    countRows
    countCategoryId
    countDistinctCategoryId
    sumDistinctPrice
    avgDistinctPrice
  }
}
```

启用 `stats` 后，可分组的标量列在行类型和排序输入中提供去重计数，同时允许求和的列还提供去重求和和去重平均值。价格为 1、1、4、null 时，`sumDistinctPrice` 是 5，`avgDistinctPrice` 是 2.5。去重作用在每项指标的输入值上。空集或全空时，求和与平均值均返回 null。选择或排序时都按指标列检查权限。该指标不自动增加分组键。例如按团队统计不同访客数，选择 `teamId` 和 `countDistinctVisitorId`，按 `countDistinctVisitorId: desc` 排名。

### 日历统计

在允许聚合与分组的时间列上使用 `bucket`，例如 [评论时间序列](cms.md#评论时间序列)。日期支持日、周、月、季度和年，时间戳还支持分钟和小时。见[日历分组](spec/08-aggregate.md#日历分组)，排序、分页和投影共用同一时间粒度。仍需对原时间列设置[范围条件](#分析模式)以满足分区策略。

## 查询结果列

在单个引擎的查询操作上使用 `@columns`，可以在收到数据时知道每列的含义。下面的两个根字段分别读取文章和商品，示例使用 [CMS](cms.md) 的公开名称。

```graphql
query Indicators @columns {
  posts: articles(limit: 5) { id title }
  inventory: products { value: sumStock }
}
```

`data` 保持原样。成功时 `extensions.columns` 额外返回列说明，按响应路径排序。Go 调用方可从 `result.Extensions["columns"]` 取得 `[]gql2sql.ResultColumn`。

| 属性 | 含义 |
|---|---|
| root、name、path | 示例聚合列依次为 inventory、value、inventory.value。关联路径用点分隔，不含数组下标 |
| role | 主键 key、外键 reference、数值或聚合 measure、日期时间 time、其他普通列 text |
| type | 可确定时返回源列的目录类型。聚合结果的 GraphQL 类型以自省为准 |
| aggregate | 聚合名称，如 count、sum、countDistinct。自定义聚合表达式统一标为 expression |

列说明来自实际选择的表字段。空列表仍有列说明。片段重复选择同一列时相同描述只保留一次。`@skip` 和 `@include` 排除的字段、内部排序键、加载器依赖和游标不产生列说明。多态分支对同一路径有不同描述时会分别返回。该功能不为任意自定义根解析器推断列含义。省略指令或执行失败时不返回列说明。

指令通过自省发布，位置限定为 QUERY。组合网关不会合并下游的结果扩展，因此在组合 schema 中不发布该指令。使用持久化文档时须登记带指令的查询。

### 分页提示

Go 宿主可在调用 `Execute` 或 `ExecuteOn` 时登记 [WithQueryObserver](../page_info.go)。只在查询成功后同步回调。该信号不改变 GraphQL 返回类型，不增加统计 SQL，也不出现在客户端响应中。并发复用上下文时，回调需要能安全并发执行。

```go
var full []string
ctx = gql2sql.WithQueryObserver(ctx, gql2sql.QueryObserver{Page: func(page gql2sql.PageInfo) {
    if page.MayBeTruncated() {
        full = append(full, page.Path)
    }
}})
result := api.Execute(ctx, `{ list: products(limit: 3) { id } }`, "", nil)
```

当返回恰好三条记录时，`full` 包含 `list`。这只表示达到了页长，不能据此断定还有下一条。嵌套路径保留别名，例如 `authors.posts`。其中 `Rows` 取单个父记录下的最大行数。空的父列表下没有子行。不要用这项汇总推断某一个父记录能否继续翻页。

- `Limit` 反映实例上限裁剪后的有效页长。`NoLimit` 区分无限制与显式请求零条。纯聚合通常只有一行，不按源行数判断。分组聚合按返回的组数判断。
- 按主键定位、单值关系、零页长和无限制读取不会提示可能截断。显式同时指定排序与页长时视为取前 N 名。若服务端将 N 调低，仍按实际页长判断。仅指定排序并使用默认页长时也会提示。
- 跳过的字段不产生分页提示。校验失败、权限拒绝、执行错误、突变及订阅不回调。

### 名称提示

查询返回编号时，Go 宿主可通过同一个 `QueryObserver` 的 `MissingName` 回调取得补选建议。引擎只使用显式登记的显示列。使用 CMS 示例包时，集合的 `Display` 已经登记该列。独立宿主可在构建前添加扩展。

```go
cfg.Extensions = append(cfg.Extensions, func(s *gql2sql.Schema) error {
    _, err := s.Display("people", "full_name")
    return err
})
```

例如 `tasks.owner_id` 关联 `people.id`，自省中关联字段为 `owner`。

```go
var hints []gql2sql.NameHint
ctx = gql2sql.WithQueryObserver(ctx, gql2sql.QueryObserver{
    MissingName: func(h gql2sql.NameHint) { hints = append(hints, h) },
})
result := api.Execute(ctx, `{ jobs: tasks { ownerId } }`, "", nil)
```

有可见任务且允许读取关联和名称时，提示的 `Path` 为 `jobs`，`Key` 为 `ownerId`，`Table` 为 `people`，`Relationship` 为 `owner`，`Name` 为 `fullName`。由此可以写出 `{ jobs: tasks { ownerId owner { fullName } } }`。只选择人员本身的主键时，`Relationship` 为空，直接在同层补选 `fullName`。

提示只含公开字段名和响应路径。引擎不自动增加投影、不读取缺少的名称，也不会根据编号查询记录是否存在。补选建议会检查策略，实际请求仍由引擎完整验权。以下情况不会给出对应提示。

- 没有返回行、没有选择键列、按自身显示列过滤，或已选中该名称。字段别名、片段和条件指令按实际投影处理。
- 同一关系已选名称、通过已命名父级的反向关联读取子行，或另一非空根列表同时提供目标键和名称。后一项只检查投影，不能保证覆盖每个编号。
- 显示列未登记、关系或显示列的访问被拒绝。未登记的表仍能通过外键得到已登记目标表的提示。

## 分析模式

需要返回全部可见行的报表实例可以设置 `Config.Analytics: true`，不能同时设置非零的 `DefaultLimit` 或 `MaxLimit`。这个配置作用于实例内的根列表、关联列表和分组，查询和订阅共用。自省中的 `limit` 无默认值，省略时不截断结果，显式指定仍限 0 至 200。按位置续读的 `follow` 订阅必须指定正页长。大量行会增加数据库和客户端的内存用量，优先用分组、聚合或游标缩小结果。

`Resource.PartitionKey` 留空时自动选择上文列出的第一个公开时间列。没有候选列时不推断。可显式指定分区列，也可为无需时间限定的维度表设置 `gql2sql.NoPartition`。分析模式允许单边范围，每个或分支都要能约束分区列。以下示例在 visits 的 created_at 上设置截止时间。

```graphql
query VisitReport($end: String!) {
  visits(where: {createdAt: {lt: $end}}, distinct: [teamId]) {
    teamId
    countRows
  }
}
```

仅自动推断时间列的资源提供 `unrestricted` 参数。传 true 会将请求标记为 `Access.Unrestricted`，宿主须独立检查身份和权限并返回 `Grant.AllowUnboundedRead`，否则拒绝。不能直接将客户端标记当作授权。关联目标单独鉴权，租户和行条件始终保留。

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

无参数计算字段可通过 `cmsmeta.Collection.Fields` 按公开名登记中英文标签。工作台只在相关字段有读取权限时列出。见[商品规格](cms.md#商品规格)。

### 窗口计算字段

开启 `Config.Analytics` 后，允许查询且公开了可排序主键的表会增加 `window` 字段。若已有同名字段，请先在资源中改公开名。客户端从自省选择列和方向，每个排序项指定一列。列表顺序决定先后，同一窗口可以同时读排名、相邻行和移动统计。

```graphql
query Trend {
  readings(limit: 20, orderBy: {id: asc}) {
    id
    window(partitionBy: [sensor], orderBy: [{stamp: asc}, {reading: desc}]) {
      rank
      previous { reading }
      avgReading(rows: 3)
    }
  }
}
```

`partitionBy` 省略时使用全部可见行。`rows` 为含当前行的正整数，省略时从分区首行累计。窗口先于分页执行，支持查询和订阅。分组、去重和突变回读不接受此明细窗口。策略检查使用的排序列、分区列、来源列、补序主键与统计权限。相邻行缺失时，所选列均返回 null。

固定的业务指标或需要指定帧边界的窗口在 `Resource.Computed` 中登记。传感器示例公开 `id`、`sensor`、`reading` 和 `stamp`。把 `reading` 加入资源的 `Sums`，并把 `sensor` 和 `stamp` 加入 `Groups`。

```go
Computed: map[string]engine.Computed{
    "readingRank": {
        Column: "reading", Description: "分组排名",
        Window: &engine.Window{Function: "rank", PartitionBy: []string{"sensor"}, OrderBy: []engine.WindowOrder{{Column: "reading", Descending: true}}},
    },
    "movingAvg": {
        Column: "reading", Description: "最近三条均值",
        Window: &engine.Window{Function: "avg", PartitionBy: []string{"sensor"}, OrderBy: []engine.WindowOrder{{Column: "stamp"}},
            Frame: &engine.WindowFrame{Start: new(-2), End: new(0)}},
    },
},
```

```graphql
query RankReadings { readings(orderBy: {id: asc}, limit: 20) { id reading position: readingRank movingAvg } }
```

`PartitionBy` 接受物理列名列表，例如 `[]string{"site", "sensor"}` 表示每个站点下的每台传感器分别计算。留空时所有可见行共用一个窗口。`OrderBy` 按列表顺序比较各列，空值默认排在最后，设置 `NullsFirst` 可提前。未指定时按源列升序。每项使用物理列名，分组后的窗口也可直接指定自身来源指标。排名和数值范围窗口保留并列，逐行窗口追加主键升序消除同值歧义。外层 `orderBy` 只决定结果显示顺序。

| Function | 含义 |
|---|---|
| `rowNumber`、`rank`、`denseRank` | 逐行编号、并列跳号排名、并列连续排名，从 1 开始 |
| `previous`、`next`、`first`、`last` | 前一行、后一行、分区首行、分区末行的源列值，相邻行不存在时为空 |
| `sum`、`avg`、`min`、`max`、`count` | 忽略空值。省略 `Frame` 时从分区起点累计到当前行。`count` 统计非空值 |

#### 窗口边界

聚合、`first` 和 `last` 可指定 `Window.Frame`。省略时首末值覆盖整个分区。显式指定时，`Start` 和 `End` 分别控制两端，包含边界。负值表示排序在前，正值表示排序在后，`new(0)` 是当前行，留空表示这一侧延伸到分区边界。两端均留空的 `&engine.WindowFrame{}` 统计整个分区。偏移绝对值最多 2,147,483,647，起点不能晚于终点。

| 需求 | `engine.WindowFrame` 配置 |
|---|---|
| 最近三行，含当前行 | `{Start: new(-2), End: new(0)}` |
| 当前行之后的所有行 | `{Start: new(1)}` |
| 排序值相同的所有行 | `{Range: true, Start: new(0), End: new(0)}` |
| 排序值前后各 5 个单位 | `{Range: true, Start: new(-5), End: new(5)}` |

`Range` 按排序值计算。非零偏移要求按非空数值列排序，降序时排在前面的是更大的值。按范围取首末值时，源列必须就是排序列，以免同值记录的先后改变结果。日期间隔和多列范围不开放。旧配置 `Rows: n` 已移除，正数改为 `Frame: &engine.WindowFrame{Start: new(1-n), End: new(0)}`，原来为零时省略 `Frame`。

窗口在行权限和 `where` 生效后、`offset` 和 `limit` 之前执行。分页上限不会限制窗口需要排序的数据量。分区、排序、源列和参与稳定排序的主键都须可读。窗口汇总还要求资源开放统计，并检查 `Access.Measures`。除计数外，汇总列须在 `Sums` 内。相邻值及首末值沿用源列类型，编号、排名和汇总遵循数值输出配置。窗口不能与明细去重或写入回读搭配。使用 `after` 或 `before` 时，数据库先计算全部可见行或分组上的窗口，再应用游标条件。上一页仍沿用窗口定义的方向。若排序以各窗口共有的分区键开头，引擎可提前排除整段分区，仍保留计算当前边界所需的行。含全局窗口时，即使只取几条，也可能需要计算整个结果集。

### 分组后排名与累计

将上例 `Computed` 增加下面两项。`Column` 引用自省中已有的汇总字段 `sumReading`。每个传感器同一时段的多条记录先合计，再按时段总值排名、按时间累计。

```go
"periodRank": {
    Column: "sumReading", Description: "各传感器按时段总量排名",
    Window: &engine.Window{Function: "rank", PartitionBy: []string{"sensor"}, OrderBy: []engine.WindowOrder{{Column: "sumReading", Descending: true}}},
},
"cumulative": {
    Column: "sumReading", Description: "各传感器按时段累计",
    Window: &engine.Window{Function: "sum", PartitionBy: []string{"sensor"}, OrderBy: []engine.WindowOrder{{Column: "stamp"}}},
},
```

```graphql
query PeriodReadings {
  readings(orderBy: [{sensor: asc}, {stamp: asc}]) {
    sensor stamp sumReading periodRank cumulative
  }
}
```

只选择窗口字段和维度也会触发分组，无需重复投影汇总值。每个窗口的分区列和显式排序列都必须是本次分组键。分组键可由所选维度推断，也可用 `distinct` 固定。非排名函数以分组键稳定排序。分组窗口沿用统计授权和底层指标授权，不能与明细窗口混选。开启 `Refresh` 后同一查询可作为快照订阅。

## PostgreSQL 表返回函数

内置的签名发现支持 PostgreSQL。其他宿主可用已有的 `catalog.TableFunctions` 在方言中登记已审核的只读函数，提供精确的参数类型、结果列和绑定占位符。见[MySQL 和 SQLite 的 JSON 函数示例](../tests/graphjin/data_function_test.go)。示例显式提供各自的数据库函数，未启用任意函数发现。函数名和输出定义来自可信宿主，客户端只能传入自省中声明的参数。

在返回表的 `Resource.Functions` 中按公开根字段名登记 `TableFunction`。函数与表须同 schema，要求当前连接可执行、按调用者权限运行、稳定或不可变，允许返回登记表的单行或行集合。构建时核对准确签名。只登记经宿主审核、按原表语义返回真实行的函数。外层行权限不能防止函数内部读取或泄露其他数据。

`Args` 按位置声明必填参数。GraphQL 的 ID、Int、Float、Boolean、String 和输入对象分别绑定 PostgreSQL 的 bigint、int4、float8、bool、text 和 jsonb。用 `Filters` 显式列出函数内部筛选所用的公开列，无筛选列时传空切片。策略通过 `Access.Function` 和 `Access.Filters` 检查函数和依赖列，沿用列表、计数或统计权限。

[示例函数](spec/09-function.md#x03)返回列表，支持筛选、关联、聚合、分页和订阅。游标绑定函数名及参数。函数可能读取其他表，因此绕过单表结果缓存。修改函数后重新构建引擎。

### 单行函数

例如把 `sale_by_id(bigint) RETURNS sales` 登记为 `saleById`，指定 `saleId` 的输入类型为 ID，依赖列为 `id`。返回类型仍为列表。未命中、返回 SQL NULL 或行不可见时得到空列表，计数为零。

```graphql
query SaleLookup($key: ID!) {
  saleById(saleId: $key) { id amount }
  saleRecord(saleId: $key) { id total }
  total: saleById(saleId: $key) { countRows }
}
```

上例还登记了 `sale_record(bigint, OUT id bigint, OUT tenant_id text, OUT total int)`。PostgreSQL 将多个输出参数记录为 `record`，引擎从目录读取列名和类型。只公开 `id`、`total`，保留 `tenant_id` 用于行权限。没有输出列定义的 `RETURNS record` 在构建时拒绝。

### 独立结果列

函数返回 `RETURNS TABLE` 或命名复合类型的单行或集合时，在 `TableFunction.Fields` 列出可见的数据库列。结果类型单独生成，不继承原表关联。租户列必须随结果返回，不能公开。策略仍按原资源和函数名授权，须检查结果字段和底层依赖。若需要游标，宿主用 `Key` 指定结果中唯一且非空的列并保证这一约束。

例如在 sales 资源上登记 [sales_report(bigint,text)](../table_function_test.go)，公开名为 salesReport，参数依次为 maxId 和 tag，结果公开 id、tag_name 和 total。传入变量 `{"tag":"test"}`。

```graphql
query Report($tag: String!) {
  salesReport(maxId: 3, tag: $tag, where: {total: {gte: 20}}, orderBy: {id: desc}) {
    id tagName total
  }
}
```

### 函数结果中的 JSON 成员

独立结果列沿用资源的 JSON 成员定义。例如 `sale_payload()` 返回 `id`、`tenant_id` 和 `payload jsonb`，其中 `payload.net_total` 是金额的两倍。宿主用 `TableFunction.Fields` 公开 `id` 和 `payload`，用 `TableFunction.JSONKeys` 登记 `payload` 下的 `net_total`，指定 `Type: gql.Int` 和 `Aggregate: true`。返回原表行的函数直接继承资源的定义。

```graphql
query SalePayload {
  rows: salePayload(where: {payload: {netTotal: {gte: 30}}}) { netTotal }
  totals: salePayload { sumNetTotal }
}
```

成员按公开名投影，筛选条件放在 JSON 列内。完整读取 `payload` 会同时检查所有已登记成员的读取权限。整列也可能包含未登记的键，只应公开适合完整读取的 JSON 数据。

### 单列结果

以无租户列的公开积分表 scores 为例，函数 `score_levels(integer) RETURNS TABLE(point_value integer)` 只返回一列。宿主登记为 scoreLevels，参数 minimum 用必填 Int，Fields 为 point_value，Filters 为 points。结果仍是对象列表，可按公开列筛选、排序、聚合。没有命名输出列的 `RETURNS SETOF integer` 无法注册。租户资源仍须返回租户列。

```graphql
query Levels($min: Int!) {
  scoreLevels(minimum: $min, where: {pointValue: {lte: 20}}, orderBy: {pointValue: desc}) {
    pointValue
  }
  totals: scoreLevels(minimum: $min) { sumPointValue countRows }
}
```

## WGS84 矩形与半径筛选

将 `Resource.Point` 设为数据库中一个 PostGIS `geometry(Point,4326)` 或 MySQL 8 `POINT SRID 4326` 列名后，`where.inside` 接受 west、south、east、north 四个必填浮点数。经度范围为 -180 至 180，纬度范围为 -90 至 90。西界必须小于东界，南界必须小于北界。跨日期变更线的区域应拆成两个矩形。边界点不命中。

[区域包含示例](spec/13-geo.md#g01)使用参数绑定和严格包含判断。物理列参与筛选授权，启用筛选不会公开原始坐标。PostGIS 可在该列创建 GiST 索引。PostgreSQL 自动发现会排除扩展拥有的表。

同一列也提供 `where: {near: {longitude: -122.4, latitude: 37.8, meters: 10000}}`，表示到中心点的椭球距离不超过 10 公里。半径必须非负，零表示中心点本身。PostGIS 使用 geography，若按半径频繁筛选，需创建匹配的表达式索引，例如 `CREATE INDEX locations_radius ON locations USING gist ((geom::geography))`。普通 geometry 索引用于矩形筛选。

MySQL 按经纬度严格比较四条边，用 `ST_Distance` 计算椭球距离。调用方始终按 longitude、latitude 传值，方言处理坐标轴顺序和中心点经度 -180。没有声明 SRID 的点列会在构建时被拒绝。当前表达式逐行计算，不能假设空间索引可用于这两个条件。

SQLite 使用 `extended.Driver` 和 `extended.Dialect{}`，将 `Resource.Point` 指向声明为 `GEOJSON_POINT` 的列。存储标准二维 GeoJSON 点，例如 `{"type":"Point","coordinates":[-122.4194,37.7749]}`，经度在前。只提供空间过滤，普通字段列表不公开原始点。空值、错误文档、非数值坐标和越界点在正向和否定条件中都不命中。矩形使用 SQLite JSON 提取坐标，距离使用 tidwall/geodesic 计算 WGS84 椭球距离，逐行计算。此实现不读取 SpatiaLite 二进制列。

## 多边形筛选

将 `Resource.Polygon` 设为多边形的物理列名。支持 PostGIS 的 `geometry(Polygon,4326)`、MySQL 8 的 `POLYGON SRID 4326` 和 SQLite 扩展的 `GEOJSON_POLYGON`。SQLite 使用 `extended.Driver` 和 `extended.Dialect{}`，按标准二维 GeoJSON Polygon 保存。配置只启用筛选，读取权限按物理列检查。未配置时不发布针对区域列的条件。

假设 zones 有一列 boundary。要找到包含某个坐标或与该坐标接壤的区域，可以查询

```graphql
query Zones($p: ZonesCoordinate!) {
  zones(where: {coversPoint: $p}) { id }
}
```

变量为 `{"p":{"longitude":1,"latitude":1}}`。结果遵循列表契约。仅含内部用 `containsPoint`，仅边界用 `touchesPoint`。孔的内部不属于区域，孔的边界属于区域边界。

```graphql
query Overlap($shape: ZonesPolygon!) {
  zones(where: {overlapsPolygon: $shape}) { id }
}
```

```json
{"shape":{"rings":[[
  {"longitude":0,"latitude":0},
  {"longitude":2,"latitude":0},
  {"longitude":2,"latitude":2},
  {"longitude":0,"latitude":0}
]]}}
```

`overlapsPolygon` 要求两个区域有共同面积且互不包含。只要有公共点用 `intersectsPolygon`，要求记录完全落在输入区域内用 `coveredByPolygon`，边界可以重合。反向包含用 `containsPolygon`。只有边界相接、内部不相交用 `touchesPolygon`。

如果配置的是 `Resource.Point` 点列，传同样的 `rings`，可用 `pointWithinPolygon` 查区域内部的点，用 `pointCoveredByPolygon` 同时包含边界，或用 `pointTouchesPolygon` 只取边界上的点。两种列可同时配置，分别授权。

首环为外边界，后续环为孔。每环至少四个坐标，首尾相同。空环、未闭合、自相交和坐标越界均在 SQL 前拒绝。

三库按经纬度平面判断拓扑。跨日期变更线的区域应事先拆分。PostGIS 使用空间函数，MySQL 先按经纬度顺序转为平面几何。SQLite 逐行解析和校验区域，每条连接最多缓存八个输入形状的计算准备结果。MySQL 和 SQLite 不保证空间索引加速，详见[测试记录](spec/22-compatibility.md#空间操作对照)。

## 跨字段搜索

在资源上配置 `Search: engine.Search{CrossField: true, Columns: []string{"name", "score"}}`。适用于普通表和带主键的只读视图。使用物理列名，或在 JSONKeys 中声明的类型化路径，例如 `specs.weight_grams`。不填写索引配置。对可搜索的文本列匹配字面子串，数值和编号只匹配符合列类型的值。在任意一列命中即可，`where` 继续限定结果。只声明 `search: String`，没有相关度字段或排序项。

例如 `{ products(search: "42", where: {id: {gt: 1}}) { id } }` 同时匹配名称含 42 和分数等于 42 的商品，排除编号小于等于 1 的商品。`042` 只匹配名称。仅配置分数列且输入不是整数时返回空列表。引擎逐列检查读取和筛选权限，只在该列获准的行内匹配。策略返回 [ErrFieldDenied](policy.md#搜索字段权限) 时跳过这一候选列。没有可搜索列时返回空列表。显式选择、过滤或排序所需的列被拒绝时，整个请求仍会失败。子串搜索可能扫描大量记录，适合小型目录和联合视图。需要分词和相关度时使用下方的索引检索。

## 全文检索

在 `Resource.Search` 中登记一组物理列和一个方言配置。所有来源列都要经过读取和筛选授权，列表、计数、订阅共用同一搜索条件。未配置时不公开 `search` 和 `searchRank`。搜索参数的自省描述说明实际匹配规则。搜索词不能为空白，搜索词、来源列、配置、授权范围或排序变化后要从第一页开始。

```graphql
query SearchPage($q: String!, $after: ID) {
  products(search: $q, orderBy: {searchRank: desc}, limit: 10, after: $after) {
    id
    searchRank
    cursor
  }
}
```

传入 `{"q":"green tea"}`，下一页的 `after` 取本页末行的 `cursor`。分数越大越相关，分数相同时由主键稳定排序。未提供搜索词或使用分组聚合时不能投影相关度或按它排序。索引统计信息可能基于整个索引计算，租户行条件限制返回记录。不同数据库的分数不可直接比较。

### 全文高亮

PostgreSQL 文本索引和 SQLite FTS5 为每个登记的文本来源列公开 `searchHeadline` 加列名的可空字符串字段。例如下列查询适用于示例中的标签集合。

```graphql
query HighlightTags($q: String!) {
  tags(search: $q, orderBy: {searchRank: desc}, limit: 10) {
    id
    name
    searchHeadlineName
  }
}
```

传入 `{"q":"tea green"}`，名称 `Green Tea` 的标记结果为 `<b>Green</b> <b>Tea</b>`。高亮与匹配、排名共用搜索词和整组列授权。不选择高亮字段时不计算片段。不传搜索词或混用分组聚合会报错。PostgreSQL 使用 `ts_headline` 生成片段，SQLite 使用 `highlight` 标记对应列。返回值可能含有原文中的标签，应按文本展示。需要保留全文时同时选择原列。

只指定 PostgreSQL 的 `tsvector` 时没有原文列。此时以及 MySQL 全文检索、跨字段搜索都不公开高亮字段。客户端以目标实例的自省结果为准。

### PostgreSQL 全文检索

多列配置示例为 `engine.Search{Columns: []string{"name", "description"}, Config: "simple"}`。按声明顺序用空格连接各列，NULL 按空串处理。词可以分布在不同列，顺序不限。对于这两列，匹配的索引表达式为 `to_tsvector('pg_catalog.simple'::regconfig,coalesce(name,'')||' '||coalesce(description,''))`。

在资源中指定 `Search: engine.Search{Columns: []string{"description"}, Config: "english"}`。文本来源须为已公开的 text 或 varchar 列，配置名须存在于 PostgreSQL 的 pg_catalog。数据库管理员可创建匹配的 GIN 表达式索引。

```sql
CREATE INDEX product_search ON products
USING gin (to_tsvector('pg_catalog.english'::regconfig, coalesce(description,'')));
```

如果表中已有 `tsvector` 列，例如收录商品名和描述的 `tsv`，可以显式配置 `Search: engine.Search{Columns: []string{"tsv"}, Config: "english"}`。匹配和排名直接使用该列，可配合 `CREATE INDEX product_vector ON products USING gin(tsv)`。分词配置应与生成向量时一致。原向量不作为 GraphQL 字段公开。授权时按向量列检查，宿主须保证搜索者可以检索该向量包含的全部内容。排除该列后不能继续用它搜索。

查询 `products(search: "green tea") { id }` 按 `plainto_tsquery` 匹配分词后的全部有效词。不得传空白字符串。列过滤权限和租户条件照常生效。可以叠加 `where` 和排序，更改搜索词后需从第一页重新读取。未配置时自省没有 `search` 参数。示例中的 english 用于英文词形归并，不提供中文分词。

相关度来自 `ts_rank`。只筛选时不投影分数。一个已有的向量列单独登记，不与文本列混合。

### SQLite FTS5

go-sqlite3 构建时使用 `-tags sqlite_fts5`。配置 `engine.Search{Columns: []string{"name", "description"}, Config: "products_fts"}`，配置名是外部内容索引表名。只接受下面这种列顺序和选项形式，`content_rowid` 必须对应单个整型主键。引擎在构建时核对定义，防止未授权列参与匹配。安装索引及同步触发器由宿主负责。

```sql
CREATE VIRTUAL TABLE products_fts USING fts5(name, description, content='products', content_rowid='id');
INSERT INTO products_fts(products_fts) VALUES('rebuild');
```

导入存量记录后，新增、修改和删除都须在同一事务中同步索引，见 [CMS 示例](../examples/cms/main.go)。输入按空白分词，每段作为带引号的字面短语，段间取交集。相关度取 FTS5 默认 rank 的相反数。

### MySQL FULLTEXT

`CREATE FULLTEXT INDEX product_words ON products(name, description)` 对应 `engine.Search{Columns: []string{"name", "description"}, Config: "product_words"}`。构建时核对索引名、可见性、列数和顺序。使用布尔模式的短语匹配，词序必须一致且相邻，不跨列拼接。双引号和反斜线视为空格。词长和停用词规则由数据库决定。分数来自 MATCH。筛选保留直接的 MATCH 条件以使用全文索引。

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

要按当前目标筛选来源行，在来源的 `where` 中使用联合字段。自省会列出 `FeedSubjectWhere` 下可选的集合公开名。每组填写一个非空分支，多个目标用外层 `or` 组合。

```graphql
query FeedSubjects {
  feed(where: {or: [
    {subject: {products: {category: {name: {eq: "饮品"}}}}}
    {subject: {categories: {name: {eq: "饮品"}}}}
  ]}) {
    subject { __typename }
  }
}
```

筛选与投影共享 128 个分支的上限。每个条件只检查选定类型的可见目标，匹配时保留来源行。外层 `not` 会保留空引用、类型不符和找不到可见目标的来源行。无权使用关联键或筛选字段时整次请求失败。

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

PostgreSQL 物化视图使用同一登记方式。刷新由宿主管理，基础表改变后，查询和订阅要等数据库完成刷新才能看到新快照。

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

布尔成员使用 `gql.Boolean`，仅接受 JSON 的 true 和 false。数字和字符串不会隐式转为布尔值。

小数成员可声明为 `gql.Float`，按双精度数处理整数和小数，数字字符串仍按类型不匹配处理。可开启 `Aggregate` 并使用同一成员筛选、排序和续页。

只读 JSON 列还可登记多层路径，例如 `"event.data.value": {Type: gql.Float, Aggregate: true}`。自省字段为 `eventDataValue`，权限使用完整物理路径。每段须是标识符，公开名不能与现有列或其他路径冲突。需要使用多层路径时从 `Writable` 中排除该列，自动发现下可用显式空切片关闭写入。可写对象的补丁只接受顶层键。

自省公开 `material` 和 `weightGrams` 两个可空字段，支持排序和游标。过滤用 `where: {specs: {has: material, weightGrams: {gte: 100}}}`。缺键、JSON null、类型不匹配及超出 Int 范围的数字返回 null。`has: [material, weightGrams]` 要求全部键存在，`hasAny: [material, weightGrams]` 只要求存在任意一个。显式 JSON null 也算存在。单个键可用 GraphQL 的列表输入转换，变量类型应声明为自省中的枚举列表。空列表和越权键均被拒绝。仅启用聚合的整数键生成求和字段。

配置后新增用 `specs: {material: "钛", weightGrams: 180}`，更新用 `mergeSpecs: {weightGrams: 165}`。非空补丁在数据库内合并，未提交的成员保持原值，显式传入成员 null 写入 JSON null。策略同时收到 `specs` 和物理路径，例如 `specs.weight_grams`。整列读取包含未登记的历史键，务必限制整列访问并在库中约束对象类型。公开字段重名、非标识符键和不支持的标量在构建时拒绝。

删除成员时在同一补丁中传入 `removeKeys`，例如 `mergeSpecs: {removeKeys: [material], weightGrams: 165}`。删除后 `has: material` 为假。显式写入 `material: null` 后它仍为真。删除和赋值共用一个 UPDATE，不能同时操作同一个键。列表非空，重复项只执行一次，授权检查涵盖所有删除和赋值的路径。删除最后一个成员后保留空对象，只有删除操作时数据库 NULL 仍为 NULL。

更新变量使用自省中的 `ProductsSpecsPatch`，新增仍使用 `ProductsSpecsInput`。删除列表元素与存在性筛选共用枚举 `ProductsSpecsKey`。JSON 成员的公开名不能使用 `removeKeys`。

## JSON 对象数组

在 `profiles` 的资源配置中用 `JSONRows` 登记存放对象数组的 `category_counts` 列。可以使用原生 JSON 列，也可以使用 TEXT 或 VARCHAR。文本列在展开前检查文档，格式错误返回空列表。PostgreSQL 文本列使用 `pg_input_is_valid`，需要 PostgreSQL 16 或更高版本。未登记的文本列仍按字符串处理。每个元素提供分类编号和数量。分类来自已登记的 `categories` 表。

```go
JSONRows: map[string]engine.JSONRows{
    "category_counts": {
        Fields: map[string]engine.JSONKey{
            "category_id": {Type: gql.Int},
            "amount":      {Type: gql.Int, Aggregate: true},
        },
        Joins: map[string]engine.Join{
            "category": {Column: "category_id", Table: "categories"},
        },
    },
},
```

```graphql
query CategoryCounts {
  profiles(where: {categoryCounts: {category: {name: {eq: "Books"}}}}) {
    id
    categoryCounts(orderBy: {categoryId: ascNullsLast}, limit: 2) {
      amount
      category { name }
    }
    totals: categoryCounts { countRows sumAmount }
  }
}
```

查询只公开嵌套列表。默认不开放写入。数组外的值、空数组及数据库 NULL 返回空列表，跳过非对象元素。缺键、类型不符或超出 Int 范围的成员返回 null。默认按数组位置排列，显式排序相同时保留原始次序。元素没有稳定主键，使用 `limit` 和 `offset` 分页。

策略须授权父表的 `category_counts` 列和生成的资源 `ProfilesCategoryCounts`。后者由父类型名和列名的大驼峰形式拼接而成，可单独授权 `category_id`、`amount`、统计操作和行条件。分类按目标表的权限读取，不可见时返回 null。父行、成员和分类在同一条数据 SQL 中查询。

要保存完整数组，在同一资源的 `Writable` 中显式列出 `category_counts`。自省会为新增与更新提供 `categoryCounts: [ProfilesCategoryCountsInput!]`，元素仅包含已登记的标量成员，关联通过 `categoryId` 指定。

```graphql
mutation ReplaceCounts($rows: [ProfilesCategoryCountsInput!]!) {
  profiles(id: 1, update: {categoryCounts: $rows}) {
    categoryCounts { amount category { name } }
  }
}
```

传入 `{"rows":[{"categoryId":1,"amount":4},{"categoryId":1,"amount":2}]}` 会按原顺序保存两个元素。每行最多 200 个元素。更新省略该列时保留原值，传入 `[]` 存空数组，可空列直接传 `categoryCounts: null` 存数据库 NULL。整列替换会删除未提交的成员，包括历史数据中未登记的键。

写入策略的 `Inputs` 包括列名与全部成员路径，如 `category_counts.amount`。还须有权读取全部已登记成员和所有数组行，即使清空数组也一样。同批同列的关联键按目标表去重校验。目标不存在或不可见会使事务失败。

## 数组

PostgreSQL 自动识别一维 `text[]`、`varchar[]`、`integer[]` 和 `bigint[]`。最后一种对应 `[BigInt!]`，输出为十进制字符串。传入超过 JavaScript 安全整数范围的值时请使用字符串，例如 `overlaps: ["9007199254740993"]`。MySQL 和 SQLite 的 JSON 列或保存 JSON 数组的文本列需在资源中指定元素类型。三库可共用以下配置。

```go
Arrays: map[string]engine.Array{
    "tags":      {Type: gql.String},
    "label_ids": {Type: gql.Int, Table: "labels"},
},
```

`tags` 的自省类型为 `[String!]`，列非空时外层也为非空。通过 `where: {tags: {overlaps: ["春", "夏"]}}` 查有交集的行。`overlaps: []` 无匹配。`containsAll` 要求列包含给出的全部元素，`containedIn` 要求列中没有给定集合之外的元素。二者忽略重复和顺序。传空列表时，前者匹配所有非空值数组（含空数组），后者仅匹配空数组。`isNull` 检查 SQL NULL。更新时省略字段保留原值，传 `[]` 清空，传 `null` 仅适用于可空列。列内数据应为同类型、无空元素的一维列表。JSON 存储需由宿主约束数据格式。

如果使用 PostgreSQL 原生数组作为关联键，配置 `{Table: "labels"}` 即可，元素类型来自数据库。SQLite 或 MySQL 的 JSON 列、保存 JSON 数组的文本列要显式指定元素类型。文本列由宿主保证已有数据为合法同类型 JSON 数组，读取非法值会报错。声明为数组后，过滤输入按元素类型生成，例如 `StringArrayComparison` 或 `IntArrayComparison`。不开放文本匹配、按序列化文本排序或分组。未配置为数组的文本列仍按字符串处理。

指定目标表后只公开目标集合名，例如 `labels { id name }`。新增和更新用 `labels: [9, 12]` 整体绑定现有记录，空列表解除全部关联。目标必须是另一个有单列主键的可查询集合。默认匹配主键。若数组保存标签编码，配置 `engine.Array{Type: gql.String, Table: "labels", Column: "slug"}`，写入 `labels: ["blue", "red"]`。指定的非主键列必须公开、非空，与数组元素类型相符，并有独立的无条件唯一索引。自省的输入字段说明包含关联列名。数组列与目标集合重名时需为目标配置独立公开名，见[文本主键关联](spec/11-array.md#文本主键关联)。写入前按权限批量核对目标，读取同一目标只返回一次。数组没有普通外键的级联删除保证。需要数据库约束时使用中间表。

商品表的 `label_ids` 关联标签表后，可以在同一个请求中从两个方向查询。反向列表沿用普通关联的筛选、排序、计数与分页。只能从持有数组的一侧写入，禁止从标签新增输入反向插入商品。

```graphql
query ProductLabels {
  products(id: 1) { labels { id } }
  labels(id: 9) {
    products(orderBy: {id: desc}, limit: 10) { id }
    total: products { countRows }
  }
}
```

## 递归关系

表有一个可见、指向本表单列主键的外键时，输出类型和 `where` 输入类型都会公开 `walk`。方向由 `Walk` 枚举限定，深度为 1 至 16。默认按主键升序，默认条数沿用实例设置。支持 `orderBy` 和 `limit`，使用 `after` 或 `before` 翻页时保持遍历方向和深度，不能叠加非零偏移。起点不在结果中，重复到达同一键只返回一条。不可见的中间节点会阻断该分支。`where` 只筛选遍历得到的可见行，不符合该条件的中间节点仍可经过。

```graphql
query Tree($id: ID!, $depth: Int!, $after: ID) {
  categories(id: $id) {
    parents: walk(direction: parents, depth: $depth) { id parentId name }
    children: walk(direction: children, depth: $depth, limit: 20, orderBy: {name: asc}, after: $after) {
      id cursor
      products { countRows }
    }
  }
}
```

要找出两层以内有「茶具」子分类的分类，在起点的 `where` 中使用 `walk`。与上面的投影不同，返回的是符合条件的起点。三个输入都必填，`where` 至少要有一个有效条件。

```graphql
query ByDescendant($path: CategoriesWalkWhere!) {
  categories(where: {walk: $path}) { id name }
}
```

```json
{"path":{"direction":"children","depth":2,"where":{"name":{"eq":"茶具"}}}}
```

用 `parents` 查找指定祖先下的分类。用 `where: {not: {walk: $path}}` 保留没有可见匹配节点的起点。筛选从匹配的可见节点反向找起点，途中逐层检查行权限。即使存在环，起点本身也不算命中。

`walk` 在同一条 SQL 内使用递归公共表表达式筛选可见主键。聚合、关联和返回字段复用普通列表查询。多条指向自身的外键没有默认遍历方向，仍可用各自的普通关联查询。

需要树形结构时，在资源上配置 [`Acyclic`](transactions.md#自关联防环)。引擎复用标准表突变和已声明的自关联，按事务最终状态检查上级链。读取 `walk` 可独立使用。

## 写入后不回读

只需提交数据时，在表突变上指定 `returnRows: false`。GraphQL 仍要求选择集，可以只选 `__typename`。

```graphql
mutation Submit {
  products(insert: { name: "样品", price: 8 }, returnRows: false) {
    __typename
  }
}
```

成功返回 `{"data":{"products":[]}}`。零行匹配也返回空列表，不能用它判断影响行数。需要校验匹配数量时使用支持 `expectedCount` 的操作。默认回读需要读取权限。`returnRows: false` 不能与 `returning`、`orderBy` 或 `onConflict` 同用。

## 写入

```graphql
mutation Rename($id: ID!, $name: String!) {
  products(update: {name: $name}, where: {id: {eq: $id}}) { id name }
}
```

每个表 mutation 选择一个动作。schema 根据表结构、可写字段和允许的操作生成参数。`update` 和 `delete` 要求 `id` 或有效的 `where`，二者互斥。返回值为当前身份可读的行列表，可选择普通字段和关联。根对象的聚合使用集合查询。

| 参数 | 返回和约束 |
|---|---|
| `insert` | 创建后返回记录。传单个对象或对象列表。每行可以分别省略可选字段。主键可省略时，整批统一省略或统一提供 |
| `orderBy` | 对可见结果排序，复用查询的字段和权限。删除返回排序后的删除前快照，不影响实际写入顺序 |
| `expectedCount` | 按 `where` 更新或删除前检查可写的匹配行数。可选，指定时必须为正整数。超过 200 行须设 `returnRows: false` 且不能同时写入关联。数量不符则整次突变失败 |
| `changes` | 传 1 至 200 项，例如 `[{id: 1, patch: {price: 11}}, {id: 2, patch: {price: 22}}]`。用 `where` 可进一步筛选。重复或不可用的键、空补丁均使整批失败 |
| `update` | 更新匹配行，省略的列保留原值，可空列传 `null` 时清空。返回修改后的记录 |
| `onConflict: get` | 配合单行 `insert`。显式主键优先，三库还可根据自省列出的唯一键判断冲突。遇到已有记录时保留原值并按读取权限回读。没有可见记录时返回空列表，其他唯一约束冲突仍会报错 |
| `upsert` | 提供主键和创建输入，已有可更新记录时修改，否则尝试创建。需要创建和更新权限。唯一约束冲突会回滚 |
| `delete: true` | 删除匹配行，返回删除前的可见数据 |
| `restore` | 仅在登记快照后提供。独立传入目标主键、历史主键和更新前条件，不能同时传其他根参数 |

比如同时调价两件商品，要求两件都存在、都能更新且仍满足价格条件。

```graphql
mutation Reprice {
  products(
    where: { id: { in: [1, 2] }, price: { lt: 50 } }
    expectedCount: 2
    update: { price: 38 }
  ) { id price }
}
```

`expectedCount` 校验写入前的匹配数量，包含原值已等于新值的行。返回列表仍受读取权限影响。需要保证选中的每条记录都匹配时，用去重后的主键列表限定范围，并传入列表长度。只提供宽泛的条件和数量无法保证身份相同。参数不能与 `id`、`changes`、新增或恢复操作组合。文档声明这一参数后，变量缺失或为 `null` 会报错。

批量新增时用数据库生成的主键回读，例如在 CMS 商品表按价格降序返回。

```graphql
mutation AddProducts {
  products(insert: [{name: "茶杯", price: 12}, {name: "茶壶", price: 38}], orderBy: {price: desc}) {
    id name price
  }
}
```

显式主键可用一条 INSERT 写入。数据库生成主键时，PostgreSQL 和 SQLite 对普通根批次用 `RETURNING` 取回整批编号。MySQL 的驱动只提供首个生成编号，因此逐行插入并读取真实主键。嵌套写入需要准确对应父子记录，生成键时也逐行取键。仅使用默认值的记录逐行创建。最后用一次授权查询读取结果。整个操作在同一事务内完成，任一写入或回读失败都会回滚。

给不同商品设置不同的库存，只改当前库存至少为 40 的记录。

```graphql
mutation AdjustStock {
  products(
    where: { stock: { gte: 40 } }
    changes: [
      { id: 2, expected: { stock: { eq: 16 } }, patch: { stock: 99 } }
      { id: 1, expected: { stock: { eq: 42 } }, patch: { stock: 41 } }
    ]
  ) { id stock }
}
```

用 `expected` 检查编辑前读到的值，原值为空时用 `isNull: true`。省略或传 null 跳过该项检查，空对象无效。引擎检查所有指定主键的预期值，再用根级 `where` 选择要更新的行。示例中商品 2 的库存为 16 时跳过更新，如果已变成 17，整次突变回滚，包括其他根字段。目标不存在、无权写入该行或预期值不符时，错误不指出具体主键。

`changes` 中每个补丁可以修改不同的列。先校验全部主键和授权，再对符合条件的记录应用补丁，返回其中可读的记录。所有记录都不匹配时返回空列表。省略 `where` 时处理所有列出的记录。显式给出 `where` 时不能传空对象、null 或缺失变量。不能另传根参数 `id` 或 `onConflict`。

例如 CMS 示例中的商品价格为必填字段，冲突处理仍需完整的新增输入。

```graphql
mutation GetProduct { products(insert: {id: 1, name: "新茶", price: 20}, onConflict: get) { name } }
```

需要创建和读取权限。即使创建输入含有嵌套新增，遇到已有主键也不会留下新子项。仅支持该能力的方言会在自省里声明 `onConflict`。

如果 `contacts` 使用数据库生成的主键，且 `email` 有唯一约束，三库均可省略主键。MySQL 的主键需要 AUTO_INCREMENT。相同邮箱再次提交时返回首次保存的姓名。

```graphql
mutation AddContact($email: String!, $name: String!) {
  contacts(insert: { email: $email, name: $name }, onConflict: get) { id name }
}
```

查看突变参数 `onConflict` 的自省说明可获得候选字段。唯一键须完整、无条件，成员均为普通标量。自省用「租户（服务端）」标记由 Grant.Tenant 提供的隐藏租户列，不公布物理列名。其余标记为「服务端」的成员由宿主登记在 Resource.Presets，新增时通过 Grant.Match 提供。两类成员均不接受客户端填写。复合键的所有成员都要提供非 null 值。同时满足多组候选键或没有匹配时会报错。指定主键后仅处理主键冲突。唯一键回读对公开列检查过滤权限，包括公开的预设列。隐藏租户列由新增与读取各自的租户范围约束。MySQL 只匹配目标表及索引名对应的重复键错误。前缀索引和含表达式的索引不作为完整列唯一键。重试不会执行 UPDATE，但数据库可能消耗自增编号。

目录快照格式已升级为 2，保留唯一索引标识。所有方言都需要在部署前用新版 Version.Capture 重新采集，旧格式无法恢复。自行提供目录读取器时，使用 catalog.UniqueKey 的 Name 和 Columns 分别返回索引标识及按声明顺序排列的物理列。控制台仍只展示列组合。

按主键修改或删除单行可以使用 `products(id: $id, update: {name: $name}) { id name }`。返回零或一行的列表，动作和返回字段沿用原有权限。

同一 mutation 的根字段在同一事务中依次执行。数据库支持且读取权限允许时，普通更新和删除直接使用 RETURNING。需要稳定记录集合、关联投影或方言缺少 RETURNING 时，在该事务内定位或回读记录。显式传入已有事务时，调用者负责提交或回滚。[事务与 GORM](transactions.md)

跨表业务写入可以注册具名 mutation，多对多成员变更可以声明专用操作。[自定义动作](extensions.md) · [多对多成员](many.md)

### 手动排序

`Table.ManualOrder(ctx)` 返回排序字段公开名和能否移动。不可读或不可排序时字段名为空。CMS 元数据 `cms.sortField` 用于读取顺序，`fields.manualOrder` 决定是否提供移动操作。只读账号可以看到与管理员相同的顺序。

在资源上配置 `SortField: "sort_order"`，将该物理列列入可读、可写字段。使用单列主键、支持列表和更新且没有分区读取限制的实体表。排序列须映射为 GraphQL `Int`，三库可用 `INT4`。允许空值和重复值，不要在排序列上加唯一约束。

```graphql
mutation MoveProduct {
  products(id: 8, moveTo: 3) { id sortOrder }
}
```

这里的 3 是目标主键。按 `orderBy: {sortOrder: ascNullsLast}` 查看结果，商品 8 占据商品 3 原来的位置，中间行随移动方向调整。空值依主键顺序补在最大值之后。排序值重复或补值超出 Int 范围时，先按原顺序从 1 编号。目标和来源相同时仅整理空值和重复值。

每次移动覆盖列表和修改权限交集内的完整集合，页面搜索、筛选及分页不缩小这个范围。两条记录均须在范围内。不能和 `where`、其他写操作或关联写入同用。默认只回读移动行，若随后要刷新列表可设 `returnRows: false`。引擎读取并锁定可操作的主键和排序列，复用批量更新及事务。适合有限规模的有序集合。即使只移动相邻两行，也要检查全部可操作行的空值和重复值。在 PostgreSQL 和 MySQL 中，其他事务修改区间外的行也可能等待。并发新增且未参与本次移动的行可暂时保持空排序值，下一次移动会补齐。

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

连接时可在同一输入中添加 `expected`，例如 `category: {connect: 8, expected: {name: {eq: "粮食"}}}`。条件使用目标表的 Where 输入类型，在目标授权范围内校验。匹配失败与目标不存在均报 `relation target unavailable`，整笔写入回滚。多次连接同一目标时，每项条件都要满足。`expected` 不能与 `insert` 同用，不能是空对象。

不知道主键时，用 `category: {where: {name: {eq: "粮食"}}}` 按条件绑定唯一可见记录。零匹配和多匹配均回滚。条件使用目标表的 Where 类型，受筛选权限、分区和租户约束。每列按至多 200 个条件合并为一次锁定查询。此写法不能同时提供 `connect`、`expected` 或 `insert`。

新增时 `connect` 和 `insert` 互斥。更新和 upsert 只允许绑定已有目标，清空可空关联传 `category: null`。写入前检查目标身份和行范围，同一列的多个目标合并核对。嵌套新增最多八层，同一批主键统一提供或统一省略。自引用父键沿用列名，如 `parentId`。批量新增时按依赖排序，拒绝批内环。现有树的任意换父防环仍需业务约束。多对多成员使用[显式成员动作](many.md)。

### 多层新增

对单列外键，父行可通过自省公开的反向列表创建子记录。以下示例中 `entries.folder_id` 指向 `folders.id`，`notes.entry_id` 指向 `entries.id`。三张表均有自动生成的主键和可写的 `name`。

```graphql
mutation AddFolders {
  folders(insert: [
    {name: "工作", entries: [
      {name: "材料", notes: [{name: "校对"}, {name: "归档"}]},
      {name: "参考"}
    ]}
  ]) {
    name entries { name notes { name } }
  }
}
```

嵌套输入省略通往上一层的关联和外键。引擎按输入行绑定实际主键，同层同一关系的子记录合成一批，所有父行合计最多 200 条。省略子列表和传空列表都不创建子记录。根表和各层关联都允许逐行省略可选字段。应用默认值和策略固定值后，按依赖顺序将写入列相同的相邻行合并。没有预设的省略列使用数据库默认值，显式传入 null 则写入空值。例如三篇文章中只有第二篇提供正文，会按顺序分三组写入。需要为下一层分配自动生成主键时逐行取回，避免依赖数据库返回顺序。每层均检查创建权限和目标行可见性。任一层的错误都会回滚整个突变。正向和反向新增共享八层上限。

### 新增失败的输入位置

GraphQL 的 `errors[].path` 仍指向出错的响应字段，保留选集别名。对于可定位的新增错误，`errors[].extensions.inputPath` 从参数 `insert` 开始，使用公开输入字段名和从 0 开始的列表下标。根新增即使只传单个对象，仍按列表输入规则使用索引 0。正向单值关联的 `insert` 接受对象，不附加列表下标。

例如 `["insert", 0, "articles", 1, "translations", 0]` 表示首条父记录中第二篇文章的第一条译文。若为 `["insert", 1, "owner", "insert"]`，对应第二条记录内新建的负责人。客户端应定位到原始表单位置，与回读排序无关。

逐行授权、输入校验及能确定单行的数据库错误可返回位置。多行共用一条 SQL 时，无法归因到具体行的数据库错误不提供具体下标。客户端应允许省略该扩展。引擎不为诊断重试写入，输入路径不含原始值、物理列名或数据库报错。

### 批量修改失败的输入位置

`changes` 同样使用 `errors[].extensions.inputPath`。例如 `["changes", 2, "patch"]` 表示提交列表中的第三项未通过校验。即使 `where` 跳过了第一项，序号也不变。重复主键指向后出现的 `id`，无法编译的逐项条件指向 `expected`。

主键不存在、无权修改和旧值不匹配都可能导致整批拒绝，客户端应刷新后重新确认。此时不返回具体下标。合并更新的数据库错误也不猜测行号。`restore` 复用批量更新的实现，不会返回请求里没有的 `changes` 路径。

关联操作组合错误、自定义文本输入解析失败、JSON 成员更新冲突以及数组超过上限时，能确定字段的错误还会追加公开输入名。比如 `["changes", 1, "patch", "mergeAttrs"]` 指第二项的 JSON 合并操作，新增同一列则使用 `attrs`。嵌套新增的 `["insert", 1, "storiesByOwner", 1, "editor"]` 指第二个父记录下第二个子项的编辑者关联。批量检查关联目标时，不会为了定位某个不可用目标逐个查询。

### 新增父记录并移入已有子记录

单条 `insert` 可用 `attach` 将已有记录绑定到新主键，包括数据库生成的主键。例如将两个尚未归档的条目移入新文件夹。

```graphql
mutation FileEntries {
  folders(
    insert: {name: "归档"}
    attach: {entries: {ids: [10, 11], expected: {folderId: {isNull: true}}}}
  ) { id entries { id folderId } }
}
```

自省仅公开可更新的单列反向外键。按主键移入时，每条关联提供 1 至 200 个不同的子记录主键。`expected` 可选，填写后所有目标都要满足条件。引擎在同一事务内检查新父行的可见性、子行的读取和更新权限、租户范围和原值，再批量修改外键。目标缺失、原值过期、跨租户或关联之间重复选中同一行时整次回滚。不能与 `onConflict` 一起使用。自关联要求新增记录在该关系上没有上级，不能把自己设为下级。

### 更新父记录并调整子记录归属

按主键修改父记录时，`attach` 移入已有记录，`detach` 清空当前父记录下指定子项的可空外键。假设条目 13 尚未归档、条目 10 仍在文件夹 1 中，下面的操作会同时更名并调整归属。

```graphql
mutation MoveEntries($add: [ID!]!, $remove: [ID!]!) {
  folders(
    id: 1
    update: {name: "done"}
    attach: {entries: {ids: $add, expected: {folderId: {isNull: true}}}}
    detach: {entries: {ids: $remove}}
  ) { name entries { id folderId } }
}
```

变量为 `{"add":[13],"remove":[10]}`。返回列表中的文件夹包含更新后可见的条目。移出只清空外键，保留条目本身。两组独立接受 `expected`，各限 1 至 200 个不同主键。移入未提供 `expected` 时允许从别的父记录移入。移出始终要求原父键匹配。父记录不可用、子项重复、越权或任一条件不满足时整次回滚。

需要按条件批量调整时，移入和移出均可使用 `where`。例如 `attach: {entries: {where: {folderId: {isNull: true}}, expectedCount: 2}}` 移入两条可写且尚未归档的记录。每个方向要求匹配 1 至 200 行，`expectedCount` 省略时只检查此范围。按条件选择时不能同时提供 `ids` 或 `expected`。移出仍限制在当前父记录下，两个方向不能命中同一行。

更新时这两个参数配合非空 `update` 和 `id` 使用。同一关联不能同时在 `related` 中修改子项。必填外键没有移出入口。自关联移入要求父记录当前为根节点，且本次不能同时修改它自己的上级。修改已有子记录的其他列见[关联更新](transactions.md#更新已关联记录)。

### 回读自关联变更

在自关联表中，新增父记录并移入子记录，或按主键更新父记录并调整子记录归属时，可以用 `returning` 从本次变更的父行和子行中筛选结果。假设节点 3 已存在，下面的突变创建节点 6，并将节点 3 移至其下。

```graphql
mutation MoveAndReturnNodes($rows: NodesWhere!) {
  nodes(
    insert: {id: 6, name: "parent"}
    attach: {nodes: {ids: [3]}}
    returning: $rows
    orderBy: {id: desc}
  ) { id parentId }
}
```

传入 `{"rows":{"id":{"in":[3,6]}}}`，按降序得到节点 6 和节点 3。只选 3 时仍会创建节点 6。指定其他未参与本次操作的编号也不会读出对应记录。没有匹配时返回空列表，写入仍生效。需要校验写入前的归属时使用 `expected`。

省略 `returning` 时只回读父行。显式传入时必须提供非空条件，且至少通过一个同表反向关联执行 `attach` 或 `detach`。回读沿用列表筛选、排序和权限，条件未获授权时回滚整次突变。跨表子记录通过关联选集读取。

## 按版本分段读取文件

通过示例包 `gitee.com/ichaly/gql2sql/examples/files` 声明公开查询名与物理列。示例使用报告表，完整测试见 [TestFileChunks](../file_chunks_test.go)。

```go
parts := files.Chunks{
    Table: "reports", Name: "reportPart", Data: "body", Version: "rev",
    MIME: "kind", Size: "bytes_total",
}
cfg.Extensions = append(cfg.Extensions, parts.Register)
```

资源需支持按单列主键读取并公开这些列。版本必须随原件变化。大小记录原始字节数，范围为 1 至 2147483647。内联文本格式为 `data:<MIME>;base64,<标准 Base64>`。使用外部文本存储时，配置 `Read` 按已授权的存储键和版本读取指定字节范围，返回这一段的标准 Base64。保持存储键不可变，禁止用请求参数直接构造存储路径。

每段调用一次 `get` 策略，检查读取列、主键和版本过滤权限，执行包含租户、行约束、主键和版本的单条 SQL。版本失效或记录不可见返回空，权限拒绝返回错误。每段最多 768 KiB 原始数据。首段传 `offset: 0`，按返回的 `nextOffset` 继续，直到等于 `size`。中途失效时丢弃所有已读分段。参见 [CMS 示例](cms.md#按版本下载原件)。

SQLite 内联文件按数据库编码处理。UTF-8 库对 Base64 按字节定位，截取后只返回该段文本。UTF-16 库按字符定位。外部存储仍由 `Read` 处理。详见[分段读取实测](spec/22-compatibility.md#内联文件分段读取)。

## 按名称执行已登记操作

宿主可用 `Config.MaxRegisteredDefinitions` 限制每个文档集中操作与片段定义的总数。默认零表示不限，负数配置无效。完全相同的文档只计一次，匿名操作也计入。超过上限时，构建或 `WithDocuments` 返回 `*gql2sql.DocumentLimitError`，其 `Limit` 为配置上限。替换文档集按新集合单独计算。工作区可以保留超限草稿，发布失败时当前版本不变。

宿主在构建时用 `Config.Documents` 登记完整 GraphQL 文档。引擎校验文档并按操作名建立索引，多个文档不能声明相同操作名。同一份文档可包含多个命名操作，片段不单独登记。匿名操作只能提交登记的全文。

```go
cfg.Documents = []string{
    `query Product($id: ID!){ products(id:$id){ id name } }`,
    `subscription Watch{ products(limit:10){ id name } }`,
}
api, err := gql2sql.New(ctx, db, dialect, cfg)
if err != nil {
    return err
}
result := api.Execute(ctx, "", "Product", map[string]any{"id": 2})
```

HTTP POST、SSE 和 WebSocket 的操作载荷都可以省略 `query`，例如 `{"operationName":"Product","variables":{"id":2}}`。Go 的 ExecuteOn 和 Subscribe 也接受空文档和已登记的操作名。只要提供非空全文，就必须精确匹配白名单，不能用相同操作名替换正文。若还发送 APQ 摘要，先按摘要查找，不用操作名兜底。普通执行、事务、订阅均重新校验变量与当前权限。

同一模型需要为多个租户或应用发布不同文档集时，在发布阶段调用 `api.WithDocuments(docs)`。宿主根据可信上下文选择返回的实例。未绑定时拒绝请求，不能回落到未受限的基础实例。

```go
// api 是上面已登记 Product 和 Watch 的实例。只为此客户端开放 Product。
client, err := api.WithDocuments(cfg.Documents[:1])
if err != nil {
    return err
}
result := client.Execute(ctx, "", "Product", map[string]any{"id": 2})
```

每份文档集有自己的操作名索引和 APQ 缓存。引擎复用数据库连接池、模型、文档解析缓存、结果缓存与订阅并发上限，仍逐请求执行原有身份与权限检查。原实例不变。构建基础实例时 `Config.Documents` 为空表示未启用白名单。派生实例必须提供非空文档集，已受限实例只能缩小范围。若两个应用要为同名操作发布不同正文，从允许两者的未受限基础实例分别派生，基础实例仅供宿主内部使用。

## 自动持久化查询

HTTP POST、SSE 与 GraphQL WebSocket 共用实例内的 APQ 缓存。客户端对完整 GraphQL 文档的 UTF-8 字节计算 SHA-256，变量和操作名随每次请求发送。以 Node.js 为例：

```js
import { createHash } from 'node:crypto'

const query = 'query Product($id:ID!){products(id:$id){name}}'
const sha256Hash = createHash('sha256').update(query).digest('hex')
const request = {
  extensions: { persistedQuery: { version: 1, sha256Hash } },
  variables: { id: 1 }
}
```

先发送 `request`。当错误的 `extensions.code` 为 `PERSISTED_QUERY_NOT_FOUND` 时，再发送 `{ ...request, query }`。哈希不符会在执行前拒绝。HTTP 未命中返回 GraphQL JSON 错误，WebSocket 返回该操作的 error 帧。SSE 客户端首次订阅可直接带全文和哈希。

成功执行或订阅收到首个成功结果后，实例最多保留最近使用的 256 份文档。重建实例或缓存淘汰后需要重新发送全文。命中仍按本次变量、认证、权限和 `Config.Documents` 校验。白名单不自动预热 APQ，文档也不会跨实例共享。不要把凭证写进文档。

## 导出自省文件

宿主可在发布时导出当前实例的 schema，供离线文档工具使用。若已启用文档白名单，在构建实例前将 `gql2sql.IntrospectionQuery` 加入 `Config.Documents`。白名单按原文精确匹配。使用不同格式的在线工具需要单独登记其实际自省文档。导出会执行现有身份认证，认证失败或文档未登记时不返回部分数据。

```go
func exportSchema(ctx context.Context, api *gql2sql.Engine) error {
    data, err := api.Introspect(ctx)
    if err != nil {
        return err
    }
    return os.WriteFile("intro.json", data, 0600)
}
```

文件顶层是 `__schema`，可以直接传给 GraphQL.js 的 `buildClientSchema(JSON.parse(text))`。资源、排除列、扩展或订阅配置改变后需重新导出。文件描述实例公开结构，动态行列权限仍在每次请求时检查。引擎不会自动写文件。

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

## 从只读快照恢复

宿主可以把历史表登记为只读资源，并在 `Config.Extensions` 中添加以下构建函数。字段和表使用物理名。示例中每个历史版本有独立主键，`book_id` 指向原记录。写入历史的方式由宿主负责，历史行应保持不可变，原记录主键不能在删除后重新分配给其他记录。

```go
func(s *gql2sql.Schema) error {
    return s.Restore("books", "revisions", "book_id", "title", "note", "shelf_id")
}
```

```graphql
mutation Recover($v: BooksRestore!) {
  books(restore: $v) { id title note shelfId }
}
```

```json
{"v":{"id":"1","revision":"1","expected":{"title":{"eq":"now"}}}}
```

目标须支持按主键批改，快照须支持列表读取，两表都使用单列主键。仅复制显式登记的同名、同数据库类型可写列，支持普通列和单列外键。不接收文件输入、数组或已登记的 JSON 对象补丁。快照读取需要历史主键和归属列的过滤权限，以及复制列的读取权限。两表启用租户隔离时，授权租户必须一致。

`expected` 是非空的目标表过滤条件，只校验传入的条件。上例只保护标题。若需防止覆盖任一字段的并发修改，应像 [CMS](cms.md#恢复历史版本) 一样传入所有待恢复字段的原值。引擎在写事务中读快照，复用 `changes` 的锁定、授权、关联检查、写入及回读。版本不属于该记录、关联目标不可见、条件失效或记录已删除时整笔回滚。
