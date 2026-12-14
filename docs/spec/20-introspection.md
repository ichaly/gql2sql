# 自省

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## I01 根类型与宿主自省文件 {#i01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ __schema { queryType { name } mutationType { name } subscriptionType { name } } }
```

- 变量 `{}`
- 预期结果　完整实例返回 Query、Mutation、Subscription。禁用刷新后订阅类型为 null。
- 执行检查　不查业务表。上游 intro.json 是宿主产物，运行时自省与文件生成独立验收。
- 原文与断言　[TestEnableSchema](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L273) · [TestIntrospection](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/intro_test.go#L46)

## I02 列表包装与参数 {#i02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ __type(name: "Query") { fields { name args { name description } type { kind ofType { kind ofType { kind ofType { name } } } } } } }
```

- 变量 `{}`
- 预期结果　products 类型依次为 NON_NULL、LIST、NON_NULL、Products。没有 products_by_id。
- 执行检查　核对三个根，检查参数说明、默认值、互斥约束。区分仅 get、仅 list 和两者都允许。
- 原文与断言　项目新增需求，无上游原例

## I03 输入白名单与指令 {#i03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ __type(name: "ProductsWhere") { inputFields { name } } __schema { directives { name locations } } }
```

- 变量 `{}`
- 预期结果　有 price，无 tenantId。存在 skip 和 include，未注册扩展不可见。
- 执行检查　重建客户端 schema 校验文档。只调自省时零业务 SQL，执行时仍须授权。
- 原文与断言　项目新增需求，无上游原例

## I04 表前缀和公开字段映射 {#i04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

本例把订单行物理表改名为 `sales.biz_shop_order_items`，无独立 schema 的库只使用表名部分。采用[前缀示例](01-naming.md)，复合键仍为 `order_id` 和 `line`。

```graphql
query Items($orderId: ID!) {
  orderItems(where: {orderId: {eq: $orderId}}) { orderId line }
}
```

- 变量 `{"orderId":"7"}`
- 预期结果　`orderItems` 返回订单 7 的第 1、2 行。自省只公布 `orderItems`、`OrderItems` 和 `orderId`，旧字段名和带前缀的别名不能通过校验。
- 执行检查　同库一条 SQL，参数绑定到原表的 `order_id`。交换前缀顺序结果相同。改为空列表后只公布 `bizShopOrderItems`。显式命名为 `shopLines` 时只公布该名。自动发现和显式资源分别验证。
- 边界检查　按命名表复测重复前缀、大小写和未命中。增加物理列 `sys_code` 后公开名应为 `sysCode`。加入同名映射表、传入空前缀或剥离后名称为空，均应在构建阶段失败。
- 原文与断言　项目新增需求，无上游原例。
