# 关联写入

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## N01 连接已有记录 {#n01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: {id: 4, name: "水", category: {connect: 7}}) { category { id } } }
```

- 变量 `{}`
- 预期结果　4 关联 7。目标不存在或不可见时不创建 4。
- 执行检查　同时授权源写入与目标连接，禁止通过 ID 探测其他租户。
- 原文与断言　[Example_insertIntoTableAndConnectToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L757) · [Example_updateTableAndConnectToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L147)

## N02 创建关联记录 {#n02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: {id: 4, name: "米", category: {insert: {id: 9, name: "粮食"}}}) { category { name } } }
```

- 变量 `{}`
- 预期结果　创建分类 9 和商品 4，回读粮食。
- 执行检查　依赖有序写入，批量子项失败整体回滚。禁止 insert 和 connect 同时出现。
- 原文与断言　[Example_insertIntoMultipleRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L504) · [Example_insertIntoTableAndRelatedTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L573) · [Example_insertIntoTableAndRelatedTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L634) · [Example_insertIntoTableBulkInsertIntoRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L682)

## N03 递归写入 {#n03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { categories(insert: [{id: 9, name: "茶类", parentId: 7}, {id: 10, name: "绿茶", parentId: 9}]) { id } }
```

- 变量 `{}`
- 预期结果　生成 7 → 9 → 10。循环引用拒绝。
- 执行检查　预检依赖环与父节点权限，按依赖批次执行，不为每层生成不同入口。
- 原文与断言　[Example_insertIntoRecursiveRelationship](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L852) · [Example_insertIntoRecursiveRelationshipAndConnectTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L895) · [Example_insertIntoRecursiveRelationshipAndConnectTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L937)

## N04 修改关联 {#n04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(id: 1, update: {category: {connect: 8}}) { category { name } } }
```

- 变量 `{}`
- 预期结果　商品 1 转入冷饮，原分类 7 保留。
- 执行检查　禁止借换绑修改目标表。原例涉及同时修改子行的部分需另验子行写权限。
- 原文与断言　[Example_updateMultipleRelatedTables1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L98) · [Example_updateTableAndRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L191)
