# 关联

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[编译器关系对照](22-compatibility.md#关联路径与查询文档)在同一批记录上分别核对商品负责人、客户账号和评论作者。直接外键与经中间表的关系分别建模，每份自省只公开已选路径。

## R01 单值及跨层关联 {#r01}

[结果行复测](core-review.md#execution)中，`TestKeyReaderNestedProjection` 以一条 SQL 读取含别名的集合和单值关系。`ReadKeys` 对外仍返回逐层按字段名访问的记录。重复键保留输入顺序，缺失键留空，加载器未返回的字段与显式返回空值的字段可区分。

[制造业查询](v1-graphjin.md#manufacturing)核对多个单值关联独立受租户限制的结果、关联列拒绝与供应商重复键去重。

同表多条外键按自省字段区分标量与关系，反向边按具体外键登记。按本表外键值过滤无需读取目标表。跨层使用目标列时必须检查目标权限，见[外键对照](22-compatibility.md#外键路径与条件变量)。

[跨服务单值别名](22-compatibility.md#跨服务单值别名和部分结果)按目标合并相邻请求，每个投影单独去重和续读。目标超时需要保留成功数据，按实际返回的别名和列表下标报告受影响的位置。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ orderItems { line product { name category { name } } } }
```

- 变量 `{}`
- 预期结果　两行依次为茶、咖啡，分类均为饮品。隐藏目标时对应关系为 null。
- 执行检查　逐层施加权限，复合外键匹配全部列。单值关联的 `where` 可通过不同别名独立筛选目标。保留父行，目标不匹配返回 null，禁止作为过滤条件的列在 SQL 前拒绝。另跑原始跨 schema 和复合外键样本。
- 原文与断言　[TestAdventureWorksAddressHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L591) · [TestAdventureWorksCompositeFKJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L405) · [TestAdventureWorksCustomerContactDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1079) · [TestAdventureWorksCustomerGeography](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1355) · [TestAdventureWorksDeepCrossSchemaJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L468) · [TestAdventureWorksEmployeeDepartment](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L537) · [TestAdventureWorksOrderWithDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L69) · [TestAdventureWorksProductCategoryHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L111) · [TestAdventureWorksPurchaseOrderChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L339) · [TestAdventureWorksTopSalesperson](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L697) · [TestAdventureWorksVendorSupplyChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L948) · [TestAdventureWorksWorkOrderRouting](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L280) · [TestCompositeFKAllRowsMatch](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L90) · [TestCompositeFKJoinOrderItemToVariant](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L17) · [Example_queryChildrenWithParent](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L699)

### 复合外键的完整匹配

[编译器样本](../../tests/graphjin/compiler_test.go)对应 GraphJin 的 TestCompositeFK_ThroughColumn_EmitsFullJoinCondition。上游用第二列 course_id 指定关系，再检查生成的 SQL 是否包含两列。项目用自省字段 courseOffering 选择整组约束，避免让调用方猜测一个列名。种子中学期和课程编号各自重复，两条选课记录各缺少一列。三库独立 LEFT JOIN 核对五条有序结果，残缺键保留父行并返回 null。反查按完整复合键定位单个开课记录，根字段和选课集合均为列表。正反向请求各一条业务 SQL。

## R02 反向集合与多分支 {#r02}

[跨服务集合](../gateway.md#跨服务一对多集合)的[多别名批量查询](22-compatibility.md#跨服务集合别名)按同一服务的连续集合投影合并请求。已在三个 SQL 目标库核对每父级独立筛选、分页、聚合和嵌套回查。已核对[按目标时间戳分组和按合计排序](22-compatibility.md#跨源日历分组)。校验来源和目标权限，保留空列表。批量查询次数见[验证记录](22-compatibility.md#跨源集合与分页)。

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

[上游测试宿主](../../tests/graphjin/candidate_test.go)在 purchases 上按 product_id 和 customer_id 配置只读多对多，在 graph_edge 上显式命名 srcNode 和 dstNode 两个方向。这些表没有唯一列对，不能据此推断可写关系。重复边由成员存在性查询去重。自关联和双向授权见[关系回归](../../many_test.go)。

[独立主键和附加字段](../many.md#关联记录的附加字段)在三库用 [TestMembershipIdentity](../../many_test.go) 验证。独立主键不参与关联对唯一性判断。用独立 SQL 检查保留、移除、再加入、租户和回滚后的标识及优先级。SQLite 的 WITHOUT ROWID 与降序 INTEGER 主键需要显式默认值，不能作为自动行号处理。

[多集合关联编辑](22-compatibility.md#多集合关联编辑)复用同一套成员替换。读取加锁主键时复用单列查询，保留时间与字节值的转换。相同集合也要先检查可见范围和原值，确认未变后才跳过写入和回调。

三库在 `TestAdminOperations/membership hook` 中以成员 1 为起点，保存 2、1、2。回调收到旧集合 1 与新集合 1、2。共三次查询和两次写入，其中一次写入由测试回调执行。回调报错时两次写入全部回滚，错误信息不对外暴露。旧集合冲突、目标不可见和重复保存都不调用回调。

[成员替换](../many.md#保存一组标签)统一使用 changes 列表，每组 1 到 200 个来源，组内主键唯一，返回保存后的成员总数。单条与多条共用授权、原集合读取、差集写入和回调。每条可用 `expectedIds` 检查原成员。三库 [TestAdminOperations](../../backend_test.go) 核对顺序、重复值、空集合、越界、陈旧编辑、并发竞争、租户和多根回滚。200 项时读取来源、原集合和目标各一次。整批新增或清空各用一条写 SQL，相同集合和冲突均无写 SQL。传入 201 个预期或目标键时不执行数据 SQL。三库临时宿主以 Chromium 编辑 200 个标签，取消最后一项后仍可重新选择。保存后独立 SQL 验证剩余 199 项。已有 201 项时拒绝打开编辑，SQL 确认原有 201 项不变。

## R04 多态目标 {#r04}

三库 · [主场景与边界已接入回归](22-compatibility.md#三库规格入口) · [配置与授权](../operations.md#多态关联)

```graphql
{ feed { subject { __typename ... on Products { name } } } }
```

- 变量 `{}`
- 预期结果　目标为商品 1 时类型 Products、名称茶。空目标为 null。
- 执行检查　只允许登记的类型分支，拒绝任意表名，分支独立授权。已核对大小写不符、缺失记录、跨租户、片段、别名、条件指令、字段拒绝和嵌套关联。查询一次执行一条数据 SQL。
- [分支筛选](../operations.md#多态关联)　核对商品嵌套分类、跨类型或条件与取反。空分支、多分支和字段未授权均在执行 SQL 前拒绝。订阅按目标记录变化更新。
- 原文与断言　[Example_queryWithUnionForPolymorphicRelationships](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1238)

上游通知表的 `subject` 只允许 `subject_type` 为 users、products 两种已登记标签。`subject_id` 与标签列均不可写。三库显式重放均保留原始结果断言，第一条 Joined 返回用户邮箱，第二条 Bought 返回商品名称。只在测试适配器中将原文片段类型名对应到自省公开的 Users 和 Products。
