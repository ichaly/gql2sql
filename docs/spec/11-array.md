# 数组

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

PostgreSQL 使用原生 text[]、varchar[]、integer[] 和 bigint[]，SQLite、MySQL 使用声明元素类型的 JSON 列或保存同类 JSON 数组的文本列。[TestTextArrays](../../arrays_test.go) 核对文本列的读写、顺序和重复值、交集筛选、租户隔离及非法值拒绝。PostgreSQL 不接受以普通文本列代替原生数组。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[混合字段回归](../../arrays_test.go)在 SQLite、MySQL 同一资源内同时使用标题、整数数组和字符串数组。标题用 `like`，两个数组分别用 `overlaps` 和 `containsAll`。变量写入保留重复整数并清空标签，独立 SQL 核对存储。错误操作符、按数组排序及 `distinct` 在发出 SQL 前拒绝。PostgreSQL 拒绝把普通文本当作原生数组。

三库分别交换标题和数组列的先后顺序，使用真实自省和 GraphQL.js 重建六份客户端 schema。三种过滤输入分别为 `TextComparison`（启用正则时为 `RegexTextComparison`，PostgreSQL 为 `SimilarTextComparison`）、`IntArrayComparison` 和 `StringArrayComparison`。每份 schema 均校验查询、突变和订阅，另拒绝文本列数组谓词、数组列文本谓词、排序和分组。

## B01 数组交集 {#b01}

`containsAll: ["茶叶", "茶叶"]` 只返回 1，`containedIn: []` 只返回 2。SQL NULL 不视为空数组。[原生大整数数组](../../arrays_test.go)覆盖精确交集、最大有符号 64 位整数回写与独立 SQL 对照，拒绝溢出、小数、布尔值及精度不可靠的浮点输入。

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
query Tags($v: [String!]!) { products(where: {tags: {overlaps: $v}}) { id } }
```

- 变量 `{"v":["茶叶"]}`
- 预期结果　返回 1。空数组无匹配。
- 执行检查　绑定有类型的数组，文本和数字分开测试，拒绝元素类型不匹配。
- 原文与断言　[Example_queryWithWhereInWithStaticArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L49) · [Example_queryWithWhereInWithStaticNumericArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L111) · [Example_queryWithWhereInWithVariableArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L16) · [Example_queryWithWhereInWithVariableNumericArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L78)

## B02 清空与替换 {#b02}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
mutation { products(id: 1, update: {tags: []}) { tags } }
```

- 变量 `{}`
- 预期结果　返回 [{"tags":[]}]。改传 ["春"] 则整体替换。
- 执行检查　区分未提供、空数组和 null，按列可空性校验。
- 原文与断言　[Example_setArrayColumnToEmpty](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L264) · [Example_setArrayColumnToValue](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L234)

## B03 数组外键关系 {#b03}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
{ products(id: 1) { labels { id } } }
```

- 变量 `{}`
- 预期结果　本例排除中间表，将整数数组 scores 的 [9,9] 映射到标签 9，只出现一次。标签反查商品也只返回一条。
- 执行检查　[双向关联](../operations.md#数组)对照正向读取、反查降序限量、反向条件及列权限。关联写入沿用 N01 的授权与原子性。[TestArrayRelations](../../arrays_test.go)额外核对原生 bigint 数组及文本 JSON 存储、单次 SQL 读取双向关联和聚合、跨租户绑定失败及禁止反向写入。
- 原文与断言　[TestInsertIntoTableAndConnectToRelatedTableWithArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L72) · [TestQueryParentAndChildrenViaArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L12) · [TestVeryComplexQueryWithArrayColumns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L127)

### 文本主键关联

[TestStringArrayRelation](../../arrays_test.go)在三库验证字符串数组与 VARCHAR(32) 主键匹配。写入重复键后，独立 SQL 核对原数组仍有两项，GraphQL 只返回一条目标记录。跨租户替换失败时保留原数组。

### 唯一列关联

[TestUniqueArrayRelation](../../arrays_test.go)保留数字主键，用非空唯一列 slug 匹配。复用目录批量读取的唯一索引，快照恢复时不再读库。缺列、未公开、类型不符、可空和只参与组合唯一约束均拒绝构建。正反向查询、授权、预锁定和写入都使用同一对关联列。输入描述指明目标类型和字段。跨租户、目标缺失或无权读取编码时整次写入失败，SQL 核对原数组的顺序与重复项不变。更新目标编码不会级联改写数组。

[上游编译器对照](../../tests/graphjin/replay_test.go)保留 products.tags 的实际数组列。由于关系名与列名冲突，按命名规约先拒绝构建，再将目标集合显式命名为 labels。请求通过别名 tags 保留上游响应键。目标按 slug 显式升序排列，公开编号顺序为 9、2，重复项、无匹配项和其他租户的项均不能新增行。第二个商品的标签必须为 []。

### 关联目标变更租户

三库在建立关联后，将目标标签从租户 A 改到 B，源数组仍保留重复的标签编号。独立 SQL 以数组原值和同租户标签是否存在核对。A 能读集合，B 能读标签，双方均看不到对方的记录。正反向筛选返回空列表，关联计数为零。每个身份用一条数据 SQL 完成四个根字段的读取。
