# JSON 与 JSONB

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[运行配置](../operations.md#json-对象字段)支持对象的顶层整数、浮点数、布尔和字符串成员。J02–J05 使用同一份配置。缺键、成员类型不符、Int 成员越界或包含小数按字段空值处理，使用 `has` 区分不存在与存在但为空。

同形的主键与成员等值条件复用[批量筛选](03-filter.md)。各行的成员值也相同时，每个成员只比较一次。成员为零、布尔值为 false 时仍参与比较。不同成员值按主键配对，缺键与空值语义不变。

## J01 整值读取 {#j01}

[JSON 对象数组](../operations.md#json-对象数组)以嵌套列表展开 `users.category_counts`，可按成员排序、过滤、分组并关联分类。[TestJSONRows](../../json_rows_test.go)验证三库原始 SQL 统计、父表与成员权限、不可见分类、越界整数、空数组、查询次数和订阅。[TestTextJSONRows](../../json_rows_test.go) 用文本列覆盖损坏文档、空数组、非数组、租户、成员条件、排序、求和及只读限制。普通文本和对象数组共用一条多根 SQL。

[TestWriteJSONRows](../../json_rows_test.go) 在 JSON 和文本列上验证显式开放的整列写入、成员名映射、顺序、重复引用、空数组与 SQL NULL、受限成员、关联目标和多根回滚。结构化输入来自相同的成员声明。数组元素按位置读取，不提供逐项补丁。

[上游样例对照](../../internal/graphjintest/replay_test.go) 从自省生成 `TestQueryWithJsonColumn` 的显式字段和别名，按原配置关联分类。在三库分别用 json_each、json_array_elements、JSON_TABLE 展开原始种子并连接分类表，按分类编号对照两组数量与名称。引擎使用一条数据 SQL。上游根字段预期单对象，本项目仍返回列表，不计入原断言通过数。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(id: 1) { doc } }
```

- 变量 `{}`
- 预期结果　返回对象 {"rank":2,"title":"春"}，保留数值类型。
- 执行检查　读取整列须允许列和所有已配置键，拒绝把标量当对象选择子字段。
- 原文与断言　[TestQueryWithJsonColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1861)

## J02 已知键过滤 {#j02}

`has: [rank, title]` 仅返回 1，`hasAny: [rank, title]` 返回 1、2。逐键授权，拒绝空列表和未登记的键。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ products(where: {doc: {has: title, rank: {in: [2,9]}}}) { id } }
```

- 变量 `{}`
- 预期结果　仅 1。分别补测缺键、JSON null 和数据库 NULL。
- 执行检查　公开键白名单，按数字比较，非法键校验失败。不能从任意输入拼路径。
- 原文与断言　[Example_queryJSONKeyNullAndListVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L274) · [Example_queryJSONKeyNumericFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L44) · [Example_queryJSONKeyNumericListFilters](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L199) · [Example_queryJSONPathOperations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L96) · [Example_queryJSONPathOperationsAlternativeSyntax](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L129) · [Example_queryWithWhereHasAnyKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2259)

## J03 键排序与翻页 {#j03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ products(orderBy: {rank: asc}, limit: 1) { id cursor } }
```

- 变量 `{}`
- 预期结果　先得 2，再续读得到 1。
- 执行检查　使用同一数值表达式排序和续页，非法排序键在 SQL 前拒绝。
- 原文与断言　[Example_queryJSONKeyCursorPagination](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L94) · [Example_queryJSONKeyOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L69) · [Example_queryJSONKeyOrderByRejectsBadKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L148)

2026-12-15，PostgreSQL 严格重放中，固定上游的 `jsonKeyItems()` 在初始化引擎前另建六行数据。只加载基础脚本时没有这张表，不能据此判断功能缺失。在执行完整上游断言的显式转换组，数值过滤、排序、游标、聚合、数值列表和空值变量六项通过。非法排序路径被 GraphQL 输入校验拒绝，上游要求错误包含 `one key per level`，该断言仍失败。原文组的根字段 `json_key_items` 与公开名 `jsonKeyItems` 不同。

## J04 键聚合 {#j04}

[JSON 专项](../../internal/graphjintest/json_test.go)覆盖八个场景，以独立类型列核对数字、缺键、含逗号标题的分页和聚合，另验非法排序零 SQL 与合并后数据库实际文档。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ products { sumRank } }
```

- 变量 `{}`
- 预期结果　合计 "3"，缺键不参与。
- 执行检查　只在声明数字键且允许聚合时注册，禁止隐式字符串拼接。
- 原文与断言　[Example_queryJSONKeyAggregate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L173)

## J05 局部合并 {#j05}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
mutation { products(id: 1, update: {mergeDoc: {rank: 4}}) { doc } }
```

- 变量 `{}`
- 预期结果　rank 变为 4，title 保持春。
- 执行检查　在事务内原子更新允许键。未授权键整次失败，不能覆盖并发修改的无关键。
- [删除成员](../operations.md#json-对象字段)　更新用 `mergeDoc: {rank: 4, removeKeys: [title]}`。删除后按 `has` 查询不再命中。空列表、非法枚举和同键删改均拒绝。新增输入没有删除能力。三库 [TestJSONMerge](../../json_fields_test.go) 核对独立 SQL、批量删除、重复键、未登记成员保留与策略拒绝。
- 上游原例在 PostgreSQL 上设 rank 为 3 并保留 title 为 Kept。显式改写得到相同成员值和编号，根字段返回列表，严格断言期待单对象，仍计失败。
- [联合编辑](../cms.md#联合编辑已有记录)用同一个 `mergeSpecs` 设置整数 0、布尔 false 或 JSON null。并发保护按可见成员值检查，不会覆盖未选中的成员。
- 原文与断言　[Example_updateJSONColumnMerge](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L232)
