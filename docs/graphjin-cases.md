# GraphJin 逐例索引

按业务操作整理 [v3.28.38 三库基线](graphjin-compatibility.md) 的 202 个 SQL 范围用例。点编号查看目标规格，点函数名可查看上游原文、变量、配置和断言。查询包括分页、关系、权限及 SDK 查询测试。读写组合包括读写权限对照、批量更新和多别名删除后的回读。自省文件测试检查宿主生成的文件。

[项目契约](spec/22-compatibility.md#项目契约验收)按 202 个函数在适用数据库上验收，共 526 次通过。以下两列写法保留上游原断言，契约差异见[逐例登记](../internal/graphjintest/contracts.tsv)。

2026-12-16 按[三库严格回放](spec/22-compatibility.md#graphjin-对照)生成结果。每格按 **原文 / 显式** 排列。通过表示整个函数的断言通过。配置表示宿主缺少对应配置，仅错表示只验证了报错，拒绝表示无预期输出的请求未被接受，跳过沿用运行条件，横线表示该库不适用。静态语法解析和编辑器校验另计。更多编译器和非 SQL 样例见[完整操作索引的生成方法](graphjin-operations.md)。

| 分组 | 用例 | PostgreSQL 通过 | MySQL 通过 | SQLite 通过 |
|---|---:|---:|---:|---:|
| [查询](#查询) | 161 | 10 / 117 | 2 / 74 | 2 / 70 |
| [突变](#突变) | 31 | 0 / 19 | 0 / 18 | 0 / 19 |
| [订阅](#订阅) | 3 | 0 / 1 | 0 / 1 | 0 / 1 |
| [读写组合](#读写组合) | 6 | 4 / 6 | 4 / 6 | 4 / 6 |
| [自省文件](#自省文件) | 1 | 1 / 1 | — | — |

## 查询

| 上游用例 | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksAddressHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L591) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksBillOfMaterials](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1293) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksCompositeFKJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L405) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksCreditCardAnalysis](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1165) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksCustomerContactDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1079) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksCustomerGeography](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1355) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksDeepCrossSchemaJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L468) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksEmployeeDepartment](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L537) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksExecutiveCompensation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1004) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksFullProductSpec](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L812) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksLargeDatasetFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L639) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksOrderWithDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L69) | 通过 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksProductCategoryHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L111) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksProductInventory](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L227) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksProductMarginAnalysis](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L890) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksPurchaseOrderChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L339) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksSalesOrderFanOut](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L166) | 失败 / 通过 | — | — |
| [R03](spec/06-relation.md#r03) · [TestAdventureWorksSalesReasonAttribution](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1225) | 失败 / 通过 | — | — |
| [R02](spec/06-relation.md#r02) · [TestAdventureWorksStoreAccountManagement](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L756) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksTopSalesperson](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L697) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksVendorSupplyChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L948) | 失败 / 通过 | — | — |
| [R01](spec/06-relation.md#r01) · [TestAdventureWorksWorkOrderRouting](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L280) | 失败 / 通过 | — | — |
| [H05](spec/19-permission.md#h05) · [TestAnalyticsMode_ImplicitPartitionFromCreatedAt](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L69) | 仅错 / 仅错 | 跳过 / 跳过 | 跳过 / 跳过 |
| [H05](spec/19-permission.md#h05) · [TestAnalyticsMode_PartitionNoneConfigAllowsUnfiltered](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L108) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [H05](spec/19-permission.md#h05) · [TestAnalyticsMode_PartitionRequiredNoFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L29) | 仅错 / 仅错 | 跳过 / 跳过 | 跳过 / 跳过 |
| [H05](spec/19-permission.md#h05) · [TestAnalyticsMode_PartitionSuppliedSucceeds](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L47) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [H05](spec/19-permission.md#h05) · [TestAnalyticsMode_UnrestrictedBypassesImplicitTemporal](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L87) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [TestAnalyticsMode_CustomDefaultLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L50) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [TestAnalyticsMode_ExplicitFalseReturns20](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L38) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [TestAnalyticsMode_OffNestedHasImplicitLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L62) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [TestAnalyticsMode_OffReturns20](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L26) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [TestAnalyticsMode_OnReturnsAll](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L90) | 通过 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [TestAnalyticsMode_PerDBOverride](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L147) | 跳过 / 跳过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [A01](spec/08-aggregate.md#a01) · [TestAnalyticsMode_SingleAggregateQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L110) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [B03](spec/11-array.md#b03) · [TestQueryParentAndChildrenViaArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L12) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [B03](spec/11-array.md#b03) · [TestVeryComplexQueryWithArrayColumns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L127) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R01](spec/06-relation.md#r01) · [TestCompositeFKAllRowsMatch](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L90) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R01](spec/06-relation.md#r01) · [TestCompositeFKJoinOrderItemToVariant](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L17) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R02](spec/06-relation.md#r02) · [TestCompositeFKReverseJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_fk_test.go#L157) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q04](spec/02-query.md#q04) · [TestCompositePKFilterWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L101) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q04](spec/02-query.md#q04) · [TestCompositePKLookup](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L15) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [Q04](spec/02-query.md#q04) · [TestCompositePKOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L61) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H04](spec/19-permission.md#h04) · [TestAPQ](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L55) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [H04](spec/19-permission.md#h04) · [TestAllowList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L92) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [H04](spec/19-permission.md#h04) · [TestAllowListWithNamespace](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L161) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H06](spec/19-permission.md#h06) · [TestConfigReuse](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L326) | 通过 / 通过 | 通过 / 通过 | 通过 / 通过 |
| [I01](spec/20-introspection.md#i01) · [TestEnableSchema](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L273) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [H06](spec/19-permission.md#h06) · [TestParallelRuns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L376) | 通过 / 通过 | 通过 / 通过 | 通过 / 通过 |
| [P03](spec/05-pagination.md#p03) · [TestCursorPageAndCursorAreReadTogether](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/cursor_page_read_test.go#L22) | 跳过 / 跳过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [G01](spec/13-geo.md#g01) · [Example_queryWithGeoContains](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/geo_test.go#L46) | 失败 / 通过 | 失败 / 通过 | 跳过 / 跳过 |
| [G01](spec/13-geo.md#g01) · [Example_queryWithGeoFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/geo_test.go#L10) | 失败 / 通过 | 失败 / 通过 | 跳过 / 跳过 |
| [J04](spec/10-json.md#j04) · [Example_queryJSONKeyAggregate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L173) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [J03](spec/10-json.md#j03) · [Example_queryJSONKeyCursorPagination](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L94) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [J02](spec/10-json.md#j02) · [Example_queryJSONKeyNullAndListVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L274) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [J02](spec/10-json.md#j02) · [Example_queryJSONKeyNumericFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L44) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [J02](spec/10-json.md#j02) · [Example_queryJSONKeyNumericListFilters](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L199) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [J03](spec/10-json.md#j03) · [Example_queryJSONKeyOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L69) | 失败 / 通过 | 跳过 / 跳过 | 跳过 / 跳过 |
| [J03](spec/10-json.md#j03) · [Example_queryJSONKeyOrderByRejectsBadKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L148) | 失败 / 失败 | 跳过 / 跳过 | 跳过 / 跳过 |
| [P01](spec/05-pagination.md#p01) · [Example_queryWithLimitOffsetVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/limit_variable_test.go#L12) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P01](spec/05-pagination.md#p01) · [Example_queryWithLimitVariableCappedAtDefaultLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/limit_variable_test.go#L36) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F01](spec/03-filter.md#f01) · [Example_queryMultiOperatorRange](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/multi_operator_filter_test.go#L10) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [X01](spec/09-function.md#x01) · [Example_queryWithFunctionAndDirectives](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L450) | 失败 / 失败 | — | — |
| [X01](spec/09-function.md#x01) · [Example_queryWithFunctionFields](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L140) | 失败 / 失败 | — | — |
| [X01](spec/09-function.md#x01) · [Example_queryWithFunctionFieldsArgList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L174) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturingTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L208) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturingTablesWithArgs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L238) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturingTablesWithNamedArgs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L270) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturingUserDefinedTypes](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L302) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturningSetofTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L363) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturningTableBlockedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L424) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturningTableLike](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L332) | 失败 / 失败 | — | — |
| [X03](spec/09-function.md#x03) · [Example_queryWithFunctionReturningTableRow](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L394) | 失败 / 失败 | — | — |
| [P01](spec/05-pagination.md#p01) · [Example_queryWithVariableLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L482) | 失败 / 通过 | — | — |
| [B01](spec/11-array.md#b01) · [Example_queryWithWhereInWithStaticArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L49) | 失败 / 通过 | — | — |
| [B01](spec/11-array.md#b01) · [Example_queryWithWhereInWithStaticNumericArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L111) | 失败 / 通过 | — | — |
| [B01](spec/11-array.md#b01) · [Example_queryWithWhereInWithVariableArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L16) | 失败 / 通过 | — | — |
| [B01](spec/11-array.md#b01) · [Example_queryWithWhereInWithVariableNumericArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L78) | 失败 / 通过 | — | — |
| [Q05](spec/02-query.md#q05) · [TestMutiSchema](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L509) | 失败 / 通过 | — | — |
| [Q02](spec/02-query.md#q02) · [Example_query](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L18) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H01](spec/19-permission.md#h01) · [Example_queryBlockWithGraphQLRoles](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2179) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [H01](spec/19-permission.md#h01) · [Example_queryBlockWithRoles](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2139) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [Q01](spec/02-query.md#q01) · [Example_queryByID](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L607) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [S01](spec/12-search.md#s01) · [Example_queryBySearch](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L635) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R01](spec/06-relation.md#r01) · [Example_queryChildrenWithParent](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L699) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [X03](spec/09-function.md#x03) · [Example_queryFunctionWithJsonbParam](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2313) | 拒绝 / 拒绝 | 拒绝 / 拒绝 | 拒绝 / 拒绝 |
| [Q06](spec/02-query.md#q06) · [Example_queryInTransaction](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L57) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [J02](spec/10-json.md#j02) · [Example_queryJSONPathOperations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L96) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [J02](spec/10-json.md#j02) · [Example_queryJSONPathOperationsAlternativeSyntax](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L129) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R03](spec/06-relation.md#r03) · [Example_queryManyToManyViaJoinTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L726) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R03](spec/06-relation.md#r03) · [Example_queryManyToManyViaJoinTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L755) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R03](spec/06-relation.md#r03) · [Example_queryManyToManyViaJoinTable3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L782) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [R02](spec/06-relation.md#r02) · [Example_queryParentsWithChildren](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L672) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q05](spec/02-query.md#q05) · [Example_queryViewByID](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1910) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [D02](spec/17-directive.md#d02) · [Example_queryWithAddAndRemoveDirective1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1444) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [D02](spec/17-directive.md#d02) · [Example_queryWithAddAndRemoveDirective2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1472) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [A01](spec/08-aggregate.md#a01) · [Example_queryWithAggregation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L818) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [A02](spec/08-aggregate.md#a02) · [Example_queryWithAggregationBlockedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L919) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [A02](spec/08-aggregate.md#a02) · [Example_queryWithAggregationOrderedByAggregate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L880) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q02](spec/02-query.md#q02) · [Example_queryWithAlternateFieldNames](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L581) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P02](spec/05-pagination.md#p02) · [Example_queryWithBackwardCompatibleCursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2492) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q02](spec/02-query.md#q02) · [Example_queryWithCamelToSnakeCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2217) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F05](spec/03-filter.md#f05) · [Example_queryWithConditionOnRelatedRows](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L558) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P02](spec/05-pagination.md#p02) · [Example_queryWithCursorPagination1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1636) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P02](spec/05-pagination.md#p02) · [Example_queryWithCursorPagination2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1692) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P02](spec/05-pagination.md#p02) · [Example_queryWithCursorShortLastPage](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1803) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [O01](spec/04-order.md#o01) · [Example_queryWithDynamicOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L191) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [X01](spec/09-function.md#x01) · [Example_queryWithExprBare](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2680) | 失败 / 通过 | 失败 / 通过 | 跳过 / 跳过 |
| [X01](spec/09-function.md#x01) · [Example_queryWithExprMul](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2642) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [X02](spec/09-function.md#x02) · [Example_queryWithExprRelatedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2720) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [X01](spec/09-function.md#x01) · [Example_queryWithExprRoleAllowlist](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2782) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [V02](spec/18-variable.md#v02) · [Example_queryWithFragments1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1131) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [V02](spec/18-variable.md#v02) · [Example_queryWithFragments2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1166) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [V02](spec/18-variable.md#v02) · [Example_queryWithFragments3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1202) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [X01](spec/09-function.md#x01) · [Example_queryWithFunctionsBlocked](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L949) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [X01](spec/09-function.md#x01) · [Example_queryWithFunctionsWithWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L979) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [A01](spec/08-aggregate.md#a01) · [Example_queryWithGlobalAggBrokenMdFix](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2827) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [A01](spec/08-aggregate.md#a01) · [Example_queryWithHasuraCompatibleAggregation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L841) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [A03](spec/08-aggregate.md#a03) · [Example_queryWithLimitOffsetOrderByDistinctAndWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L338) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q03](spec/02-query.md#q03) · [Example_queryWithMultipleTopLevelTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1095) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [P03](spec/05-pagination.md#p03) · [Example_queryWithNamedCursorInvalidVariable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2462) | 仅错 / 仅错 | 仅错 / 仅错 | 仅错 / 仅错 |
| [P03](spec/05-pagination.md#p03) · [Example_queryWithNamedCursorPagination](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2338) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P03](spec/05-pagination.md#p03) · [Example_queryWithNamedCursorPaginationMultiplePages](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2396) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P04](spec/05-pagination.md#p04) · [Example_queryWithNestedIndependentCursors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2548) | 失败 / 通过 | 失败 / 通过 | 跳过 / 跳过 |
| [O02](spec/04-order.md#o02) · [Example_queryWithNestedOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L279) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F04](spec/03-filter.md#f04) · [Example_queryWithNullLiteralFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2749) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [O01](spec/04-order.md#o01) · [Example_queryWithOrderByList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L308) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [T01](spec/07-recursive.md#t01) · [Example_queryWithRecursiveRelationship1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2001) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [T01](spec/07-recursive.md#t01) · [Example_queryWithRecursiveRelationship2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2039) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [T02](spec/07-recursive.md#t02) · [Example_queryWithRecursiveRelationshipAndAggregations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2072) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [F05](spec/03-filter.md#f05) · [Example_queryWithSeveralConditionsOnRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L533) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [D01](spec/17-directive.md#d01) · [Example_queryWithSkipAndIncludeDirective1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1319) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [D01](spec/17-directive.md#d01) · [Example_queryWithSkipAndIncludeDirective2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1347) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [D01](spec/17-directive.md#d01) · [Example_queryWithSkipAndIncludeDirective3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1376) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [D01](spec/17-directive.md#d01) · [Example_queryWithSkipAndIncludeDirective4](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1414) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [D01](spec/17-directive.md#d01) · [Example_queryWithSkipAndIncludeIfArg](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1291) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [D02](spec/17-directive.md#d02) · [Example_queryWithSkippingAuthRequiredSelectors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2111) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [Q05](spec/02-query.md#q05) · [Example_queryWithSyntheticTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1008) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [Q02](spec/02-query.md#q02) · [Example_queryWithTypename](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2287) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [R04](spec/06-relation.md#r04) · [Example_queryWithUnionForPolymorphicRelationships](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1238) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H01](spec/19-permission.md#h01) · [Example_queryWithUser](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L163) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [V01](spec/18-variable.md#v01) · [Example_queryWithVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1041) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [V01](spec/18-variable.md#v01) · [Example_queryWithVariablesDefaultValue](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1069) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [Q05](spec/02-query.md#q05) · [Example_queryWithView](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1960) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F01](spec/03-filter.md#f01) · [Example_queryWithWhere1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L377) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F02](spec/03-filter.md#f02) · [Example_queryWithWhereGreaterThanOrLesserThan](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L471) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [J02](spec/10-json.md#j02) · [Example_queryWithWhereHasAnyKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2259) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F03](spec/03-filter.md#f03) · [Example_queryWithWhereIn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L411) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F04](spec/03-filter.md#f04) · [Example_queryWithWhereNotIsNullAndGreaterThan](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L438) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F05](spec/03-filter.md#f05) · [Example_queryWithWhereOnRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L504) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [J01](spec/10-json.md#j01) · [TestQueryWithJsonColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1861) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [C01](spec/21-cms.md#c01) · [TestResultNamingGaps](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2944) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [P01](spec/05-pagination.md#p01) · [TestResultTruncatedRoots](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L3018) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [A02](spec/08-aggregate.md#a02) · [TestStage3_DistinctAggregateNestedJoinThroughNonDistinctColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2881) | 仅错 / 仅错 | 仅错 / 仅错 | 仅错 / 仅错 |
| [H01](spec/19-permission.md#h01) · [Example_queryUnionRolesFirstModeUnchanged](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L71) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H01](spec/19-permission.md#h01) · [Example_queryUnionRolesMergesRules](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L36) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H01](spec/19-permission.md#h01) · [Example_queryUnionRolesWithGraphQLRolesQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L142) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H01](spec/19-permission.md#h01) · [Example_queryUnionRolesWithSQLRolesQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L178) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H01](spec/19-permission.md#h01) · [Example_queryWithGroupsFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L95) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H02](spec/19-permission.md#h02) · [Example_queryWithRowRulesCarriedToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/source_grants_test.go#L84) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H02](spec/19-permission.md#h02) · [Example_queryWithSourceAccessGrants](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/source_grants_test.go#L11) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [F03](spec/03-filter.md#f03) · [Example_queryWithWhereInTextVariable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/where_in_text_test.go#L14) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |

## 突变

| 上游用例 | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| [B03](spec/11-array.md#b03) · [TestInsertIntoTableAndConnectToRelatedTableWithArrayColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/array_test.go#L72) | 失败 / 通过 | 失败 / 通过 | 跳过 / 跳过 |
| [M01](spec/14-mutation.md#m01) · [Example_insert](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L17) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M01](spec/14-mutation.md#m01) · [Example_insertBulk](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L461) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M01](spec/14-mutation.md#m01) · [Example_insertInlineBulk](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L374) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M02](spec/14-mutation.md#m02) · [Example_insertInlineWithValidation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L331) | 拒绝 / 拒绝 | 拒绝 / 拒绝 | 拒绝 / 拒绝 |
| [N02](spec/15-nested-mutation.md#n02) · [Example_insertIntoMultipleRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L504) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [N03](spec/15-nested-mutation.md#n03) · [Example_insertIntoRecursiveRelationship](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L852) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [N03](spec/15-nested-mutation.md#n03) · [Example_insertIntoRecursiveRelationshipAndConnectTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L895) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [N03](spec/15-nested-mutation.md#n03) · [Example_insertIntoRecursiveRelationshipAndConnectTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L937) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [N01](spec/15-nested-mutation.md#n01) · [Example_insertIntoTableAndConnectToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L757) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [N02](spec/15-nested-mutation.md#n02) · [Example_insertIntoTableAndRelatedTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L573) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [N02](spec/15-nested-mutation.md#n02) · [Example_insertIntoTableAndRelatedTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L634) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [N02](spec/15-nested-mutation.md#n02) · [Example_insertIntoTableBulkInsertIntoRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L682) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M01](spec/14-mutation.md#m01) · [Example_insertWithCamelToSnakeCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L801) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M02](spec/14-mutation.md#m02) · [Example_insertWithPresets](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L410) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M01](spec/14-mutation.md#m01) · [Example_insertWithTransaction](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L282) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [H04](spec/19-permission.md#h04) · [TestAllowListWithMutations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L1005) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M06](spec/14-mutation.md#m06) · [TestInsertOnConflictGetHandlesConcurrentSQLiteWinner](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L227) | 跳过 / 跳过 | 跳过 / 跳过 | 失败 / 通过 |
| [M06](spec/14-mutation.md#m06) · [TestInsertOnConflictGetPreservesUnrelatedConstraintErrors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L135) | 仅错 / 仅错 | 跳过 / 跳过 | 仅错 / 仅错 |
| [M06](spec/14-mutation.md#m06) · [TestInsertOnConflictGetRetriesPostgresStatementSnapshotRace](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L156) | 失败 / 失败 | 跳过 / 跳过 | 跳过 / 跳过 |
| [M06](spec/14-mutation.md#m06) · [TestInsertOnConflictGetReturnsStoredRowUnchanged](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L57) | 失败 / 通过 | 跳过 / 跳过 | 失败 / 通过 |
| [J05](spec/10-json.md#j05) · [Example_updateJSONColumnMerge](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/json_key_order_test.go#L232) | 失败 / 失败 | 跳过 / 跳过 | 跳过 / 跳过 |
| [M04](spec/14-mutation.md#m04) · [TestWritableDB_MutationsAllowed](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L228) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [B02](spec/11-array.md#b02) · [Example_setArrayColumnToEmpty](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L264) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [B02](spec/11-array.md#b02) · [Example_setArrayColumnToValue](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L234) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M03](spec/14-mutation.md#m03) · [Example_update](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L61) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [N04](spec/15-nested-mutation.md#n04) · [Example_updateMultipleRelatedTables1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L98) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [N01](spec/15-nested-mutation.md#n01) · [Example_updateTableAndConnectToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L147) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [N04](spec/15-nested-mutation.md#n04) · [Example_updateTableAndRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L191) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [M09](spec/14-mutation.md#m09) · [TestMultiAliasUpdate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L294) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [M09](spec/14-mutation.md#m09) · [TestMultiAliasUpdateThreeRoots](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L359) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |

## 订阅

| 上游用例 | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| [L01](spec/16-subscription.md#l01) · [Example_subscription](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L40) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |
| [L02](spec/16-subscription.md#l02) · [Example_subscriptionWithCursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L95) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [L03](spec/16-subscription.md#l03) · [TestSubscription](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L229) | 失败 / 失败 | 失败 / 失败 | 失败 / 失败 |

## 读写组合

| 上游用例 | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| [H03](spec/19-permission.md#h03) · [TestReadOnlyDB_AnonRole](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L201) | 通过 / 通过 | 通过 / 通过 | 通过 / 通过 |
| [H03](spec/19-permission.md#h03) · [TestReadOnlyDB_NoRolesNoTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L139) | 通过 / 通过 | 通过 / 通过 | 通过 / 通过 |
| [H03](spec/19-permission.md#h03) · [TestReadOnlyDB_RolesButNoTableConfig](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L167) | 通过 / 通过 | 通过 / 通过 | 通过 / 通过 |
| [H03](spec/19-permission.md#h03) · [TestReadOnlyDB_WithRolesAndTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L102) | 通过 / 通过 | 通过 / 通过 | 通过 / 通过 |
| [M07](spec/14-mutation.md#m07) · [TestBulkUpdateMatchesRowsByPrimaryKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L490) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |
| [M08](spec/14-mutation.md#m08) · [TestMultiAliasDelete](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L422) | 失败 / 通过 | 失败 / 通过 | 失败 / 通过 |

## 自省文件

| 上游用例 | PostgreSQL | MySQL | SQLite |
|---|---|---|---|
| [I01](spec/20-introspection.md#i01) · [TestIntrospection](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/intro_test.go#L46) | 通过 / 通过 | — | — |
