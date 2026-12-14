# JSON 与 JSONB

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[运行配置](../operations.md#json-对象字段)只声明对象的顶层整数和字符串成员。J02–J05 使用同一份配置。缺键、成员类型不符、整数越界或非整数按字段空值处理，使用 `has` 区分不存在与存在但为空。

## J01 整值读取 {#j01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(id: 1) { doc } }
```

- 变量 `{}`
- 预期结果　返回对象 {"rank":2,"title":"春"}，保留数值类型。
- 执行检查　读取整列须允许列和所有已配置键，拒绝把标量当对象选择子字段。
- 原文与断言　[TestQueryWithJsonColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1861)

## J02 已知键过滤 {#j02}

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

## J04 键聚合 {#j04}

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
- 原文与断言　[Example_updateJSONColumnMerge](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L232)
