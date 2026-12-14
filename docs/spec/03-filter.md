# 条件与运算符

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## F01 同列范围 {#f01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {price: {gte: 10, lt: 20}}) { id } }
```

- 变量 `{}`
- 预期结果　仅 1。下界改为 20 后为空。
- 执行检查　比较取交集，保留开闭边界。过滤列也须授权。
- 原文与断言　[Example_queryMultiOperatorRange](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/multi_operator_filter_test.go#L10) · [Example_queryWithWhere1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L377)

## F02 重复键改为布尔列表 {#f02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {or: [{price: {lt: 11}}, {price: {gt: 19}}]}) { id } }
```

- 变量 `{}`
- 预期结果　返回 1、2。重复对象键在标准校验时拒绝。
- 执行检查　按括号保持优先级，租户条件始终在整个 OR 外。
- 原文与断言　[Example_queryWithWhereGreaterThanOrLesserThan](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L471)

## F03 集合变量 {#f03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Names($names: [String!]!) { products(where: {name: {in: $names}}) { id } }
```

- 变量 `{"names":["茶","茶"]}`
- 预期结果　只返回一次 1。空集合预期零行。
- 执行检查　参数化集合，禁止空集合省略过滤。验证引号和特殊字符。
- 原文与断言　[Example_queryWithWhereIn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L411) · [Example_queryWithWhereInTextVariable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/where_in_text_test.go#L14)

## F04 NULL 与否定 {#f04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {not: {price: {isNull: true}}}) { id } }
```

- 变量 `{}`
- 预期结果　把 2 的价格置 NULL 后仅得 1。
- 执行检查　生成空值判断，不能用等号比较 NULL。拒绝空逻辑对象。
- 原文与断言　[Example_queryWithNullLiteralFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2749) · [Example_queryWithWhereNotIsNullAndGreaterThan](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L438)

## F05 多个关联条件 {#f05}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {category: {name: {eq: "饮品"}}}) { id } }
```

- 变量 `{}`
- 预期结果　返回 1、2。隐藏分类后为空。
- 执行检查　同一关联对象中的条件必须由同一可见行满足，优先半连接。
- 原文与断言　[Example_queryWithConditionOnRelatedRows](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L558) · [Example_queryWithSeveralConditionsOnRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L533) · [Example_queryWithWhereOnRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L504)
