# 关联

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## R01 单值及跨层关联 {#r01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ orderItems { line product { name category { name } } } }
```

- 变量 `{}`
- 预期结果　两行依次为茶、咖啡，分类均为饮品。隐藏目标时对应关系为 null。
- 执行检查　逐层施加权限，复合外键匹配全部列。另跑原始跨 schema 和复合外键样本。
- 原文与断言　[TestAdventureWorksAddressHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L591) · [TestAdventureWorksCompositeFKJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L405) · [TestAdventureWorksCustomerContactDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1079) · [TestAdventureWorksCustomerGeography](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1355) · [TestAdventureWorksDeepCrossSchemaJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L468) · [TestAdventureWorksEmployeeDepartment](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L537) · [TestAdventureWorksOrderWithDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L69) · [TestAdventureWorksProductCategoryHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L111) · [TestAdventureWorksPurchaseOrderChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L339) · [TestAdventureWorksTopSalesperson](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L697) · [TestAdventureWorksVendorSupplyChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L948) · [TestAdventureWorksWorkOrderRouting](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L280) · [TestCompositeFKAllRowsMatch](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L90) · [TestCompositeFKJoinOrderItemToVariant](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L17) · [Example_queryChildrenWithParent](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L699)

## R02 反向集合与多分支 {#r02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ categories { id products(limit: 1, orderBy: {price: desc}) { id } } }
```

- 变量 `{}`
- 预期结果　7 下只含 2，8 下为空数组。
- 执行检查　每父级独立排序截断。多分支不得相乘，按原始 AdventureWorks 数据验证扇出。
- 原文与断言　[TestAdventureWorksBillOfMaterials](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1293) · [TestAdventureWorksCreditCardAnalysis](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1165) · [TestAdventureWorksExecutiveCompensation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1004) · [TestAdventureWorksFullProductSpec](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L812) · [TestAdventureWorksLargeDatasetFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L639) · [TestAdventureWorksProductInventory](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L227) · [TestAdventureWorksProductMarginAnalysis](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L890) · [TestAdventureWorksSalesOrderFanOut](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L166) · [TestAdventureWorksStoreAccountManagement](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L756) · [TestCompositeFKReverseJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L157) · [Example_queryParentsWithChildren](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L672)

## R03 中间表多对多 {#r03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(id: 1) { labels { name } } }
```

- 变量 `{}`
- 预期结果　只出现一个热卖标签。隐藏目标后为空。
- 执行检查　同时限制中间表和目标表，禁止绕过成员权限。
- 原文与断言　[TestAdventureWorksSalesReasonAttribution](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1225) · [Example_queryManyToManyViaJoinTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L726) · [Example_queryManyToManyViaJoinTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L755) · [Example_queryManyToManyViaJoinTable3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L782)

## R04 多态目标 {#r04}

三库 · [主场景与边界已接入回归](22-compatibility.md#三库规格入口) · [配置与授权](../operations.md#多态关联)

```graphql
{ feed { subject { __typename ... on Products { name } } } }
```

- 变量 `{}`
- 预期结果　目标为商品 1 时类型 Products、名称茶。空目标为 null。
- 执行检查　只允许登记的类型分支，拒绝任意表名，分支独立授权。已核对大小写不符、缺失记录、跨租户、片段、别名、条件指令、字段拒绝和嵌套关联。查询一次执行一条数据 SQL。
- 原文与断言　[Example_queryWithUnionForPolymorphicRelationships](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1238)
