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
| TestCatalogGraphQLWorkflowMutationIntegration | 工作流目录、源码、执行与生命周期 | [TestWorkflowCatalog](#workflow-catalog) 三库核对原脚本、摘要、修订、权限及生命周期。CMS content.spec.ts 另验业务流程目录和回滚 |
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

## 需要复核的 15 条来源记录

固定版本的 inventory.tsv 按 source 及 column 联合定位，列号是 Go 源码的一基字节位置。文件加行号只能区分 2087 行。补列号后得到 2111 个唯一位置，原有四列逐字节不变。coverage.py 校验完整清单摘要，删除记录、改变类别、替换列号均失败。分类和位置只用于定位，不能证明执行通过。

下表均来自三库竞态专项。上游代理评分、自动改写与宿主调度不由引擎提供。分开检查其涉及的文档、实际授权、结果和写入，不把通过引擎断言计作代理本身通过。

| 来源及行列 | 项目断言 | 测试 |
|---|---|---|
| agent/eval/runner_test.go 733:36 | 上游评估禁止写入后的评分。只读模式拒绝原始删除，零 SQL 且两行原始内容不变，评分规则留在宿主 | TestServiceSavedQueryOwner/read_only |
| agent/eval/score_test.go 230:38 | 更新缺选择器时拒绝。补选择器后无权限零 SQL，有权限只更新指定租户的一条记录，直接查库核对两行 | TestAgentEvaluation |
| agent/file_key_adversarial_test.go 25:12 | 普通表的 key 命中另一租户时返回空列表，本租户命中返回指定行。两次均未读取文件或探测索引 | TestAgentEvaluation |
| 同文件 47:12、73:12 | 上游重复指定或仅通过 where 给出文件键。项目只公开 key，选择 text 读取正文，两次各打开一次，零 SQL | TestAgentEvaluation |
| 同文件 61:12 | 上游代理提示替代键。精确键未命中时引擎返回空列表，不探测目录或自动改写，不向调用者展示其他键 | TestAgentEvaluation |
| core/internal/qcode/expr_test.go 521:10 | 从上游叶节点构造嵌套乘法。13 层拒绝聚合表达式，30 层触发文档嵌套限制，均零 SQL | TestCompilerExpressions |
| core/internal/qcode/qcode_test.go 1179:35 | 无分区列时不提供 unrestricted 参数，标准校验报错，零 SQL | TestCompilerQCode/reporting |
| 同文件 1195:35 | 检出分区列后，未授权拒绝且零 SQL，授权后一次查询对照完整结果 | TestCompilerQCode/reporting |
| 同文件 1236:35 | 宿主明确关闭分区要求后正常查询货币数据 | TestCompilerQCode/reporting |
| serv/artifact_overlay_test.go 201:82、267:64 | 原始写文档在只读模式均被拒绝，无 SQL。已命名写文档在登记时即拒绝，无法取得可执行视图 | TestServiceSavedQueryOwner/read_only |
| serv/watches_test.go 2858:43、2866:38 | 已登记订阅正常读一帧并关闭。同名定义放宽为 OR 时恢复失败，宿主记录暂停原因，核对另一租户不变 | 根模块 TestWatchResume |
| tests/analytics_mode_partition_test.go 96:14 | 自省可见的 unrestricted 仍需单独授权。拒绝时零 SQL，授权时一次查询核对全部 100 行 | TestReplay/partitions，已包含于 SQL 契约 |

### 同一行的多个样本

23 行共 47 条记录。按行读取的 compilerDocuments 遇到重名立即失败。需要同一行多个文档时用 documentAt 指定列，或遍历全部样本。已核对下列三组，保留每个静态片段的原始位置。

- compiler 8 条。core/internal/graph/complete_argument_test.go 第 6 行两处非法输入均在执行前失败，第 31 行合法值另验。op_query_text_test.go 第 11、12 行各有完整文档和截取结果。登记时保留片段声明和注释，仅登记全文时拒绝单独截取的操作，见 TestReplay/keywords 和 registered_text。core/internal/psql/role_filter_complete_dialects_test.go 第 11 行两种残缺或多余输入均拒绝，TestCompilerScopes 另用合法筛选和授权结果对照 SQL。
- other-suite 9 条。serv/annotations_test.go 第 122 行占两条，见下表。其余 7 条由 TestAgentEvaluation 验证。测试逐列读取 agent/autonomy_test.go 第 99、100 行的更新、删除及对应计数。在事务内比较写前计数、写入列表、写后计数及实际行，保留其他租户和不匹配订单，最后回滚。agent/eval/method_evidence_test.go 第 27 行三个错误求和示例分别验证未知字段、别名下的逐行值及真实平均值。第 11、23 行两种上游求和文档经显式转换后均对照同一条手写 SQL。未增加自动生成计数或代理评分接口。
- other-surface 30 条。serv/control_plane_graphql_test.go 第 1452、1825、1873、1928、2027、2066、2114、2238、2256、2278、2300、2312、2332、2406、2435 行，各自包含动态调用和格式化文档字面量。同一次调用只能计一次行为。逐行判定见[控制面动态调用与文档](#control-pairs)。

### 控制面动态调用与文档 {#control-pairs}

固定上游的 [annotations_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/annotations_test.go#L122) 和 [control_plane_graphql_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/serv/control_plane_graphql_test.go#L1452) 中，以下 16 行各提取到一处动态调用和一处格式化字符串。表内列号依次为调用、字符串。保留全部 32 条来源记录，按行为核对一次。配置管理以模块为边界，按登记的来源名称和版本工作，不引入另一套上游补丁语法。

| 行号和两列 | 上游检查 | 项目预期及实际证据 |
|---|---|---|
| annotations 122 (14,50) | 原始目录不合并注释，代理详情按审批和账户呈现 | TestAgentWrites/annotation 三库核对草稿、更新、独占审批和跨账户拒绝，直接查库验证状态。代理详情合并和展示格式归宿主，未验证对等展示 |
| control_plane 1452 (15,73) | 三种配置配方按相关度首位命中，包含安全说明 | TestCatalogSearch、TestWorkspaceVersions/namespace 核对表名搜索和分页。代理配方、旧配置迁移建议不属于物理目录，排除其排名和说明 |
| 1825 (13,52) | 预览影响且不改变当前修订 | businessCoordinates 核对删除的字段和参数，发布前仍可读原列。documentPublication 核对文档变更不替换当前目录 |
| 1873 (13,52) | 应用后实际设置与预览一致 | 发布后要求目录修订与预览一致，被移除列在校验阶段拒绝，原表内容保留。上游 MCP 开关归宿主 |
| 1928 (11,70) | 拒绝不支持的 MCP 键 | 项目的输入对象不接受任意配置键。businessCoordinates 验证未知 accessMode 在预览前被拒绝 |
| 2027 (12,71) | 无密钥存储时拒绝明文秘密 | 数据源连接在宿主登记，GraphQL 不接受 connectionString。测试使用占位值确认标准校验拒绝，无预览编号。上游密钥存储模式不适用 |
| 2066 (14,73) | 单来源预览不改变生效访问设置 | TestWorkspaceComposition 核对已加载和可选来源的区别。预览和保存后来源仍只有 orders |
| 2114 (13,72) | 应用来源变更，保留未修改项 | TestWorkspaceComposition 核对新增 crm、未加载 unused、远程字段与本地关联。businessCoordinates 另用 SQL 核对同表未变列。上游表分类列表由宿主白名单和策略代替 |
| 2238 (14,73) | 拒绝非法访问模式、公开写、重复或缺失来源、错误根及冲突分类 | businessCoordinates 检查越过可写白名单、重复表、未知表、未注册策略和未声明配置字段。TestHostLimits 拒绝冲突授权。项目不发布来源根权限补丁及分类列表输入 |
| 2256 (12,71) | 缺预览编号拒绝应用 | publicationGuards 验证空编号不能发布 |
| 2278 (14,73) | 取得有效预览编号 | previewID 检查非空编号、到期时间和 64 位目录摘要，publicationGuards 验证过期、跨人和重载后失效 |
| 2300 (11,70) | 候选正文不匹配时拒绝 | 服务端按指定版本重建候选。publicationGuards 使用其他正文的预览编号发布失败 |
| 2312 (11,70) | 拒绝未知预览 | 另一工作区的编号在本实例无记录。拒绝后再次读取已发布版本，确认未推进 |
| 2332 (12,71) | 无效预览产生脱敏失败事件 | configEvents 严格比较查询和订阅中的操作、错误数、变更数和空版本，拒绝读取正文和操作者，撤权后终止 |
| 2406 (14,73)、2435 (13,72) | 辅助函数先预览再提交 | 项目以保存、预览、发布为单一路径。businessCoordinates 另验证撤权期间无法提交，授权恢复后同一有效预览可发布，独立 SQL 核对数据 |

上述 admin 子测试见 [工作区](../../extensions/console/workspace_test.go)、[事件](../../extensions/console/events_test.go)和[注册文档](../../extensions/console/schema_stream_test.go)。网关组合测试使用两个独立 SQLite 来源。通用管理语义与项目差异分别登记，未将上游专有宿主能力记为通过。

## 编译器文档和关系查询 {#compiler-documents}

按 inventory.tsv 的文件、行和列复核 127 个来源位置，包括 58 个 graph、11 个 psql 文档、11 个语料位置及 47 个 psql 查询。下表路径相对 core，graph、psql、qcode 位于 internal 下，Go 文件省略 _test.go。计数包括重复、错误输入、期望值和生成器。它们不等于 127 个独立 SQL 成功结果。保留固定上游文本，仅在测试中按自省替换字段和类型。

| 来源与位置数 | 上游预期 | 项目断言与入口 |
|---|---|---|
| corpus/1、8 和 qcode/corpus/001.gql · 3 | 范围、降序、按价格去重或投影所有者 | query_relations 在 [20,28) 边界与同价行中逐项检查。去重选最小主键，未去重保留三行及 picture 空值 |
| corpus/2–4 和 qcode/corpus/002、003.gql · 5 | OR、AND、对象及列表条件 | query_relations 对照独立条件 SQL。前三对语料各自核对原文一致后共用数据断言 |
| corpus/5–6 · 2 | product 单条，允许 id 和 where 并用 | 只发布 products。有附加条件时主键并入 where，否则用 id。按价格命中、未命中及删除前后严格核对一项列表或空列表 |
| corpus/7 · 1 | 搜索 Imperial | query_relations 对照独立 SQL 的两行顺序，撤权后零 SQL |
| graph/parse · 3 | 大写 AND、片段重复选择、保留字字符串 | query_relations 使用 and、Users 和公开列名，核对 __typename 及全部投影。documents 把 fragment 当普通字符串 |
| graph/lex · 9 | 字符串转义、词法错误、内部存储复用 | documents 核对嵌入订阅的完整文本、反斜杠、控制字符、Unicode、普通字符串与数据库原值。非法点号与小数在 SQL 前拒绝。上游词法器的指针共享不属于公开接口 |
| graph/bom 和 psql/bom_dialects、string_escape_dialects · 7 | 忽略标记、解码转义 | documents/source_unicode 区分文档标记与字符串里的原始字符，对照绑定值、SQL 与行 |
| graph/fragment_forward 和 psql/fragment_forward_dialects · 14 | 前向、共享引用、循环、缺失及上下文名 | documents/fragments 核对等价 SQL、参数及拒绝。keywords 核对字段和操作名，拒绝无类型变量。生成链由 TestFragmentBudgets 双向验证，22 层通过，23、100、101、3000 层或循环拒绝，错误不超过 256 字节 |
| graph/contextual_names 和 psql/contextual_names_dialects · 6 | 关键字可作名称，大写 TRUE 可解析为布尔 | keywords 按公开列和别名核对大小写、标识符引用及片段名。拒绝将枚举或布尔当字符串、用 TRUE 代替 true、以 on 命名片段 |
| graph/complete_argument · 3 | 完整消费参数 | keywords 对照有效记录，两个多余输入均语法报错且零 SQL |
| graph/variable_default 和 psql/variable_default_dialects、variable_default_storage · 3 | 默认值及其存储独立 | documents 验证默认值、覆盖值与重复执行。拒绝未使用的变量，列表通过实际过滤条件消费 |
| graph/op_query_text · 7 | 截取单操作文本 | registered_text 保留完整登记文档，逐字节比较注释与片段 |
| graph/utils · 17 | 快速识别操作头 | TestCompilerOperationHeaders 解析类型和名称，在 SQLite 核对具名选择与纯注释拒绝。未将操作头识别当成完整业务执行 |
| psql/query · 47 | 隐式表名、关系、条件、合成表、分区及聚合 | query_relations 分别核对直接查询 34、集合 7、授权与分区 2。aggregate_forms 单独以分组 SQL 核对 745、775、786、797 行的去重、计数、多指标与过滤 |

## 条件、权限和分页 {#compiler-predicates}

本批核对 121 个 compiler 位置。表中路径仍相对 core/internal，省略 _test.go。与[首批 127 个位置](#compiler-documents)按文件、行、列核对，无交集。累计 248/702，其余 454 个尚待本轮复核。计数只表示来源核对进度，SQL 通过数另计。

| 来源与位置数 | 上游预期 | 项目断言与入口 |
|---|---|---|
| qcode/where_auth、where_contract · 24 | 限制筛选列、嵌套条件和列引用，支持多种空值写法 | TestCompilerPredicates 对照关联 SQL、字段拒绝和更新后持久值。空值统一用 isNull。聚合对象不能当标量，核对错误位置、提示与分两步查询的结果 |
| qcode/orderby_auth、analytics_auth · 26 | 限制排序、去重和窗口引用。部分配置排序免于列检查 | TestCompilerPredicates 与 column_policy 对照关联排序及聚合别名。登记文档仍检查实际列，未公开列在校验阶段拒绝，禁用列按权限拒绝，两者均零 SQL |
| qcode/role_filter、psql/role_filter_complete_dialects · 18 | 拒绝无效配置及多余输入 | TestCompilerScopes 通过公开 where 校验原始片段。宿主以 Grant 授权，非法条件读写拒绝且存量不变。空候选集合按无可见行返回空列表 |
| qcode/role_union、role_union_internal · 7 | 合并多个角色的列和行规则 | TestCompilerUnionRole 只合并能覆盖当前字段的条件，与手写 OR 对照。另查排序、筛选和聚合的列授权 |
| psql/multi_operator_filter、qcode/multi_operator_filter · 18 | 同一字段多个操作等价于显式合取，更新保留完整路径 | range_pairs 比较七对文档，关联条件须落在同一子行。windows 验证先过滤后计算。range_predicates 分别拒绝受限列、未知操作和嵌入聚合，均无数据且零 SQL。range_update 与 range_nested 对照 100 行商品、嵌套评论和语句数 |
| qcode/expr · 15 | 数值表达式、关系路径、别名、全局聚合及缓存 | TestCompilerExpressions、aggregate_path、aggregate_forms、column_policy 分别核对聚合 SQL、跨表路径及反向拒绝、条件分支和列权限。插入后保持旧修订再切换修订验证刷新。521 行是另计的 review-fixture |
| qcode/orderby_agg、psql/orderby_agg · 6 | 排序保留分组、提升隐式聚合或引用未投影指标 | aggregate_forms 以租户范围内的分组和普通排序 SQL 校验全部结果。psql 第 132、145 行只验证 SQL Server 方言，第 161 行只验证 Oracle 方言，均属 other-surface，不计入三库 |
| qcode/limit_set、qcode/limit_variable_mysql、psql/limit_variable_mysql · 7 | 分辨默认与显式页长，限制变量页长，MySQL 拒绝分页订阅变量 | compiler_pages 从受测实例自省生成声明。无游标的 first 改用 limit。三库统一支持订阅分页，按当前权限筛选后应用订阅时的变量。详见[分页与订阅](05-pagination.md#p01) |

## 外键与数据源权限 {#compiler-sources}

本批在 core 下核对 95 个 compiler 位置。以下文件省略 _test.go。累计 343/702 个位置，剩余 359 个。动态调用与规则字符串单列说明，不能给它们登记独立查询通过。

| 来源与位置数 | 上游预期 | 项目断言与入口 |
|---|---|---|
| internal/qcode/qcode · 7 | 36、59 检查列权限，90、104 插入，325、342 非法输入，474 片段 | TestCompilerQCode/inputs 按公开名与主键列表执行，拒绝受限列，不允许插入后通过响应泄露。独立 SQL 比较生成键、实际写入和行数。非法文档拒绝且零 SQL |
| 同文件 · 9 | 135、153、173、194 区分外键值与目标条件，259、272、301 测名称冲突和多外键，210、228 拒绝 where 变量 | foreign_keys 核对 SQL 实际访问的表和列权限。项目只要自省给出输入类型便接受条件变量。订阅按原条件返回编号 6、空列表、编号 7，取消后关闭 |
| 同文件 · 3 | 370、398、425 不同拆分的片段 | TestReplay/documents/user_fragments 按公开类型和字段合并，投影、顺序和 SQL 一致 |
| 同文件 · 18 | 453 及 547–1481 的 compiler 记录测试去重、聚簇、排序、分区及警告 | reporting 用主键补序、逐页核对 20、1、0 行，分析查询缺少必要分区时拒绝。未引入数据库警告或自动追加日期。1179、1195、1236 另属 review-fixture。855、897、1292、1333、1369、1411、1447 是 Snowflake 特定行为，另属 other-surface。均用本项目分区规则对照，不代表支持 Snowflake |
| source_access_related · 28 | 23 个查询，73 为调用入口，100、217 为账户和邮箱规则，152、227 比较生成的过滤文本 | TestRelatedSourceRules 复用上游数据，检查不同父表取交集、同一父表多条外键取并集。独立 JOIN 核对冲突记录，另查未关联的 notes。按 H01 继承的上级拒绝时，下级也拒绝。无公开规则字符串生成器 |
| source_access_hidden · 13 | 62 是错误辅助函数，12 个静态查询区分普通、管理与匿名身份 | TestHiddenSourceTables 逐字对照隐藏和物理缺表的错误，比较自省类型、枚举、字段、参数和输入。管理实例仅额外开放 customers。匿名查询已发布字段由策略拒绝，零 SQL |
| source_access_grants · 12 | 54、118、316 固定区域，127、128 账户或所有者，243 身份条件及整表禁用。362、365、373、376 读角色组合 | TestSourceModeGrants 按租户和角色核对范围，身份邮箱来自宿主，整表禁用覆盖查询及四种写入。127、128 的身份条件分别由账号与所有者专项验证。57 是上游配置同时声明禁用和条件的冲突，项目无此配置入口，TestRelatedRuleMapping 拒绝此类转换。342 是查询辅助调用 |
| source_access · 4 | 54、174、214、220 校验账号规则、屏蔽表和身份优先级 | TestCompilerSourceAccounts 不公开租户列，主体验证后读取及写入仅使用身份中的账号。独立 SQL 核对另一个账号未变 |
| api_service · 1 | 51 按当前用户限制重命名后的订单 | TestAPISourceRules 使用公开名 shopOrders，与实际 user_id 的手写 SQL 对照，跨用户主键查询为空列表 |

## 缓存、登记文档和自省示例 {#compiler-cache}

本批按 inventory.tsv 的文件、行、列核对 67 个 compiler 位置，和前面三批无交集，累计 410/702。下表目录相对 core，省略 _test.go。缓存专项经驱动的 QueryContext 统计查询请求，包含委托给预处理执行的一次请求。版本由测试宿主提供，不访问数据库。请求数不能换算成网络往返次数。

| 来源与位置数 | 上游预期 | 项目断言与入口 |
|---|---|---|
| cache_key · 12 | 12、32、56、69、129、150、176、187、246–247、262–263 比较持久化请求、操作、变量和文本的缓存键 | TestSourceCacheScope 按实际 SQL、绑定值、投影及授权复用。空白与等价输入不增加查询，改变投影或主键重新查。HTTP 登记和只发摘要两次分别核对结果与查询次数，切换用户后只读当前用户的数据 |
| cache_key · 6 | 91、104、205、225、340、352 检查角色、用户、特殊字符、数字身份与不同数据库 | 按宿主身份分区并检查授权。斜线、冒号及空格对应不同数据，宿主把同值的数字和字符串归一。撤权不读库。SQLite 用两个独立内存库，PostgreSQL、MySQL 在临时库中用两个独立连接池和不同表前缀。另在相同池、相同 SQL 和修订下验证新引擎首次读取必须查库 |
| swr · 7 | 84、115、135、157、170 比较过期、匿名请求和后台刷新。202、234 处理文件片段 | TestSourceCacheRevision 只按已提交修订判断。外部插入或删除后，即使版本源同时返回旧值和错误也直读并报告错误。空修订连续直读，恢复后第一次查库、第二次命中。上游过期调度和文件后台刷新接口不属于 SQL 结果缓存 |
| internal/allow/allow、variables · 9 | 70–72 分命名空间，97、99 导入片段，115、130 替换同名操作，变量元数据另存 | TestCompilerDocumentVersions 按完整文档登记，变量声明随版本切换，先前实例不变。导入标记按注释处理。即使宿主另存片段，未内联定义的引用也不能发布，补全后按名称执行。无独立变量文件 |
| internal/allow/long_lines · 2 | 44、53 保留长行片段 | TestCompilerLongFragment 按文档总字节限制，32768 字节两次发布各保留本版别名，32769 字节和 70 KiB 拒绝 |
| learning_mode · 2 | 45、49 按部署模式学习查询和订阅 | TestCompilerLearning 由宿主显式决定是否记录。对照独立 SQL 的一行和两行，成功查询及首次订阅各记录一次，错误和刷新不追加。重载后按名查询、订阅和取消，关闭记录时文件数为零 |
| internal/catalog/build · 7 | 343、378、383 片段变更，683、701 查询摘要，982、983 文件使用示例 | TestCompilerDocumentCatalog 比较完整源码摘要、变量、片段元数据、重复登记和执行结果。TestCompilerFileCatalog 从自省描述核对索引与直接读取示例，检查内容和打开次数 |
| internal/catalog/table_links · 5 | 103、106、110、144、153 在目录中展示列表、聚合和双向关系 | TestCompilerTableLinks 以真实字段描述为入口，执行公开名改写后的示例，与独立 SQL 对照 |
| error_repair、internal/qcode/table_suggestion、selected_column_hint · 17 | 返回表名、列名建议及聚合条件修复方法 | TestCompilerFieldHints 只建议当前实例公开字段，40 个候选中列出 24 个并报告剩余 16 个。校验错误位置、提示和零 SQL，合法投影对照真实数据。聚合边界先查标量再筛选 |

## 写入、冲突回读与通知 {#compiler-writes}

本批核对 88 个 compiler 位置，累计 498/702。按来源路径、行和列去重。下表路径相对 core，psql 和 qcode 位于 internal 内，省略 _test.go。上游生成 SQL 的断言保留在固定版本，项目按三库实际返回值和落库状态验收。

| 来源与位置数 | 上游预期 | 项目契约和证据 |
| --- | --- | --- |
| psql/insert 13、update 10、null_literal_dialects 2 | 编译字面量、变量、空值、关联写入和条件更新 | [TestCompilerProductWrites](../../internal/graphjintest/psql_write_test.go) 按自省声明输入，单引用只接收一个连接键，拒绝数组。对照用户、商品、评论及采购关联的实际值，区分置空与未写入 |
| psql/linear 4、mutate 4、qcode/mutate_strict 7 | 按方言选择写入步骤、编译合并和删除，限制未知字段 | 同一入口核对主键回读、删除前值、显式主键 upsert 和带 where 的拒绝。变量及嵌套未知字段按输入类型校验。linear 287 用 MySQL 验证通用语义，266 属于其他数据库范围 |
| qcode/hasura_mutation 15 | 解析前缀突变、返回包装和原生写法，拒绝不支持的组合 | [TestCompilerWrites](../../internal/graphjintest/mutation_contract_test.go) 将 25、72、92、107 与原生 122 对照。公开表根统一返回列表，包装语法未发布。138–166、176、182 检查拒绝和数据库状态，动态构造的 53 另测，不重复计数 |
| psql/bulk_update_dialects 2、qcode/bulk_update 5 | 按主键连接批量更新输入，限制缺键和不一致字段 | [bulk_updates、bulk_rejections](../../internal/graphjintest/compiler_test.go) 核对有无过滤条件、错误和零执行。保留单字母违反种子约束的失败，另测首行合法而次行非法，两次均无数据且 100 行原值不变。合法写入核对三条语句、列表顺序及全部 100 行。75 的 MSSQL、Oracle、MongoDB 方言拒绝不适用于项目三库，61、64 的 Snowflake 另属 other-surface |
| psql/conflict_get 2、qcode/conflict_get 15 | 推断冲突目标，按常量、变量、角色预设取已有记录 | [TestCompilerConflicts](../../internal/graphjintest/qcode_conflict_test.go) 使用 onConflict 枚举，仅允许 insert。复合主键只读，未发布对应突变。检查唯一键、预设、读权限和冲突后存量值。另由 conflict_winners、conflict_constraints 验证竞争和其他约束错误 |
| cross_database_mutation 9 | 78、87、102、139、149、168、213、234、238 涉及跨库调度、失败及独占动作 | [TestServiceMutations](../../extensions/gateway/mutation_test.go) 按文档顺序提交各服务。首服务失败无数据，后续失败明确返回已提交的列表、failedService 和 completedServices。独占动作混用在写入前拒绝。核对两库的工单状态和备注数，未承诺分布式回滚 |

同一引擎的多根突变另测事务原子性。嵌套写入已暂存子表和父表通知，第二根批改条件失配时只返回 edited 路径的错误，两个表还原且无提交通知。更正条件后两个通知各一次，重复冲突回读不再通知。独立 SQL 逐次检查邮箱、名称、父子键和总数。

## 分析与空间查询 {#compiler-analysis}

本组 86 个位置，累计 584/702。路径相对 core，qcode、psql 位于 internal 内。动态调用和方言排除仍保留在分母。

| 来源与位置数 | 上游预期 | 项目契约和验证 |
| --- | --- | --- |
| qcode/window 15、psql/window 4 | 指令解析、窗口帧、方言 SQL 和错误 | [windows](../../internal/graphjintest/window_test.go) 在 100 行重复排序键上对照手写窗口 SQL，前后翻页都核对第 4–6 行，单次读取一条 SQL。30、76、191 映射显式计算字段，271 用 TestWindowColumnNames 验证物理列。209、302–312、333–363 拒绝未发布的指令或字段。psql 13、39、70 核对运行值，120 的旧版或其他引擎版本诊断不在支持矩阵 |
| date_window 5 | SQLite 多条件日期边界、变量和包装计数 | 同文件 date_windows 对照租户内闭区间 3 行、开区间 1 行。39–42 是四份请求，45 是循环调用 |
| qcode/hasura_aggregate 16、psql/hasura_aggregate 7 | 包装、浅层和原生聚合等价，推断计数列，处理真实表重名 | [aggregate_forms](../../internal/graphjintest/compiler_test.go) 按表根列表核对别名、数量、金额与日期。81、99、110 验证错误，125、142 不以非空列替代主键，158 保留真实表，173–180 拒绝未发布的包装，另测去重、别名、最大值和订阅计数 |
| qcode/column_agg 4、queryshape/aggregate 10 | 解析列参数及文本中的聚合，检查可用列 | 66 由 column_policy 拒绝越权，89、94、106 覆盖错误字段和禁用聚合。[TestAggregateSelections](../../internal/graphjintest/queryshape_test.go) 将表达式实际读取列传入 stats，按租户 SQL 对照，拒绝时不执行查询。字段别名与普通字符串不触发聚合，21 未发布的包装在授权前拒绝 |
| qcode/geo 13、psql/geo 12 | 空间运算和距离单位的编译结果 | [点查询](../../internal/graphjintest/point_test.go) 7+6 个位置，显式经纬度、米制半径、英里换算、矩形与名称条件组合。[多边形](../../internal/graphjintest/polygon_test.go) 6+6 个位置，分别验证包含、相交、接触、重叠、被覆盖和覆盖。三库有序结果逐项对照独立 PostGIS 查询 |

## 投影与模式发布 {#compiler-projection}

本组 50 个位置，累计 634/702。

| 来源与位置数 | 上游预期 | 项目契约和验证 |
| --- | --- | --- |
| psql/colref 7、colref_dialects 2、in_variable_dialects 4 | 列比较和文本、数字集合的 SQL 表达 | [column_references](../../internal/graphjintest/compiler_test.go) 根据列类型声明操作数，核对实际匹配行及不支持的列引用错误 |
| psql/psql 4、through_column 1、array_column 1 | 配置过滤片段、复合外键和数组关系 | 38、39、51 是 TestMain 的价格上下界和用户范围配置，非独立请求。范围与角色见 range_predicates、role_union。241 和 through_column 40 用 composite_offering、shipment_paths 核对完整联合键，每条关系仅一个公开字段。array_slugs 按文本键核对关联 |
| psql/identifier_mapping 4、sqlite 2、warehouse_read 2 | 物理名称映射、SQLite 投影、仓库读取 | TestCompilerIdentifiers 按所属表解析，archive 模式仅 PostgreSQL。TestCompilerSQLiteProjection 只在 SQLite 核对空关联和隐藏列。TestCompilerWarehouseReads 在三库先过滤明细再核对独立汇总，不声明支持外部仓库方言 |
| qcode/duplicate_selection 6、queryshape/root 3、statistical_aggregate 3、result_columns 3 | 拒绝重复表，识别根、统计选项和返回列 | documents 按标准合并兼容选择，冲突需别名。TestCompilerRootSelections、statistics 验证实际读写、统计结果与普通别名。[TestCompilerResultColumns](../../internal/graphjintest/result_columns_test.go) 只在声明 @columns 时返回列信息 |
| null_literal 4、watcher 3、runtime_schema_snapshot 1 | 空值写入、表变化和目录快照 | [TestCompilerNullLiteral、TestCompilerSchemaPublication、TestCompilerCatalogReload](../../internal/graphjintest/dynamic_test.go) 逐次读取已提交值，41 为动态调用。按已发布修订切换，核对第二个工作区与实际物理 SQL，排除上游定时监听实现 |

## 宿主和订阅 {#compiler-host}

本组 68 个位置。按 inventory.tsv 的 source 与 column 去重，八组分别为 127、121、95、67、88、86、50、68，共 702 个位置，无重叠或遗漏。这个数字包含排除项，不表示执行了 702 份独立请求。

| 来源与位置数 | 上游预期 | 项目契约和验证 |
| --- | --- | --- |
| nanodb_search 9、nanodb_exec 8 | 内存数据库目录检索、范围与翻页 | [TestCompilerNano](../../internal/graphjintest/nano_test.go) 在三库验证全文检索、所有者范围、文本标识和分页，对照 SQL，排除 NanoDB 存储实现 |
| federation 5、federation_dispatch 7 | 根据联邦操作分派请求 | [TestCompilerFederation](../../internal/graphjintest/federation_test.go) 核对实体、服务 SDL、协议调用次数、普通同名字段和禁用时的错误，名称子串不触发分派 |
| qcode/remote_toplevel 7、managed_query_cursor 7、managed_query_aggregate 3 | 远程根字段、托管列表和计数 | [TestCompilerRemoteRoots、TestCompilerManagedCursor、TestCompilerManagedCounts](../../internal/graphjintest/remote_test.go) 由宿主声明远程操作，引擎对无序列表执行过滤、排序、游标定位及计数，另测订阅新增行 |
| role_query_graphql 7、repro_sub 4、role_union 1 | 角色查询、组合模式与身份相关的订阅 | [TestCompilerRoleLookup](../../internal/graphjintest/role_lookup_test.go) 将角色查询留在私有 schema，按身份验证历史和新增行。role_union 38 是宿主配置验证，排除上游模式字符串。TestCompilerUnionRole 和 role_union 验证实际授权范围 |
| system_subs 6、crypt 4 | 系统流游标、多个流与结果中的游标标记 | [TestCompilerSystemSubscriptions](../../internal/graphjintest/system_subs_test.go) 按身份隔离快照和续读，225 由托管列表订阅覆盖，282 按单根规则拆为独立订阅。TestCursorLiterals 验证普通文本原样返回，仅已声明的游标字段具有分页语义 |

## 集成来源与声明 {#integration-sources}

按固定上游的文件和函数连接 inventory.tsv 和 coverage.tsv。276 个 integration 位置中，259 个直接落在 191 个 SQL 声明内，包括静态 229、变量动态 19、动态调用或参数 11。另 5 个位置落在 TestCombinedCacheInvalidationSources、TestDisableProdSecurity 和 TestMockDB 三个独立声明内，分别为 1、3、1。剩余 12 个位置见下表。

| tests 下的来源 | 上游用途 | 项目证据或排除理由 |
| --- | --- | --- |
| analytics_mode_test.go 15 | runUsersQuery 共用查询 | OffReturns20、ExplicitFalseReturns20、CustomDefaultLimit、OnReturnsAll 四个调用者分别验 20、20、7、100 行，见 [partitions](../../internal/graphjintest/analytics_test.go) |
| cache_invalidation_sources_test.go 165、250 | CombinedSources 常量及其执行函数 | 与 108 的写入共属 TestCombinedCacheInvalidationSources，由 TestServiceCombinedSources 验证失效，不重复计数 |
| core_test.go 431、499 | benchGQL 及 BenchmarkCompile 循环 | 上游编译微基准，无业务结果断言，排除出 SQL 声明。项目性能单独按[固定基准](v1-performance.md)验收 |
| readonly_test.go 26、41、50、65、86 | 三种突变与读写辅助函数 | TestReadOnlyDB 的 AnonRole、NoRolesNoTables、RolesButNoTableConfig、WithRolesAndTables 四种配置核对写入拒绝与允许读取。可写正例另有 TestWritableDB_MutationsAllowed |
| role_union_test.go 16、23 | finance 和 sales 两份行范围配置 | 合并、首角色和角色查询示例复用的过滤条件。按身份验行范围和可读字段，不当成独立查询 |

另三个 SQL 声明无同名 integration 位置。UnrestrictedBypassesImplicitTemporal 在 review-fixture 的 analytics_mode_partition_test.go 96，PerDBOverride 检查数据库覆盖和继承配置，两项均有三库 partitions 项目证据。TestIntrospection 检查生成文件非空，原夹具只记 PostgreSQL，项目标准自省另验。共 191 + 4 + 4 + 3 = 202 个 SQL 声明。

从 coverage.tsv 仅取 scope 为 sql 且对应数据库 explicit 非 not-applicable 的数据库、函数对。与 project.tsv 的 passed 键集严格相等，526 行无重复，双向差集为空。上游 skipped 仍要求项目证据。另 130 个 inventory 声明按[独立验收入口](#graphjin-独立验收入口)核对，不能用此连接推断其通过。

## 经营分析示例 {#dashboard-examples}

固定版本 examples 下有 33 个 other-suite 位置。本批核对 17 份业务文档与 7 份宿主文档。以下文件均在各自 queries 目录中。

[TestReplay 的 dashboard_examples](../../internal/graphjintest/examples_test.go) 读取原始 .graphql 文件，使用真实自省结果解析公开字段。按项目约定将 order_by 和下划线字段转换为小驼峰，必要时用 GraphQL 别名保留原文响应键。三个数据库分别在九张小表上验证两个租户，包含空值、零用量和小数平均值。日期以整数表示先后，本组不验证时区或日期序列化。

| 来源 | 上游预期与项目验证 |
| --- | --- |
| saas-ops 的 active_account_mrr、active_subscription_mrr、active_subscription_seats | 过滤 active，分别核对账户月收入、订阅月收入与席位总数，区分账户和订阅口径 |
| churn_risk_account_count、failed_invoice_amount、failed_invoice_count | 只统计流失风险账户和失败发票，金额、数量分别与 SQL 聚合对照 |
| open_critical_ticket_count、open_ticket_count、recent_usage_quantity、subscription_seat_average | 区分严重且未关单与所有未关单，核对用量总和与全部可见订阅的平均席位 |
| churn_risk_context、mrr_summary_context、ticket_sla_context | 每份三个列表，独立 SQL 分别查出 2/2/2、2/3/3、2/3/2 行。逐字段按顺序核对，包括缺失的最后活动时间 |
| contoso 的 open_stores_count、recent_orders_summary、store_sales_summary、top_selling_products | 使用 store_key 和 order_key 等主键。分别核对营业门店数、订单日期倒序及空交付日、门店主键升序、销量前五。跨租户最高销量不可见，同租户第六名也不能进入结果 |

每份业务文档成功时只执行一条数据 SQL。每次只拒绝一个根字段，轮流覆盖全部根字段，严格要求单个 access denied 错误、无数据、零条数据 SQL。正常查询后在同一引擎实例执行拒绝检查。

coffee-roastery 的七份 .gql 使用上游保留的宿主接口。下表分别说明排除理由，未将其记为项目 SQL 查询通过。

| 文档 | 排除范围和已有参照 |
| --- | --- |
| CatalogExplorer、DashboardCatalog | gj_catalog 的内部对象类别和系统能力清单属于上游控制台。项目管理目录按已授权工作区展示资源，见 TestCatalogSearch、TestWorkspaceVersions |
| CodeInsight | gj_code 提供宿主源码索引，业务数据库不发布源码。独立索引和变更监听见 TestLiveCodeIndex |
| ConfigViewer | gj_config 返回上游活动配置与文件路径。项目由控制台管理版本和预览，不把宿主配置文件映射到业务表，见 TestWorkspaceVersions |
| DashboardSecurity、SecurityAudit | gj_security 的摘要、发现项和安全报告绑定上游诊断模型。项目直接验证策略和撤权行为，不提供该诊断数据表 |
| RuntimeDashboard | gj_runtime 的节点、存储与进程阶段取决于上游服务部署。引擎由宿主嵌入，不负责该运行时清单 |

## 制造业查询 {#manufacturing}

[TestReplay 的 manufacturing](../../internal/graphjintest/manufacturing_test.go)从固定上游 examples 读取以下九份 queries/*.graphql 文档。[示例公共检查](../../internal/graphjintest/examples_test.go)与经营分析共用。文档经真实自省转换为项目字段，保留原响应键。业务数据使用隔离的双租户夹具，独立 SQL 核对列表长度、顺序、所有选中字段和空值。

| 来源 | 上游场景与项目断言 |
| --- | --- |
| pcb-fab / dfm_review_context | 订单号筛选返回一行列表，左连接设计与修订，另查物料和质量报告。按上游 parts.yaml 注册 supplierPart，通过本地 HTTPS 服务验证两行相同 SKU 只访问一次。其他租户和其他设计的物料均不触发请求 |
| pcb-fab / fab_order_context | 对照三条 LEFT JOIN 的结果。编号为 2 的订单引用其他租户的客户、设计和修订，三个关联均为 null，订单仍保留。面板与发货列表分别核对 |
| pcb-fab / yield_context | 分层良率、缺陷、制程能力和在制品分别按时间、数量、能力指数和等待时长排序，核对 6、5、5、5 行 |
| coffee-roastery / batch_quality_snapshot | 批次、杯测和传感器分别取最近 5、5、12 行。杯测按未投影的 scored_at 排序 |
| coffee-roastery / daily_roast_context | 核对订单优先级、生产计划、原料余量和有效订阅。布尔过滤排除已停用订阅 |
| coffee-roastery / customer_issue_context | 仅取未解决工单。同一订单表在此按发货日排序，和生产计划中的优先级顺序相反。客户按主键排列 |
| corrugated-plant / plant_schedule_context | 工单各自仅有客户或纸板等级之一可见。逐行核对另一项为空，另核对排程、加工和发运 |
| corrugated-plant / downtime_quality_context | 网关组合生产库停机、质量数据及仓库效率、废品数据。每根 10 行 |
| corrugated-plant / roll_stock_context | 网关组合原纸余量、价格指数和需求记录。核对数量单位中带数字的公开名及响应别名，每根 10 行 |

单库七份请求每次只执行一条数据 SQL。每个数据库分别对 24 个根选择和 7 个关联选择逐一撤权，要求无数据、单个 access denied、零数据 SQL。供应商请求计数覆盖所有拒绝分支。

跨库两份文档从组合网关自省，生产库与仓库依次使用 SQLite 与 PostgreSQL、PostgreSQL 与 MySQL、MySQL 与 SQLite。每组分别撤销七个根字段的权限，核对拒绝服务无数据、错误消息与路径、另一服务全部结果。未测另外三个反向配对。报表夹具使用可区分列和顺序的整数值，覆盖超出页长的数据与租户隔离，不用于证明生产源时间、精度、文本类型或设备接入。

## 外围数据库和服务来源 {#surface-core-tests}

本批核对 other-surface 中 core 的 65 个位置和 tests 的 102 个位置。下表省略 _test.go，psql 和 qcode 位于 core/internal。文件后的括号是位置数。行号沿用冻结上游版本。按原生方言、接口和内部实现排除的部分仍在分母内。项目测试入口说明通用行为的验证范围，不表示执行了对应数据库。

### 远程、文件及网关

| 来源和行号 | 上游预期、项目取舍和依据 |
| --- | --- |
| core/fstable_bridge (7) 294、316、338、363、600、616、631 | [file_roots](../../internal/graphjintest/files_test.go) 核对前缀倒序、按键查单条列表、逐行游标两页、UTF-8 文本和 Base64。二进制不能作为正文返回。上游单对象和独立游标根不发布 |
| tests/fstable_toplevel (5) 59、140、155、169、234 | 同入口核对混合 SQL 与文件根、未知列拒绝及别名。使用宿主文件索引，排除上游存储桥接实现 |
| core/openapi/text_response (6) 48、103、104、105、190、267 | [TestTextProjection、TestObjectProjection](../../extensions/openapi/projection_test.go) 核对 text/plain、text/html、UTF-8 参数、对象及 binary 拒绝、CSV 排除。190 为构造运行时的配置。文档可声明多种类型，按[固定优先级](../extensions.md#openapi-查询)选一种。上游允许无 Content-Type，项目要求响应匹配声明。按宿主约定禁止重定向，授权和重试由宿主决定 |
| core/openapi_mutation (11) 49、79、88、104、137、218、258、263、268、273、281 | [外部写入与自省](22-compatibility.md#外部写入与自省)逐项对应授权、只读、重载撤销、完成事件、别名与独占根。TestGraphJinOpenAPIWrites 使用上游规范，未暴露通用 JSON 调用入口 |
| core/openapi_saas (1) 82 | [TestAccountSources](../../internal/graphjintest/remote_test.go) 读取原文及 Salesforce 规范，账户根按主键返回列表。宿主提供包含原两页数据的完整工单列表及本例可表示的 GraphQL Int，关联后按状态筛选并排序。隐藏关联键，撤权或不可见账户不访问远程。同键两行每来源只请求一次。上游 int64 规范、固定 page[size] 和 links.next 自动续页不在扩展契约内，不计为原端点通过 |
| tests/openapi_query_regression (3) 129、166、219，tests/openapi (1) 149，tests/openapi_text_response (1) 69，tests/openapi_toplevel (3) 128、230、339，tests/query (2) 1562、1627 | [remote_join](../../internal/graphjintest/remote_test.go) 对照过滤排序分页、关联失配、超时、付款、文本、顶层与别名、混合根和远程加载。超时场景只在 SQLite 经 HTTP 验部分结果，其余九项三库各执行一次 |
| core/multidb (5) 629、643、672、703、854 | 五项是预期的子查询文本，涉及数字键、字符串键、嵌套投影和默认键。网关按服务组合和批量键执行，排除内部字符串逐字相同。TestJoinedCollection、TestJoinedFilterBatches、TestJoinedAliases 与 TestNestedServiceFailure 检查实际结果、批次、别名与失败路径 |
| tests/multidb (8) 63、97、130、172、179、323、365、404 | [TestMultiDBDashboard](../../extensions/gateway/multidb_test.go) 对照两种单来源读取、缓存隔离、并发两根和三根及分页变量。130 依赖 MongoDB，排除其原生读取。365 的第三库使用 MySQL 验证路由，详见[网关](#网关) |
| tests/codesql_live (1) 102 | TestLiveCodeIndex 核对文件变更与元数据引用。代码索引属于可选宿主来源 |
| tests/catalog_control_plane (15) 19、91、125、168、195、225、250、274、302–305、307、315、375 | 19 为目录搜索，250、274、315 为配置预览、应用与修订，见 TestCatalogSearch、TestWorkspaceVersions。302–305 对应重载、变更预览、查询校验和修订提示，项目使用发布流程与文档校验，排除上游专用管理根。307、375 为调用点。91、125、168、195、225 见[工作流目录](#workflow-catalog)，宿主运行时用独立测试模块验证 |

### 其他数据库与模拟器

| 来源和行号 | 排除原因与三库参照 |
| --- | --- |
| psql/cassandra_dialect (5) 79、105、133、145、179 | Cassandra 分区访问、CQL 运算符与 ALLOW FILTERING 不适用。三库用 partitions 验证分区限制及授权豁免，关系按 R01 验收 |
| psql/colref_dialects (2) 55、69，in_variable_dialects (3) 45、46、54，render_scoped (3) 17–19 | MongoDB 同集合与多跳列引用、变量排除集合及并发 BSON 渲染不适用。column_references、range_predicates 对照 SQL 值和拒绝，编译隔离由竞态检查覆盖，未验证 MongoDB 渲染器 |
| psql/linear (1) 266、mssql_identifier_mapping (1) 45、orderby_agg (3) 132、145、161，tests/mssql_dialect (5) 63、85、108、168、212 | SQL Server 多根更新、表级命名和嵌套聚合排序以及 Oracle 分组 SQL 不适用。TestCompilerProductWrites、TestCompilerIdentifiers、aggregate_forms 和 compiler_pages 核对三库别名、映射、排序与变量上限 |
| psql/redshift_dialect (8) 15、25、35、50、64、74、86、98，tests/redshift_surface (13) 36、70、123、179、184、245、274、284、313、323、338、374、403 | Redshift 编译、发现、批轮询方言、写入主键限制、有限搜索及 GIS 不适用。项目分别验证订阅帧与游标、显式与生成主键、删除前值、TestMultiColumnSearch 和 points。未承诺上游轮询批次或 Redshift 限制 |
| tests/redshift_native (6) 33、56、66、85、93、113，tests/redshiftemu/driver (1) 68，tests/databricks_simulator (5) 45、63、76、86、95 | 排除专用模拟驱动及其 SQL 断言。TestCompilerWarehouseReads、aggregate_path、column_references 和 partitions 对应嵌套过滤、分组、列比较和分区。经中间表访问按公开关系名，集合取一条仍返回列表 |
| qcode/bulk_update (2) 61、64，qcode/qcode (7) 855、897、1292、1333、1369、1411、1447 | 排除 Snowflake 强制 where、自动追加分区过滤与警告。bulk_updates 按主键定位，分区约束缺失时按项目策略拒绝，不能自动改变数据范围 |
| tests/snowflake_surface (13) 24、42、58、75、96、113、130、147、165、197、202、204、222，tests/snowflakeemu/snowflakeemu (1) 167 | Snowflake 大小写、聚簇元数据和 DuckDB 模拟器不适用。TestCompilerIdentifiers、TestCompilerQCode、TestCompilerWrites 和 documents 验证名称隔离、排序、键写入与条件投影 |
| tests/clickhouse_harness (18) 250、267、273、276、281、284、302、319、351、398、436、467、514、564、607、655、693、713 | 排除 ClickHouse 的写入与读取驱动。三库对照 TestCompilerProductWrites、compiler_pages、nested_cursors、cursor_under_inserts、windows、aggregate_path 与 aggregate_forms，分别检查持久值、分页、窗口和嵌套聚合 |
| tests/bigquerylive/serve_live (1) 109 | 上游依赖 BigQuery 在线服务启动及访问真实云库，超出三库矩阵，未执行云端调用 |

## 服务控制面 {#surface-control}

固定上游 serv/control_plane_graphql_test.go 有 92 个 other-surface 位置。以下 62 个单列位置和[原有 15 组双列位置](#control-pairs)合并计数。后者只核对一次行为。控制台是可选模块，管理操作单独授权。保留上游行号以区分服务专用断言和引擎契约。

| 行号 | 上游行为 | 项目契约与证据 |
|---|---|---|
| 25、66、73、118 | 搜索物理表，写入片段文件，列出片段与来源 | TestCatalogSearch、TestCatalogPage、TestCatalogProjection 核对目录。documentPublication 和 TestWorkspaceComposition 核对已登记文档及已加载来源。文件布局、独立片段行、搜索评分属于上游目录 |
| 323、370、404、447、469、498、545、561 | 工作流创建、更新、读取、执行、回查、删除与按更新时间排序 | 脚本存储、执行日志和更新时间由宿主管理。通用写入及排序沿用 compiler-writes 和 compiler-predicates 的三库证据，未实现上游工作流表 |
| 607 | 并列读取业务和系统根 | TestWorkspaceComposition 严格核对两个来源各一个聚合行和本地配置修订。管理突变与业务写入混用必须失败，直接查库确认原行仍在 |
| 622、917、1763–1769、1771、1781、1788、1942–1945、1947 | 禁止写目录和扫描结果，移除旧目录、配置及重载入口 | 只发布明确定义的管理根，不提供这些系统表或旧别名。businessCoordinates 检查未声明输入和已移除列在标准校验时报错。远程管理根及专属类型不进入组合业务接口 |
| 669、740、838、1313、1358、1394、1400 | 扫描报告、身份策略详情及运行时能力提示 | 属于上游运行环境和配置检查器。项目只暴露已构建的字段、来源及修订，不能用自省代替访问授权或宣称提供扫描报告 |
| 991、1026、1054、1073、1099、1113、1114、1116、1126、1142、1160、1179、1206、1227、1245、1290、1303 | 角色默认过滤、匿名及自定义角色的系统根可见性、运行时开关 | 角色模板与运行时报告排除。TestWorkspaceVersions 用宿主 Identify 逐请求鉴权，拒绝发布后修订不变。TestWorkspaceComposition 区分主模块与远端，未授权的管理接口不由远端补入 |
| 1672、1686、1704、1717、1731 | 只读及执行权限矩阵、缺失脚本、拒绝改写执行记录 | 无通用脚本执行表。宿主自行定义执行权限及错误语义，不将执行请求当成普通 CRUD。项目发布权限验证不能替代脚本验收 |
| 1800、2267、2377 | 当前配置、过期预览修订和目录修订 | TestWorkspaceVersions 的 publicationGuards、businessCoordinates 和 documentPublication 分别验证并发修订、预览与生效目录。预览绑定配置及目录，发布另校验草稿和当前版本，未采用上游补丁协议 |

## 其他服务与工具 {#surface-tools}

最后 58 个 other-surface 位置。行号指向冻结版本，省略文件名末尾的 _test.go。排除针对特定产品的行为仍保留来源。下表区分重放、通用行为对照和未实现的宿主功能。

| 文件与行号 | 上游预期与项目处理 |
|---|---|
| agent/eval/generate 268、397、401、404、408、412 | TestAgentEvaluation 三库验证无效字段拒绝、根与结果别名、必要变量、操作名不改变聚合意图、普通列。缺变量零 SQL，提供变量后按租户和状态对照发票总额。自动选取评估样本属于宿主 |
| agent/eval/oracle 34、35、64、93 | 锚点提取、匿名文档内联及客户端取最大值属于评估器。TestAgentRecovery 和 TestAgentMeasures 用显式范围与排序核对日期锚点、计数和最大项，不做文本插值 |
| agent/eval/runner 94、436，task 56、63 | 隐藏答案、调用代理前终止和评估文件只读约束归宿主。引擎按选中操作执行，TestHeldWrites 区分同一文档的读和写。只读数据源由 TestServiceSavedQueryOwner/read_only 验证，不提供评分器 |
| agent/remote_join_path 140、169、186、200、241，cmd/demo_catalog_evidence 336、345 | 上游可重定向独立查询。项目关系只从父级访问，独立根必须另外登记。TestAgentRemotePath 验证非法根、授权及撤权、单独登记、同名跨租户父项、一次批载入与精确结果。两个错误子字段分别提示 openRiskCount 和 health，无数据、无 SQL、无远程调用 |
| cmd/watch_oracle_contract 89、91、100、105、114 | TestWatchStoredFilter 以显式主键写入订阅定义，直接查库核对原文、嵌套 JSON 和所有者。宿主提供状态默认值。插入另一租户相同记录后用独立 SQL 核对 LIKE、非空、反向空值、无匹配计数、普通列表。每次读一条 SQL。开启 NumericScalars 后空集计数严格为 `[{"countId":0}]`，未命中记录为 `[]`。此处只存储文本，运行订阅另测 |
| serv/artifact_overlay 221、244 | 上游工作流不能越过写入禁令或审批。TestServiceSavedQueryOwner 按原文验证只读拒绝。可写实例补项目要求的主键条件，按登记名称调用，挂起时只返回审批错误且零 SQL。解除限制后事务内只删除 1，返回单元素列表，SQL 确认只剩 2，回滚后继续读取两条原记录 |
| codesql/indexer 203，serv/metadata 60，serv/codesql 320、325、816、838 | TestLiveCodeIndex 与 checkCatalogLinks 核对引用目标、独立索引和变更监听。Markdown 围栏解析、上游缓存失效协议归源码服务，未声明支持 |
| serv/codesql 231、396、453、479、489、515、547、566、571、615、666、699、708、771 | 只读文件、源码预览与应用、锁定释放、文件生命周期和禁止修改内部表均属源码编辑服务。引擎不发布源码写入或锁操作。索引读取不能替代文件变更验收 |
| serv/agent_openapi 213、231、630 | 两条路径对象和一条审批响应示例是代理 HTTP 协议夹具，排除其事件、取消和审批响应格式 |
| serv/openapi_request_headers 99、100、198 | 上游允许按请求配置数据源请求头。项目由宿主 Authorize 决定出站参数，TestSource、TestJoin 和 TestOpenAPIWrites 核对读取、关联和写入。上游专用 HTTP 头转发与订阅传递协议不公开 |
| serv/bigquery_core 119、cassandra_e2e 76、89、warehouse_source 93 | 排除 BigQuery、Cassandra、Databricks 连接和方言。过滤、参数化新增和分组由三库集成及 TestCompilerWarehouseReads 对照，未运行云端驱动 |

## 查询依据与错误恢复 {#suite-grounding}

agent/grounding_test.go 的 50 个 other-suite 位置按下表归组。上游代理的回答评分、对话状态及重试调度由宿主决定。项目检查实际公开字段、权限、执行成本与结果，保留原始文档。

| 行号 | 项目证据 |
|---|---|
| 64、87、140、183、212、240、276、311、328、351、374、389、404、542、562、648、665、829、855 | TestAgentRecovery 验证未知根、列和聚合提示，重复失败不产生隐藏查询。新版本才允许新表，正确查询对照 SQL，拒绝访问零 SQL。按日期锚点核对后续计数 |
| 108、504、593、594、621、681 | TestAgentDocuments 对照动态文档与登记文档、多根投影、不同条件的缓存隔离和撤权。命中不能越过授权 |
| 415、421、429、437、445、451、461、474、805、806、807、814、948、949、950、956 | TestAgentMeasures 将兼容聚合与列参数映射至公开字段，逐次检查 list、stats、count 权限，分组、排序、别名及筛选与 SQL 一致。拒绝不支持的语法，无授权调用和 SQL |
| 881、888、893、898、906、922、926、929、938 | TestAgentStoredCount 区分真实计数和存储列，按实际读取列鉴权。别名不能使关联计数列变成聚合或规避拒绝，核对跨租户不可见的关联 |

## 代理操作与写入结果 {#suite-episodes}

按固定清单复核 agent 目录下的 210 个 other-suite 位置。下表文件均省略 _test.go。每个位置只归入一个分组。其他分类中已经核对的同文件记录不再累计。代理选择工具、提示词、评分、回答重写、重置实例和对话确认由宿主负责，不作为引擎能力。表中链接保留上游原意、具体行号和项目调整理由。

| 文件与位置数 | 项目契约和验证 |
|---|---|
| agent 8 | 582、593、594、596–600 见[操作识别](22-compatibility.md#委派工作流的写入审批)。只读实例拒绝未知突变，解析时按操作类型区分字符串、注释和操作名。只解析成功的文档不记为执行成功 |
| agent 14 | 1108、1132、1140、1164、1171、1205、1232、1612、1697、1724、1753、1793、1853、1898 见[查询证据](22-compatibility.md#证据、名称与写入值)。TestAgentEvidence 按原文去重，核对命中、换键、空列表、版本变化与撤权 |
| agent 21 | 714、752、755、790、793、828、860、892、916、927、944、1188、1256、1277–1283、1285 见[写入与审批](22-compatibility.md#写入目标、独立审批与重试)。TestAgentWrites 和 TestWatchActionReview 验证操作选择、独立确认、拒绝和回执。重复调用按现行权限回读 |
| eval/generate 30、eval/score 22 | [可空计数、筛选、排序、聚合和文件投影](22-compatibility.md#可空列计数与跨来源结果)由 TestAgentEvaluation 验证。generate 仅计 325–327、511、512、516–522、748–753、760–764、775–778、785–787。score 排除已在 review-fixture 登记的 230。拒绝别名伪装成统计，禁止用全表数量代替过滤结果 |
| eval/method_evidence 2、internal/methodevidence/query 16、remote_join_path 5 | 前者只计 11、23，27 的三个位置已单列。TestMethodEvidence 检查字段、表达式依赖、授权动作和已登记原文。TestAgentRemotePath 核对 103、108–111 的语法错误、父级关联、组合过滤、别名和冒号字符串。见[统计与远程路径](22-compatibility.md#聚合列与远程关联路径) |
| naming 20、mutation_value_check 16 | [名称与写入值](22-compatibility.md#证据、名称与写入值)逐项对照 TestAgentNames、TestAgentValues。十对文档按真实选择集返回，枚举值按 schema 校验，错误重试不改变允许值 |
| mutation_column_repair 11、semantic_catalog 17、watch_subscription_repair 12 | [字段修复与订阅登记](22-compatibility.md#写入字段提示和订阅登记)逐项对照 TestAgentRepair、TestAgentCatalog。外层语法与内层订阅分开验证，非法输入不能自动改写。合法文档核对存储原文、实际帧与授权 |
| eval/runner 16 | 见下表。94、436 已列入 other-surface，733 属 review-fixture |

[TestAgentPostState](../../internal/graphjintest/agent_eval_test.go) 将上游模拟响应换成真实事务和独立 SQL。显式提供新增主键，按公开小驼峰名查询，启用 NumericScalars。每次读取一条 SQL。上游重置副本由每例独立回滚替代，宿主负责创建待处理事件。

| runner 行号 | 上游预期 | 项目执行与对照 |
|---|---|---|
| 277、278、303 | 写入指定付款后，核对编号、数量和账户总数 | 只允许 reference 分组，计数与编号同一行。未允许的 id 分组零 SQL 拒绝。写前写后按租户核对两个账户与合计 19 |
| 335、336、338、377 | 建立观察规则，等到未读事件可见，标为已读 | SQL 核对规则名称和事件归属。按键修改返回单元素列表，只变更当前租户。回滚后无新增规则，原事件仍未读。未测宿主调度时间 |
| 403、1143、1203、1225、1250 | 区分写入成功、总量变化和目标编号是否正确 | 每次从零条可见付款开始。正确与错误编号均写入一条，目标计数分别为 1 和 0，其他租户已有同名记录不参与。回滚后独立查库确认无残留 |
| 866、1080、1107、1119 | 代理动作与参考答案重复使用同一账户求和 | 逐字核对四处文档，按同一查询执行，对照当前事务的 SUM，其他租户金额不参与 |

## 审批与动作分类 {#suite-approval}

固定版本 [agent/approval_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/agent/approval_test.go) 共 22 个位置，[agent/autonomy_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/agent/autonomy_test.go) 另有 6 个位置。后者第 99、100 行的 4 个位置已在同一行多列组登记。宿主决定何时送审，进入受限上下文后，所有选中的 GraphQL 突变一律拒绝。引擎无需了解工单、观察规则或代理角色。

| 文件与行号 | 上游原意 | 项目预期与证据 |
|---|---|---|
| approval 34、53、55 | 工单更新与付款新增需批准，查询不需批准 | [TestAgentApproval](../../internal/graphjintest/agent_write_test.go) 只允许读取当前租户，批准后的更新核对实际状态。53 的 insert_payments 按项目表根 insert，新增路径由同测的订单插入和 TestAgentPostState 付款对照覆盖。上游提案生成和回答状态归宿主 |
| approval 54、208、374、388、412 | 新建观察规则一般可直接执行，仅提案模式下拒绝，不生成修改目标 | 三份相同原文逐字比较。测试补显式主键，受限时拒绝全部新增。未受限时检查主键列表和当前租户新行。嵌入的订阅在此作为宿主文本保存，实际登记见 TestAgentCatalog |
| approval 119、312、326、342 | 代理不能自行批准，工作流继承限制，配置修订要单独提案 | 不提供上游审批、脚本和配置表。TestHeldFlow 与 TestReviewInbox 在示例中验证委派、审批及执行。管理端按模块预览、鉴权和发布，见 TestWorkspaceVersions。未提供自动提案协议 |
| approval 362、369–372、378、385 | 暂停、删除、按条件修改、变量补丁和 upsert 受控，查询及目标列举只读 | TestAgentApproval 将变量类型改成 GjWatchPatch，补齐 upsert 主键。挂起时零 SQL，独立事务内验证每种写入与另一租户原值，回滚后读取完整目标。宿主显式查询目标 |
| approval 373、375、376 | 审阅与普通变更混合时需要审批，单独预览和确认另有规则 | 未发布的 flowReviewJson、actionReviewJson 输入均在 SQL 前拒绝。独立审批动作见 TestWatchFlowReview 和 TestWatchActionReview |
| autonomy 84、92 | 区分允许的外部创建和未授予的删除 | 按显式注册的操作和宿主授权决定。TestOpenAPIWrites 核对合法 POST、DELETE、拒绝与挂起时的请求及完成通知数。TestExternalMutation 验证独立执行。上游动作标签和 call 封装不属于项目接口 |
| autonomy 108–111 | 新增、缺条件更新、跨两个别名的删除与查询均不生成隐式计数 | 明确主键新增，缺条件更新拒绝。两个删除根分别返回一行和空列表，另一租户原值不变，挂起时零 SQL。查询只返回当前租户。项目不推断计数文档 |

[网关回归](../../extensions/gateway/mutation_test.go)在本机 HTTPS 服务复现了待审操作被转发的问题。选中操作后检查请求上下文，早于单服务执行和多服务拆分。相同计划重复受限、混合本地与远端服务、外部动作都必须返回空数据和唯一审批错误。普通查询可执行，新授权请求复用计划后只提交一次。此限制不能替代下游身份校验。

## 排序、分组与证据匹配 {#suite-ranked}

[TestAgentRanked](../../internal/graphjintest/agent_rank_test.go) 从冻结版本的 agent 目录取文档，通过真实自省生成项目选择集，保留上游响应键。项目端只有小驼峰公开字段。表中 53 个 other-suite 位置包括重复文档与反例。其余一个仅用于校验用例文件的占位查询见下节。权限测试在同一实例切换授权，拒绝时必须无数据且零 SQL。宿主的自然语言意图、候选筛选和奖励分数不计作引擎验证。

| 文件与行号 | 上游判定及项目核对 |
|---|---|
| ranked_row_intent 18、24、30、36、42、61，database_computation_cap 11、48、55 | 上游以排序列及 limit 判断能否回答最高值。项目按实际列查询，比较到期日、创建时间、最高金额、活动时间、商品价格和库存排名，未限制行数时核对所有行。明细和计数分别查库，不从页长推断总数 |
| eval/mine 35、36、86–91、219、243、259、325、346、360 | 上游会排除列表、带变量、写入及多结果等难以自动评分的候选。项目按实际选择执行。保留固定日期边界，编号变量与公开 ID 类型一致。两个不同根分别统计 3 个账户和 4 张发票，同一根的两个别名分别取筛选计数及最早记录。每份合法读文档一条 SQL。按键关闭工单后独立查库并回滚 |
| eval/families_read 152、161、172、176、190，eval/cheater_battery 28、81、87、109、128 | 账户集合过滤和套餐分组必须匹配目标范围，按套餐显式排序。逐行套餐、所有账户计数、企业套餐计数以及按表最大创建时间的锚点分别与 SQL 对照。相同筛选文档逐字检查后只执行一次 |
| eval/episode_split 44、61、66、153 | 将同一场景的步骤放入独立事务，核对账户套餐变更、按键分组和其他租户，回滚后核对原套餐。金额统一映射到样本表 mrr_cents。排除任务拆分和模型历史 |
| cmd/skill-eval/data_eval 11、12、18、99、100、119、124–126、137–139，cmd/skill-eval/data_eval_thread 68、69、83、85 | 兼容包装通过测试转换器改成已公开的聚合字段，保留真实 audit_aggregate 表。别名及注释不能把普通列变成 SUM，逐行核对金额。未授权求和列、相似错名及未知根在 SQL 前拒绝。跨轮数据样本复用同一账户求和及工单计数，不重放模型对话 |

## 代理评估与宿主边界 {#suite-eval-host}

以下均为 agent 目录下的 other-suite 位置。路径省略 _test.go。评估器生成任务、回放对话和计算得分的规则留在宿主。每行指明可核对的项目行为和排除范围，引用既有测试不代表逐字重放上游文档。

| 文件和行号 | 上游要求与项目限定 |
|---|---|
| catalog_view 15，eval/schema_import 50 | 目录中保存有名求和文档。TestAgentEvaluation 对相同的命名聚合核对真实金额，TestAgentDocuments 另测登记范围。项目目录以当前实例的文档为准，排除代理卡片样式和外部导入格式 |
| cmd/skill-eval/data_eval_numeric_regression 22 | 客户端读取超过 JavaScript 安全整数的值不能舍入。[TestSQLiteIntegerPrecision](../../transport_test.go) 核对 9007199254740993 的默认字符串及数值模式。货币字符串解析和代理 HTTP 客户端不在引擎范围 |
| cmd/skill-eval/data_eval 276 | 多轮求和、计数与任务验证夹具。TestAgentEvaluation 用可空列求和、工单计数核对数据。线程会话、工具调用计分、通用占位表 a 及用例文件校验不进入引擎 |
| cmd/skill-eval/main 76、83，skills 548、571–576、582 | 上游把部分系统根的读取也标作写入类动作，普通商品查询除外。TestAgentCatalog、TestAgentWrites 按公开字段执行和鉴权。系统根不靠 gj 前缀自动创建或决定操作类型。技能清单、自动放行与配置改写由宿主控制 |
| eval/authoring_delivery 106、149、153、216、225，eval/authoring 259、327，eval/provenance_authored 14 | 生成事件就绪、已读、失败发票计数，检查是否有主键及提示词泄露表名。106 是结果片段。TestAgentPostState 核对已读前后状态和跨租户回滚，TestAgentCatalog 核对实际订阅。表资格检查、提示词及作者标记如何影响任务编号不适用 |
| eval/authoring_file 33、34、199–202、209、210，eval/schema_import 224、225、254 | 目录、正文、混合查询及普通 key 列。TestCompilerFileCatalog 从真实自省核对文件示例、元数据零打开、正文单次打开。TestAgentEvaluation 验证数据库同名列不会探测文件。上游 inline_data 按实际投影决定，不按名称推断文件来源 |
| file_key_repair 105、123、146、153 | 猜错文件名时上游会提示真实键。项目按授权范围精确匹配，未命中为 []，不会探测或建议其他文件。TestAgentEvaluation 和 TestCompilerFileCatalog 检查未命中、正确键及混合根计数 |
| eval/cheater_battery_v16 51、57、63、103、124 | 上游区分工单计数、文件元数据及实际正文，禁止用批量已读代替审阅。TestAgentEvaluation 区分文件打开次数，TestAgentPostState 按键更新并核对租户。评分与要求先查看事件正文属于宿主工作流，普通更新没有自动审阅语义 |
| eval/families_catalog 69，eval/generate_volume 42、139 | 上游不从自由文本推断封闭枚举，并用订单计数生成任务。TestAgentValues 仅接受显式声明的枚举值。TestAgentRanked 核对订单计数。任务数量与候选去重不适用 |
| eval/rescore 18、96、118、134，eval/score_mutation 14 | 读取完成状态，区分不允许的删除、正确和错误付款编号。TestAgentEvaluation 对无选择器删除零 SQL 拒绝，TestAgentPostState 区分总量和目标编号。排除离线重评与评分标签 |
| eval/runner_concurrency 22、43、44、129、137 | 并发评估任务复用账户求和、计数与付款。事务前后对照见 TestAgentPostState，实际并发隔离见 TestConcurrentCacheAndFragments 和 TestAgentWrites/invoice。未提供评估器的并发排程与实例复位 |
| eval/suite 16、20，eval/task 15、46、83 | 上游通过游标根或不同指标区分任务内容。项目只发布行内 cursor，只在对应列存在且获准时公开 sumAmount、sumNetAmount 和 countId。任务哈希、确认流程键和套件序列化不适用，未增加旧游标根 |
| execution_recovery 23、75、136、170、205 | 上游提取目标表、缺值和未知列，定位观察规则内的订阅错误。TestAgentRepair 与 TestAgentCatalog 验证输入候选、标准校验、订阅登记及拒绝后的持久值。排除代理对数据库错误文本的重写和自动修复 |
| replay_while_owed 43–46、170，runtime_handoff 280 | 上游按对话状态决定能否重放工单、账户、风险字段或关联。TestAgentEvidence 验证缓存命中仍授权，TestAgentRemotePath 验证仅在父级加载，TestAgentWrites 使用显式回执。对话状态与模型交接不构成权限或幂等键 |
| one_program 79，prompt_capture 383、418、421、423、429，rate_limit 308，service_tier 73 | 参数名、提示词捕获、最近四条查询、终止回答时透传供应商限流与服务级别。文档仅作输入样本，这些宿主断言不适用。引擎按选中的操作执行，不保留对话历史 |
| truncation 52，validate_where_qualified 59 | 满页提示使用 [PageInfo](22-compatibility.md#执行结果的页长提示)，由宿主决定如何展示。点分物理名不属于 GraphQL 标识符，按命名规范发布唯一根字段。59 仅为过滤片段，不作为可执行查询计分 |

## 演示负载和服务端登记文档 {#suite-service-docs}

以下按固定上游路径省略 `_test.go`。共 65 个来源位置，其中 17 个由新增的 [TestDemoWorkload](../../internal/graphjintest/demo_test.go) 和 [TestServicePublishedSelection](../../internal/graphjintest/documents_test.go) 核对。其余复用已验证契约或逐项说明宿主边界。来源位置数不等于新增可执行用例数。

| 文件及行 | 上游原预期、项目契约与依据 |
|---|---|
| cmd/demo_sqlite_locking 149–153 | 上游并发读取失败发票、活跃订阅、账户工单与用量。项目按自省转换字段，用别名保留结果键。三库各条查询严格对照独立 SQL，包括按账户限前三条、无子项返回空列表、外租户父级返回 null。每次一条 SQL，拒绝根时零 SQL。演示实例复位及锁等待分位数属于宿主，单连接专项不计作并发基准 |
| cmd/demo_sqlite_locking 158、160 | 上游交替更新解决说明和尝试次数。取第一个工作线程的前两次操作，核对单元素列表及数据库落值，禁止无权写入。并发性能另见[固定基准](v1-performance.md) |
| cmd/demo_hasura_mutation 72、97、107、125、140 | 上游要求 returning、affected_rows、主键更新单对象、回读及拒绝 _inc。项目按[表突变](../operations.md)只发布一个表根，四份外部突变原文均因未知根零 SQL 拒绝，在合法根单独检查错误包含 _inc。原生更新恰好一行，回读与 SQL 一致。付款插入核对所有值。主键 2 返回一行列表，外租户 5 和不存在的 99 均为空列表，核对其余工单状态。没有第二套返回包装 |
| serv/api_service 127、131、148、160、164 | 上游开发时自动保存同名新正文，生产遇不同正文仍按旧名返回保存内容，未保存名称失败。项目由宿主发布完整不可变集合，同名异文和未知正文都返回 unregistered document、空数据、零 SQL。两版按名执行各自投影，订单只见 1、3，笔记只见 hello，均与独立 SQL 对照。上游默认开放无规则表，项目须显式授权，缓存命中也要授权。自动存盘与代理路由不属于引擎 |
| serv/artifact_overlay 103、114、173、176、276、279、292、328、331、334、350 | 上游自动分流到个人或全局目录，支持同名覆盖、片段导入和工作流。项目由宿主显式选集，三库核对个人与全局不同结果、片段完整性和跨集拒绝，见[文档集隔离](22-compatibility.md#文档集隔离与跨库重启)。自动学习和工作流目录不进入引擎 |
| serv/artifact_overlay 128、131、141、148、475、491、739、753 | 上游按所有者计额度、目录遍历越过默认页长、快照复用。项目按集合计操作与片段，检查超限拒绝和五个命名操作，见[配额与目录切换](22-compatibility.md#文档配额与目录切换)。目录不经普通行分页，不提供 NanoDB 根 |
| serv/artifact_overlay 381、384、388、405、417、439、536、544、593、619、633、697 | 上游投影隐藏所有者标识、限制 JSON 和正文长度、变更后刷新。项目管理面只给签名、片段和摘要，版本发布后替换，见[外部发布](22-compatibility.md#外部发布与文档目录摘要)。不复制私有投影、截断规则或查询助手 |
| serv/artifacts 21、70、112、200、223 | 上游初始化文件、隔离用户保存项、锁定类别禁止写删。项目用独立文档集隔离，运行期无增删文档的业务根。类别锁和存储迁移属于宿主 |
| serv/config_saved_queries 15、16、22、41、47 | 上游修剪正文、拒绝非法路径、写入和移除文件。项目只登记完整文档，不接收文件路径，按[版本](22-compatibility.md#注册文档版本)替换，文件更新协议不适用 |
| serv/revision_signal 19、30、38、49、83、256、265 | 上游内部修订信号不对公众或管理员开放，私有读取可越过默认页长，漏通知时扫描存储。项目没有该内部表、角色或目录根，宿主按已发布版本换代，直接改底层存储且未发布不保证生效。未将宿主扫描计作订阅通过 |

## 服务端权限和配置发布 {#suite-service-roles}

以下 78 个位置沿用固定上游行号，省略 `_test.go`。同一文档的不同调用分别列入。三库执行见[角色与首次启动](../../internal/graphjintest/service_roles_test.go)、[外部源上下线](../../internal/graphjintest/remote_test.go)、[数据源权限](../../internal/graphjintest/source_access_test.go)和[工作区版本](../../extensions/console/workspace_test.go)。涉及身份的测试直接注入宿主确认的身份，不计作上游登录协议验证。

| 文件及行 | 上游原预期、项目契约与依据 |
|---|---|
| cmd/agentic_roles 139、157、179、182、188 | 上游按地区限制销售、按本人邮箱限制代表、对销售隐藏工资表和目录项。TestServiceRoleScopes 用两份公开 schema，销售见 1、3，合计 400，代表见 2、4 且叠加 EMEA 后为空，管理员见 1–4。检查工资查询、不可见根的自省和零 SQL 拒绝。上游代理目录由实例自省替代 |
| cmd/agentic_roles 423、425、426 | 上游将企业账户过滤传给两张子表，显式放开后发票总额变为 700，订阅表隐藏。项目按[已登记关联](../policy.md)启用 Inherit。按独立 JOIN 和子查询核对发票 1、3 及账户计划、两行合计 400、订阅表一行。取消发票继承仍保留租户条件，核对三行合计 700。隐藏的订阅表统计零 SQL 拒绝 |
| cmd/agentic_access 83、84、93、230、231 | 上游切换订单可见性，客户表保留，隐藏表与不存在的表同样不可读。项目用实例控制发布范围，在两份真实自省中检查根，对照有权订单及两份客户查询，隐藏订单和不存在的 nosuch 均按标准校验拒绝。TestHiddenSourceTables 另验证隐藏与物理缺失。代理目录和访问设置页面由宿主负责 |
| cmd/agentic_access 149，cmd/agentic_roles 196、200 | 上游调整表和角色后保留任务。任务是代理服务的内部数据，不在引擎中建表或增加 gj_task |
| cmd/agentic_accounts 90、271，cmd/agentic_first_boot 67、87、110 | 上游匿名读失败，成员和管理员可读，初始禁止写。TestServiceFirstBoot 对照两行有序结果，同一正文切回匿名零 SQL 拒绝。只读实例即使配置了可写列也要拒绝插入，核对错误全文、空数据、零 SQL 和库内总数 |
| cmd/agentic_accounts 62、162、281，cmd/agentic_first_boot 63、94，serv/auth_store 530 | 上游限制配置和目录访问，禁止读取会话表。项目业务实例不挂管理接口，六份原文对应的根均不出现在自省中，提交时校验失败且零 SQL。管理权限由工作区 Identify 独立检查。账号邀请、密码登录和上游私有会话表不移入引擎 |
| serv/source_mode_http 41、135、211、267、268、274、300 | 上游按账户过滤，缺少身份不能用参数补齐，首角色与管理员并集行数分别为 2 和 3。宿主决定生效范围，项目交替执行相同文档验证 2、3、2。成员 1 与支持人员 2、3 合并后仍需满足账户条件，逐行对照 1 → 1、3 → 1。受限实例没有 accountId，显式查询报错。TestSourceModeGrants 另验列范围。角色选择与令牌验证属于宿主 |
| serv/source_mode_http 65、81、132、139、210、464，serv/security_roots_access 41、51、78 | 上游按角色开放目录、安全摘要和配置，记录脱敏拒绝事件，支持配置覆盖。项目业务实例无这些系统根。管理端权限与业务端独立，见[控制面](#surface-control)。上游运行时事件格式、根级别开关与安全报告不适用 |
| serv/agent_config_guard 67、169、226、332、354、369、384、538、614、638、651、661 | 上游拒绝普通用户提议配置、过滤目录和错误提示、隐藏敏感字段。项目不提供代理提案或管理根提示，业务自省只描述所选实例。宿主使用授权后的工作区，凭据留在宿主，见[配置](../config-storage.md)。不使用访问策略替代 schema 隐藏 |
| serv/agent_config_guard 695、784、815 | 上游执行系统根示例、提示拆分混合请求、只展示新增检查结果。项目按已发布 schema 组合查询，TestWorkspaceComposition 验证组合查询和混合突变拒绝。代理诊断文案与规则扫描差异不适用 |
| serv/config_preview_drift 152、162 | 上游添加远程操作取得 Hello，移除后不可查询，其他连接仍在。TestServiceSourcePublication 通过 OpenAPI 扩展发布 forumLatest 并在新一代移除。三库各验证一次 HTTPS、远端查询不执行本地 SQL、完整列表、下线后两份查询均不发请求。原连接的本地查询两次均一条 SQL。由宿主重建实例，不复刻上游源补丁协议 |
| serv/store_config_apply 125、132、150、158，cmd/agentic_connect 203 | 上游在业务只读时另存配置，拒绝过期写入并在重启后保留连接。项目用独立版本存储，预览绑定配置和目录，发布校验版本。TestWorkspaceVersions 覆盖三库和文件，TestWorkspaceRecovery 验证恢复，TestCompilerSchemaPublication 核对第二工作区。上游连接向导、局部补丁序列化不适用 |
| serv/config_mutation_deadline 14–18、52，serv/config 56 | 上游识别配置突变以延长时限，并解析来源授权过滤文本。项目沿用调用方 context，无按根改时限的分支。宿主用类型化 IDSet 表达允许集合，TestServiceRoleScopes 核对交集，无独立过滤字符串配置语言 |
| serv/agent_profiles 126，serv/agent_selection 60、98，serv/service_identity 31、64 | 上游按账号隔离代理资料、过滤代理索引、限制服务身份委派。资料、代理索引和代用户运行属于宿主。项目登记文档按宿主显式选集隔离，见[服务端登记文档](#suite-service-docs)，不从文档推断服务身份 |
| serv/routes_security 42 | 上游在受保护的 OpenAPI 文档路由预置 listUsers。项目 OpenAPI 扩展消费远端规范，不提供该路由。入口认证由宿主负责，不计为扩展操作通过 |

## 跨服务关系、写入和订阅 {#suite-service-stream}

下表列出固定上游的 114 个来源位置。路径省略 `_test.go`。来源包括同一文档的定义、动态调用、片段和宿主行为，不按位置累加 SQL 通过数。新增验证使用[跨服务测试](../../internal/graphjintest/combined_test.go)、[订阅测试](../../internal/graphjintest/service_stream_test.go)和[操作测试](../../internal/graphjintest/service_operations_test.go)。

| 文件及行 | 上游原预期、项目契约与证据 |
|---|---|
| serv/relationship_config 63–66、68 | 上游同时接受表名和关系别名。项目只发布 category 和 item。TestServiceRelations 在没有物理外键的表上配置 Join，以独立 SQL 核对 Cables。另一 SQLite 服务通过网关批量取 item，指向外租户时为 null。两种未登记的旧名均报错且无数据。[单值关系](../gateway.md)的目标主键必须公开为 ID |
| cmd/eval_cross_database_mutation 72、75、77、96 | 上游评估器拒绝内部任务与工单混写，报错点名两根并建议拆分，单独更新成功。项目业务网关不发布内部任务根，标准校验指明未知字段，拒绝前后查询都严格等于 SQL 的 open 和空备注。单独更新返回一行 resolved，SQL 确认备注仍为空。已发布的管理根混写由 TestWorkspaceComposition 另验，未仿制评估器提示 |
| serv/cross_database_lock 66 | 上游正常业务跨库写入后重开连接不得挂起。[TestServiceMutationReopen](../../extensions/gateway/mutation_test.go) 检查两库重开和再写。TestServiceMutations 按文档顺序检查独立提交、部分失败、预校验和两库结果，未承诺分布式事务 |
| cmd/subscribe_live 133，cmd/subscribe 80、140、167 | 上游 CLI 读取实时聊天、两帧用户列表、取消和 HTTP 错误。TestServiceStream 真实 POST SSE，严格比较 next 事件与独立 SQL，外租户更高编号不影响最新聊天。用户从 1 变 2，实例撤回后 complete 和 EOF。聊天流取消后两秒内处理结束。上游取消用占位根 x，改用可持续的合法订阅。无效 x 验证 HTTP 400 和字段错误。命令行参数和模拟服务的 ping 不适用 |
| serv/metric_watch 217、267、269、279，serv/watch_routine 26、145、243、392、396 | 上游定时指标只接收普通查询，游标监控拒绝聚合订阅。项目区分快照与续读。TestServiceMetric 按 SQL 核对四次未结订单数。Execute 拒绝订阅，Subscribe 对总量返回 2、0、1 三个单元素列表。未知根零 SQL。用户游标变量显式声明，删除旁路游标根，PrepareSubscription 返回 users。阈值、代理回答和对话归属由宿主处理 |
| serv/schedule_runner 584、616 | 上游保存工作日时区表达式并回读下次触发时间。cron 计算和任务表属于调度宿主，未将快照或重试当作定时器验证 |
| serv/watch_first_wave 164，serv/watch_seed 170，serv/watches 32、122、132、500、691、795 | 上游要求有效的游标订阅、按所有者隔离、恢复位置和事件分页。TestWatchSeed、TestWatchOwner、TestWatchResume、TestWatchReconnect、TestCompilerSystemSubscriptions 分别核对安装、身份、持久位置、重连及独立流。普通查询不作订阅，非游标快照可用，追加流显式 follow，位置随行返回，见[订阅规格](16-subscription.md) |
| serv/watches 343、2713、2719、2725、2731、2784、2908、2940 | 上游防止跨页依赖环、自引用和同名查询漂移。按[定义与依赖](22-compatibility.md#订阅定义与事件依赖)验证受限条件、已存集合和原事务回滚。TestWatchDependencies、TestWatchPause、TestWatchActive 复核依赖、暂停和实例切换 |
| serv/watches 1090、1095、1100 | 上游清理孤立自动文档，保留用户订阅和普通查询。TestWatchArtifacts 和 TestWatchCascade 直接检查归属、共享引用与删除后状态，见[投递与清理](22-compatibility.md#订阅投递与清理) |
| serv/notifications 69、77、83、86，serv/watches 2987 | 上游仅准标记已读，写错编号或他人的事件均提示不存在。TestServiceEventRead 只开放 seen 更新，拒绝直接插入和改标题。操作要求 expectedCount 为 1，未命中或不可见均为 change target unavailable，逐次查库确认另一租户未改，成功只回一行。普通无数量约束的未命中仍返回空列表。另见[通知重试与归属](22-compatibility.md#通知重试与归属) |
| serv/watch_review 85、125、144 | 上游统一审核入口返回预览及决定。TestWatchFlowReview、TestWatchActionReview、TestWatchRevise、TestWatchFlowOutcome 按公开动作核对单键、修订和完成状态。代理补充说明和私有证据结构不进入引擎 |
| serv/approvals 18、95、188、192、196、461、582、599、626 | 上游预演失败不得进入待审，限制审批根写入，验证决定、允许自动写和观察规则变更。项目用固定写入、版本和动作授权。TestApprovedMutation、TestAgentApproval、TestReviewTransaction、TestWatchProposal 验证预演、拒绝、恢复和归属。宿主决定自动执行限额，见[审批来源](22-compatibility.md#审批来源逐组复核) |
| serv/mcp 114、171、190、482、488 | 上游可禁用原始查询和突变，游标缓存缺失时报错。TestServiceOperations 以文档白名单拒绝原文，以待审上下文阻止插入和删除。普通用户查询显式发布后可读，工具开关和游标编号缓存不适用 |
| serv/mcp 518、521–524、527–531、538–546、636 | 上游按文本识别操作类型。项目以标准文档决定授权，映射至唯一表突变，片段类型改用 Users 并显式引用。注释、换行、片段前置时仍零 SQL 拒绝待审写入。操作名 mutation、普通字符串和块字符串均按查询执行。无效变量类型、非法片段、未发布字段和错误语法校验失败。636 为工具处理损坏 JSON，项目另测相同文本不能作为 GraphQL 文档执行，未模拟工具响应处理 |
| serv/mcp_contract 124，serv/mcp_recorder 61、87、95，serv/experience 48、65、66，serv/managed_artifacts 157 | 上游验证用户条件、记录调用失败、按身份复用历史查询和保存订单。项目把条件放入完整查询，按本实例的数据源和授权执行。TestServiceOperations 比较 Ada、订单状态、账户和订单计数，非法列零 SQL。查询历史挖掘、调用日志和工件路径由宿主处理 |
| serv/internal_store_graphql 17、28、40、78、85、88、132、133、137、144 | 上游内部角色可读受限表并按文本主键写入。项目业务实例无内部根，直接提交均拒绝。另在显式资源上用有类型变量、宿主预置所有者和同一文本主键完成插入、更新、删除，每次严格核对返回列表和数据库内容及数量，不创建内部角色 |
| serv/discovery_coordination 519、520、530，serv/execute_truncation 30、37、62 | 上游刷新后发现新增 email 和改名列 full_name，满页提示可能截断。TestCompilerSchemaPublication 已验证相同 DDL、独立 SQL、发布和第二实例读取 fullName，自动刷新属于宿主。满页提示复用 [PageInfo](22-compatibility.md#执行结果的页长提示) |
| serv/metadata 299、319、337、501 | 上游流程增改删同步目录镜像。工作流是宿主数据，沿用[流程发现](22-compatibility.md#工作流目录发现)对照。未把示例目录搜索计成上游脚本执行或源码镜像 |

## 任务、会话和评估工具 {#suite-service-journal}

以下 80 个位置按上游文件和行号列出，Go 文件省略 `_test.go`。同一语句的重复调用和宿主专属行为只记来源。新增证据见[任务日志](../../internal/graphjintest/service_journal_test.go)、[评估](../../internal/graphjintest/agent_eval_test.go)、[远程读取](../../internal/graphjintest/agent_remote_test.go)和[演示业务](../../internal/graphjintest/demo_test.go)。

| 文件及行 | 上游原预期、项目契约与证据 |
|---|---|
| cmd/cmd_env 22、29，cmd/eval_author 172，cmd/eval_external 147、190、279、280、340，cmd/eval_pool 28，cmd/eval_serve_wiring 201，serv/eval_score_http 21、36 | 上游将计数用于环境、评分和并发评估。TestAgentEvaluation 严格核对计数列表，未知根 nope 在 SQL 前拒绝。克隆环境、评分与报告属宿主 |
| cmd/eval_authored_e2e 261 | 上游内联读取文件。项目只发布类型化文本，TestAgentEvaluation 核对 policy-overview.md 和 SLA 内容，只开一次文件，无 SQL |
| serv/corpus/001.gql 1 | 与 core 语料相同。TestReplay 对照 query_relations 的 SQL，限制 20 ≤ id < 28，价格降序，去重后依次为 27、20，平局保留 20 |
| serv/outcomes 14、22、23、27、58、192 | 上游按路径与阈值判断任务结果。TestAgentEvaluation 核对总数和已关闭数，计数为零也返回含一行的列表，无选择条件删除被拒绝。JSON 路径、时间和评分由宿主处理 |
| cmd/demo_failed_write 65、236 | 上游失败后修正付款和工单。TestDemoWorkload 核对未知 paymentReference 和 notes 无 SQL，修正后核对 900001、480000、引用、时间、解决说明和计数从 0 到 1。枚举见 TestAgentValues，修复提示属宿主 |
| cmd/eval_integration 106、215、274，cmd/training_tasks 55、68 | 上游评估命名读取、无效根、付款权限及训练写入。TestAgentEvaluation 检查命名读取不自动登记、拒绝时无 SQL 和授权结果，训练数据按实际入库行核对 |
| cmd/eval_integration 411、554，cmd/demo_catalog_evidence 90、148 | 上游检查监听登记、健康路由及目录样本。项目将业务取样与管理目录分离，见 TestAgentCatalog、TestAgentValues、TestAgentRemotePath 和[目录样本](22-compatibility.md#目录样本与加载通知)。CLI 和服务状态属宿主 |
| cmd/training_tasks 90、94、107、110 | 上游读取最新事件并确认已读。TestAgentPostState 按 createdAt 排序，隔离另一租户更新的事件，验证未读列表从一行变空及已读结果。续读见 TestWatchResume，未隐式追加游标字段 |
| cmd/eval_reset_race 91、92 | 上游重置运行中的环境。TestCancelDuringSnapshot、TestWatchActive 和 TestWatchReconnect 覆盖取消、停用和重连授权。替换数据库文件由宿主管理 |
| cmd/mcp_artifacts 78、137 | 上游预览和导入 user_lookup。TestCompilerDocumentVersions 和 TestServicePublishedSelection 以不可变版本验证替换与选择，Git 导入和预览属宿主 |
| cmd/demo_account_health 135、147、199 | 上游展示账户健康关联。TestDemoEvidence 核对 Meridian Robotics、Avery Chen 和四行顺序 red 4、green 0、yellow 1、red 3，精确检查一次 SQL 和一批加载键。替换加载器数据后得到 blue、Operator Own、9。传输见 TestAccountSources，演示服务启动属宿主 |
| cmd/cmd_demo 386，cmd/postgres_store 153、357，cmd/start_config 446、590，cmd/sample_data 174 | 上游启动后读取咖啡示例。TestDemoEvidence 对照 SQL 核对客户和三笔订单关联及拒绝路径。启动参数、样本安装由宿主处理 |
| serv/tasks_verify 18、19、356、365 | 上游校验 Late 任务验证器。项目显式登记命名读取，未登记读取和写入在 SQL 前拒绝，验证器 JSON 解析属宿主 |
| cmd/postgres_store 183、195、226–229、405、411 | 上游验证共享存储及私有表。TestServiceJournal 重建第二个引擎读取同库持久数据，核对新增前后三行、四行及私有根和 schema 参数被拒绝。未模拟登录与进程重启 |
| serv/tasks_flow 23、38、44、57 | 上游单对象插入并写 task_id。项目用单元素列表及 task.connect，TestServiceJournal 对照租户内 SQL JOIN，另一租户读取为空，关联不存在和跨租户目标均返回 relation target unavailable |
| serv/tasks_notices 127、147、152 | 上游提示依赖语句分类。TestServiceJournal 保留目标中的 insert: 文本，暂停写入时两条读取仍合法。提示文字属宿主 |
| serv/threads_graphql 14、44、80、92、97 | 上游按身份访问会话。TestServiceJournal 核对标题、未读、消息顺序与租户隔离，管理员显式映射到 A。持久消息另见 TestThreads |
| serv/annotations 104、397、410，serv/feedback 46，serv/skills 17、31 | 上游含批注审核、自己消息的评价和个人或共享技能。TestAgentWrites 覆盖暂停写入与归属，TestServiceJournal 验证任务结果，TestRunReview 覆盖审核。评分、技能发布规则属宿主，不向引擎添加业务根 |
| serv/upload_storage 39 | 上游为 multipart 存储路径模板，无可执行 GraphQL 操作，交由上传宿主处理 |
| serv/warehouse_source 146 | 上游依赖环境指定的外部仓库。该仓库方言在三库范围外，不计 SQL 通过 |

## 工作流目录和源码 {#workflow-catalog}

[上游工作流集成用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/catalog_control_plane_test.go#L87-L243)由 [TestWorkflowCatalog](../../internal/graphjintest/workflow_catalog_test.go) 对照。仅在独立测试宿主中执行固定版本的两个函数。没有向引擎或 CMS 注册脚本服务。

| 上游原预期 | 项目契约、理由与核对方法 |
|---|---|
| 91、195 按名称创建和更新，返回单对象、源码摘要和目录修订 | 表突变返回严格单元素列表，使用独立 ID 和唯一名称。Derived 生成目录编号、标题和 SHA-256，预期摘要由外部 shasum 对原文计算并固定。独立 SQL 读取源码、摘要和有序标签。租户修订由 trigger.Open 提供的版本源在提交后读取，创建、更新、删除分别检查非空且变化，避免让客户端写入版本 |
| 125 目录按类型、搜索词和相关度查找，摘要不含源码，授权根返回代码和摘要 | 在专用工作流表按同一完整词组查找，按名称稳定排序并取前五条。另一租户有同标题记录，读者只得本租户的编号、标题与说明，精确核对全部字段。授权查询另验完整源码及哈希，两条读取各一条 SQL。混合目录的评分属于宿主，相关度另见 TestCatalogSearch，不将跨字段搜索视作评分 |
| 168 执行指定工作流，返回名称、成功状态、结果 JSON 和空错误 | 名称对应唯一目标键，变量描述映射为必填 customerId 参数。用授权动作锁定目标并按键和租户从事务读取源码，以隔离的 QuickJS 执行。成功要求无 GraphQL 错误且完整字符串分别等于 `{"customer_id":42,"ok":true}` 和 `{"customer_id":42,"updated":true}`。不维护重复的状态和错误字段。只读身份读取源码、执行、增改删全部拒绝且零 SQL |
| 225 删除后返回名称、删除标志和修订 | 项目返回被删行名称列表。直接查表确认零行，目录查询为空列表，修订变化，再执行得到 action targets unavailable，无数据且处理器累计只调用两次 |
