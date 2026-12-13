# CMS 元数据与动作

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## C01 编辑字段描述 {#c01}

三库 · 候选扩展，未验收

```graphql
{ cms(resource: "products") { field control writable } }
```

- 变量 `{}`
- 预期结果　编辑身份得到 name 的文本控件和可写标记。只读身份该标记为 false，无隐藏列。
- 执行检查　展示元数据来自已授权资源。静态示例无需业务 SQL。原例命名缺口只作需求线索。
- 原文与断言　[TestResultNamingGaps](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2944)

## C02 列表进入详情 {#c02}

三库 · 候选扩展，未验收

```graphql
query Open($id: ID!) { products(id: $id) { id name category { name } } }
```

- 变量 `{"id":"1"}`
- 预期结果　从 Q02 选中 1 显示茶和饮品。空列表提示记录不可用，不能误打开新增表单。
- 执行检查　详情只发一次查询，使用查询结果首项。修改走 M03，保存后以 L01 刷新。
- 原文与断言　项目新增需求，无上游原例

## C03 发布业务动作 {#c03}

三库 · 候选扩展，未验收

```graphql
mutation { publish(id: 1) }
```

- 变量 `{}`
- 预期结果　授权且草稿状态下返回 true，再次发布失败。表更新输入没有发布状态字段。
- 执行检查　独立动作校验权限与原状态，事务内原子更新一次，失败无部分副作用。
- 原文与断言　项目新增需求，无上游原例
