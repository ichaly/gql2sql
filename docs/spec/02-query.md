# 基础查询

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## Q01 按主键定位 {#q01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Read($id: ID!) { products(id: $id) { id name } }
```

- 变量 `{"id":"1"}`
- 预期结果　products 为 [{"id":"1","name":"茶"}]。改传 99 或跨租户 3 得 []。
- 执行检查　主键等值绑定，检查 get。显式 null 拒绝，禁止退化为全表。
- 原文与断言　[Example_queryByID](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L607)

## Q02 表名与响应别名 {#q02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ list: products { __typename id } news(id: 1) { id } }
```

- 变量 `{}`
- 预期结果　list 有 1、2，类型名 Products。news 仍按原名返回一项。
- 执行检查　同库合并，别名只影响响应键。构建时拒绝命名冲突。
- 原文与断言　[Example_query](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L18) · [Example_queryWithAlternateFieldNames](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L581) · [Example_queryWithCamelToSnakeCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2217) · [Example_queryWithTypename](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2287)

## Q03 多根查询与空集 {#q03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ a: products(id: 1) { id } b: products(id: 99) { id } }
```

- 变量 `{}`
- 预期结果　a 为 [{"id":"1"}]，b 为 []。
- 执行检查　一次查询中隔离根条件，改变别名不能改变授权。
- 原文与断言　[Example_queryWithMultipleTopLevelTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1095)

## Q04 复合主键与确定顺序 {#q04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ orderItems(where: {orderId: {eq: 7}, line: {eq: 2}}) { line } }
```

- 变量 `{}`
- 预期结果　仅第 2 行。省略 line 则按完整键返回 1、2 行。
- 执行检查　绑定各键，复合键不生成单列 id。拒绝不稳定游标。
- 原文与断言　[TestCompositePKFilterWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L101) · [TestCompositePKLookup](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L15) · [TestCompositePKOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L61)

## Q05 视图与跨 schema 名称 {#q05}

三库 · [主场景与边界已接入回归](22-compatibility.md#三库规格入口)，跨 schema 限 PostgreSQL

```graphql
{ publicProducts(id: 1) { name } }
```

- 变量 `{}`
- 预期结果　已声明唯一键的只读视图返回茶。无键版本不公布 id 参数、after 和 cursor。声明键实际重复时，根字段按 id 读取失败。
- 执行检查　显式配置可见列及真实来源。重名资源构建失败，视图不开放写入。
- 原文与断言　[TestMutiSchema](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L509) · [Example_queryViewByID](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1910) · [Example_queryWithSyntheticTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1008) · [Example_queryWithView](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1960)

## Q06 事务中的查询 {#q06}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(id: 1) { price } }
```

- 变量 `{}`
- 预期结果　同一事务先改为 11，读到 11。回滚后新请求仍读到 10。
- 执行检查　使用调用者连接，避免读到旧缓存或把未提交值写进共享缓存。
- 原文与断言　[Example_queryInTransaction](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L57)
