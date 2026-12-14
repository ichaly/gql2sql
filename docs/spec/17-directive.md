# 指令

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## D01 标准条件选择 {#d01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Visible($show: Boolean!) { products { id price @include(if: $show) name @skip(if: $show) } }
```

- 变量 `{"show":false}`
- 预期结果　返回 id、name，无 price 键。true 时只返回 id、price。
- 执行检查　投影只含需要的列。变量缺失校验失败，不产生 SQL。
- 原文与断言　[Example_queryWithSkipAndIncludeDirective1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1319) · [Example_queryWithSkipAndIncludeDirective2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1347) · [Example_queryWithSkipAndIncludeDirective3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1376) · [Example_queryWithSkipAndIncludeDirective4](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1414) · [Example_queryWithSkipAndIncludeIfArg](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1291)

## D02 角色条件 {#d02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products { id price } }
```

- 变量 `{}`
- 预期结果　无价格权限时拒绝访问或在受限 schema 校验失败，不静默添加字段。
- 执行检查　授权由宿主决定，客户端指令不能切换身份。原例角色增删指令无需兼容。
- 原文与断言　[Example_queryWithAddAndRemoveDirective1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1444) · [Example_queryWithAddAndRemoveDirective2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1472) · [Example_queryWithSkippingAuthRequiredSelectors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2111)
