# 变量与片段

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## V01 默认变量与覆盖 {#v01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Detail($id: ID! = "1") { products(id: $id) { name } }
```

- 变量 `{}`
- 预期结果　默认得茶，传 2 得咖啡。删掉定义保留变量引用时标准校验失败。
- 执行检查　复用已校验结构，变量每次独立绑定，禁止把首次参数写入缓存。
- 原文与断言　[Example_queryWithVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1041) · [Example_queryWithVariablesDefaultValue](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1069)

## V02 片段复用 {#v02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Both { a: products(id: 1) { ...Card } b: products(id: 2) { ...Card } } fragment Card on Products { id name }
```

- 变量 `{}`
- 预期结果　a 为茶，b 为咖啡。循环片段应在校验阶段拒绝。
- 执行检查　合并重复字段，按实际投影授权，别名不能绕过冲突校验。
- 原文与断言　[Example_queryWithFragments1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1131) · [Example_queryWithFragments2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1166) · [Example_queryWithFragments3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1202)
