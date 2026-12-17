# GraphJin 独立验收入口

对应[冻结清单](v1.md)中 332 个集成声明里单独核对的 57 个。以下记录上游预期、项目取舍和验证位置。测试名指向项目代码，执行结果见[分组记录](22-compatibility.md)和 v1 批次记录。登记本身不授予通过状态，禁止将这些行累加到 526 次 SQL 验收。其余 73 个排除项的文件、函数和逐项原因由 coverage.tsv 保留。

## 宿主、目录及策略

| 上游声明 | 上游预期 | 项目契约、依据及验证入口 |
|---|---|---|
| TestAdventureWorksDiscovery | 跨五个模式发现五张代表表 | TestAdventureWorksDiscovery 对照 information_schema 全部物理表及所属模式，另查六张代表表 |
| TestAdventureWorksSetup | 订单明细超过十万行 | adventureworks.py 的 observe 固定为 121317 行，少一行也拒绝 |
| TestCombinedCacheInvalidationSources | 多来源变更使缓存失效 | TestServiceCombinedSources 核对数据库、文件和远程来源变化 |
| TestCatalogGraphQLControlMutationHelpersIntegration | 预览后按修订应用配置 | TestWorkspaceVersions 绑定操作者、版本和候选摘要，应用不再传正文 |
| TestCatalogGraphQLDiscoveryIntegration | 按类型搜索并读取详情 | TestWorkspaceVersions、TestCatalogSearch 核对工作区授权、相关度及表列详情。工作流目录另验 |
| TestCatalogGraphQLWorkflowMutationIntegration | 工作流目录、源码、执行与生命周期 | CMS content.spec.ts 的流程目录、配置和回滚验证业务示例。通用源码登记、脚本哈希、原脚本执行和目录修订尚无等价证据，保留差异 |
| TestCodeSQLServiceLiveIndexAndWatch | 文件改动触发代码索引更新 | TestLiveCodeIndex 使用隔离目录及监听器验证更新 |
| TestMetadataGraphLiveLinksCodeSQLRefs | 元数据引用实时链接到代码 | TestLiveCodeIndex 的 checkCatalogLinks 验证引用 |
| TestConfigRoleManagement | 添加及移除角色表授权 | TestCasbinPolicy 验证授权和撤销后的实际访问，策略由宿主管理 |
| TestDisableProdSecurity | 生产拒绝未知文档，关闭限制后同名查询返回单对象 | checkDocumentNamespaces 对三处调用分别核对登记限制下零 SQL、未限制时单条列表及独立 SQL。两种配置均保留策略 |
| TestReadInConfigWithEnvVars | YAML 文件继承覆盖，环境变量断言已注释 | 排除上游配置加载器。项目由宿主传入 Go Config，不定义 YAML 继承或上游环境变量优先级 |
| TestDiscovery | 发现表、估算行数、缓存及库名 | TestWorkspaceVersions、TestWorkspaceComposition 只列已发布来源，静态快照无实时行数，撤权后拒绝 |
| TestMockDB | 无连接模拟 DDL 并检查嵌套用户和商品非空 | checkQueryRelations 以三库实际记录代替模拟器，核对四个用户、全部商品、空列表、空邮箱和单次 SQL。模拟器模式排除 |
| TestWorkflowRESTExecuteGraphQLWithGetVariables | GET 工作流参数传入查询 | TestWorkflowVariables 用公开 GraphQL 操作执行变量并对照 SQL，排除上游 REST 包装 |
| TestWorkflowRESTExecuteGraphQLWithPostVariables | POST 工作流参数传入查询 | TestWorkflowVariables 核对请求体变量和商品列表，沿用统一 GraphQL 入口 |

## 网关

上游用 MongoDB 承载 events。项目在 MySQL 验证第三个来源的路由、连接和并发，MongoDB 方言不在范围。TestMultiDBDashboard 以独立 SQL 确认每个返回列表的顺序和值，以分页观察器验证并行执行。

| 上游声明 | 上游预期 | 项目契约、依据及验证入口 |
|---|---|---|
| Example_multiDBCacheKeyIsolation | 不同库的计划隔离 | TestMultiDBDashboard 同名 Latest 在三库切换后回到首库 |
| Example_multiDBConfigValidation | 三来源类型 | TestMultiDBDashboard 组合三种实际驱动，拒绝重名与跨方言非法操作符 |
| Example_multiDBConnectionPool | 各库可用 | TestMultiDBDashboard 同时持有三个单连接池的连接并逐个 Ping |
| Example_multiDBInit | 初始化三个库 | TestMultiDBDashboard 建三份独立引擎并组合自省 |
| Example_multiDBParallelQueryThreeDatabases | 并发三根查询 | TestMultiDBDashboard 的 FullDashboard 三根各一页 |
| Example_multiDBParallelQueryTwoDatabases | 并发双根查询 | TestMultiDBDashboard 的 DashboardData 两根互等 |
| Example_multiDBParallelQueryWithVariables | 按变量限制两来源 | TestMultiDBDashboard 的 FilteredDashboard 交换两个 limit |
| Example_multiDBQueryPostgres | 读取用户详情 | TestMultiDBDashboard 对照 PostgreSQL 的姓名和邮箱 |
| Example_multiDBQuerySQLite | 读取审计详情 | TestMultiDBDashboard 对照 SQLite 的操作和实体类型 |
| Example_multiDBTableMapping | 表路由到指定来源 | TestMultiDBDashboard 每库只建指定表，核对 users、auditLogs、events |

## 文件与远程投影

| 上游声明 | 上游预期 | 项目契约、依据及验证入口 |
|---|---|---|
| TestFilesystemTableFieldAliases | 文件字段别名 | checkFileRoots 核对别名和内容 |
| TestFilesystemUnknownColumnErrors | 未知列报错 | checkFileRoots 在文档校验时拒绝未公开列 |
| TestMixedRootDBPlusFilesystemContent | 混合文件与表查询 | checkFileRoots 核对两个根及文件正文 |
| TestOpenAPIRowJoinWhereNullsNonMatchingObject | 筛选失配的关联为空 | checkOpenAPI 保留父行，单值关联为 null |
| TestOpenAPITimeoutReturnsHTTPPartialDataAndError | 超时保留局部结果 | checkOpenAPI 经 HTTP 核对用户结果、远程空值、错误及路径 |
| TestOpenAPIWhereOrderAndPagingAreApplied | 远程过滤、排序、分页 | checkOpenAPI 按 alerts 结果核对顺序和窗口 |
| Example_queryWithOpenAPIJoin | 付款关联 | checkOpenAPI 通过父行私有键关联，不公开内部键 |
| TestOpenAPIJoinTablePublishesItsColumns | 发现关联列 | checkOpenAPI 核对 payment 子字段 desc、amount 类型和 where，禁止额外顶层入口 |
| Example_queryWithOpenAPITextResponse | 纯文本响应 | checkOpenAPI 按原样核对文本 |
| Example_queryMixedRootDBPlusOpenAPI | SQL 与远程并列 | checkOpenAPI 在同一响应核对两根 |
| Example_queryWithOpenAPITopLevel | 远程顶层查询 | checkOpenAPI 核对远程返回内容 |
| Example_queryWithOpenAPITopLevelAliases | 顶层别名 | checkOpenAPI 核对别名投影 |
| Example_queryWithRemoteAPIJoin | 远程对象关联 | checkRemoteJoin 核对实际父子对应 |
| Example_queryWithRemoteAPIJoinAliases | 远程关联别名 | checkRemoteJoin 核对响应键和子字段 |

## 迁移扩展

由宿主登记版本，客户端提交预览摘要。物理约束和数据使用独立 SQL 验证，见[迁移测试](../../extensions/migrate/migrate_test.go)及[多源测试](../../extensions/migrate/sources_test.go)。

| 上游声明 | 上游预期 | 项目契约、依据及验证入口 |
|---|---|---|
| TestSchemaDiffMultiDB_CreateTablesAcrossDBs | 跨库建表 | TestMigrateSources 按来源分别预览和应用，无跨库原子承诺 |
| TestSchemaDiffMultiDB_Idempotency | 多库重复无变化 | TestMigrateSources 再次预览所有来源均为空 |
| TestSchemaDiffMultiDB_IndependentDiffs | 独立差异 | TestMigrateSources 只修改 local，其他来源无变化 |
| TestSchemaDiffMultiDB_ParseDatabaseDirective | 指令指定来源 | TestMigrateSources 用 SchemaSource 枚举限定宿主登记范围，客户端不可指定连接 |
| TestSchemaDiffMultiDB_SameTableNameDifferentDBs | 同名表隔离 | TestMigrateSources 拒绝相同快照的跨源摘要 |
| TestSchemaDiffMultiDB_SkipMongoDB | 跳过 MongoDB DDL | TestMigrateSources 自省只含登记的 SQL 来源，未登记的 mongodb 在校验时拒绝 |
| TestSchemaDiff_AddColumn | 添加列 | TestMigrate 保留旧行并核对新增列 |
| TestSchemaDiff_Blocklist | 动态排除表，上游跳过 | TestMigrate 管理范围采用白名单，拒绝越界并核对原数据 |
| TestSchemaDiff_CreateTable | 新建表 | TestMigrate 应用后读取实际表结构 |
| TestSchemaDiff_Destructive | 禁止破坏性变更时跳过删除 | TestMigrate 未获批准时拒绝整份计划，避免部分重建丢失数据 |
| TestSchemaDiff_DialectSpecific | 方言引号、自增与存储引擎 | TestMigrate 验证真实生成编号及 MySQL InnoDB，SQLite 使用 Atlas 引号 |
| TestSchemaDiff_DropTable | 删除表 | TestMigrate 经 AllowDrop 批准后核对快照 |
| TestSchemaDiff_ForeignKey | 外键约束 | TestMigrate 验证孤立行拒绝、级联删除及回滚 |
| TestSchemaDiff_Idempotency | 重复计划 | TestMigrate 再次执行空计划 |
| TestSchemaDiff_MultipleTypes | 同批创建关联表 | TestMigrate 核对两次建表及实际关联 |
| TestSchemaDiff_NotNullColumn | 非空列 | TestMigrate 核对默认值和非空约束 |
| TestSchemaDiff_SearchIndex | 方言搜索索引 | TestMigrate 对 PostgreSQL GIN 和 MySQL FULLTEXT 实际搜索，SQLite 不计同等实现 |
| TestSchemaDiff_UniqueIndex | 唯一索引 | TestMigrate 核对重复写入拒绝 |
