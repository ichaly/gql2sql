# 表写入

[写入生命周期](dbhooks.md)补充约定。单主键受管表支持单条写入和按键批量修改。仅启用版本检查的表需要 `expectedVersion`。批改将每项版本与主键配对，在锁定与更新时同时检查，任一冲突整批回滚。通用写入阶段通过 `Schema.OnWrite` 登记。

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

按主键更新或删除与等价的单列过滤走同一谓词编译。仅在写入和读取授权范围一致、方言支持且选择集允许时直接回读。删除需要回读时保留删除前的可见结果。[本轮复核](core-review.md#engine-paths)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

跨服务写入见[服务事务与执行顺序](../gateway.md#跨服务突变)。[外部突变](../extensions.md#外部突变的事务边界)必须独立执行。同一服务的多个表写入仍打包为一次请求，前一服务失败时后面的服务不执行。

[编译器写入对照](22-compatibility.md#编译器写入与聚合约定)保留上游写法作为原始输入，按本项目表根字段和列表结果验收更新、插入、删除及无副作用的拒绝路径。

## 只写结果

表突变公开 `returnRows: Boolean = true`。显式关闭后仍验证选择集，执行原有写入并返回空列表。批量插入无子项、无关联绑定且有输入列时无需取得数据库生成的主键。更新和删除沿用原条件，不附加返回列。逐条变更保留锁定，恢复仍读取授权快照。见[操作示例](../operations.md#写入后不回读)。

## 业务动作的选集回读

已接入 [Access 创建和更新](23-directus.md#访问规则的持久化差异)检验通用需求。宿主动作负责事务内的业务写入并交回受影响主键。引擎从动作所属的表或只读视图生成可自省的列表输出，复用[表突变的回读](../../table_mutation.go)和查询授权。在动作中不拼投影 SQL，不让引擎知道业务表名。

[独立资源](../../action_rows_test.go)和 [CMS](../../tests/cms/content.spec.ts) 覆盖单条、批量、空结果、字段别名与片段、关联、拒绝读字段、租户条件、外部事务及回读失败回滚。按动作给出的键序返回，每次回调上限 200，不受默认页长影响。重复键、缺行及非唯一视图键拒绝整批。只写和空键集不追加回读 SQL，读取简单字段或普通本地关联按批次一次回读。接口见[扩展文档](../extensions.md#业务动作返回资源记录)。删除继续使用原撤销动作。

## 按条件选择动作目标

[Action.ByQuery](../extensions.md#按条件选择动作目标)将表查询条件转成回调已有的批量主键输入。显式主键路径不增加查询。按条件路径复用列表编译器的谓词、单值关联排序、跨字段搜索、全文检索、相关度、分区校验和授权。默认只投影主键，按列表与动作行范围的交集在同一事务中选键。省略页长和预期数量时取至多 201 条检查上限。指定预期数量时，选键不超过预期数量加一，同时遵守显式页长。空结果不执行写入和回读。筛选能力由引擎提供，宿主负责联合视图对应的来源锁和跨表修改。筛选后成员发生同数量替换时，计数检查无法识别原成员。

[按条件操作](21-cms.md#按条件修改与撤销)先固定排序和完整目标集，再按每批最多 200 条执行。一次选择可跨多批。所有批次执行成功后才按回调返回的键序回读。只写模式同样检查全局重复键。后批失败时引擎托管事务回滚。

当宿主登记 TargetFields 时，选择查询一并读取映射列并按列表策略授权。引擎将同一选择的全部原值一次交给回调，处理器按需分批写入。用于[跨页移动和删除文件夹](21-cms.md#文件夹按条件操作)。见[三库验证和选择开销](22-compatibility.md#动作原值与跨页文件夹)。

设置 [UpdateTargets](../extensions.md#按条件选择动作目标) 后，可为上述查询提供 `patch`，要求同时给出 `expectedCount`。动作授权、列表选键、普通表更新分别校验。选中后保留原快照，按主键核对可写行数并应用更新，再执行一次动作。显式 items 不接受 patch。见[独立资源测试](../../action_rows_test.go)。

[受限更新与删除](../../mutation_scope_test.go)在两个租户中使用同名目录和关联筛选，按独立 SQL 核对落库范围、返回值和授权次数。写入直接复用本次请求已授权的条件。若数据库使用位置参数，更新值在条件参数之前绑定。需要锁定目标或再次读取时仍在同一事务中执行。

## M01 单条与批量新增 {#m01}

需要处理实际新增的主键时使用[新增后的事务内处理](../transactions.md#新增后的事务内处理)。嵌套新增按表触发，冲突回读、更新不触发。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: [{id: 4, name: "水"}, {id: 5, name: "奶"}]) { id } }
```

- 变量 `{}`
- 预期结果　返回 4、5 两行。单条对象按 GraphQL 列表输入规则处理，仍返回列表。
- 执行检查　同一输入定义。每行可独立省略可选列。相邻同列行合并写入，批次冲突全部回滚，不依赖数据库隐式返回顺序。
- 原文与断言　[Example_insert](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L17) · [Example_insertBulk](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L461) · [Example_insertInlineBulk](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L374) · [Example_insertWithCamelToSnakeCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L801) · [Example_insertWithTransaction](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L282)

[数据库生成主键](../../write_relation_test.go)以三条无编号记录验证批量新增，返回按分数降序排列，用独立 SQL 核对编号和分数。另测生成父键后子项绑定、主键提供不一致、唯一约束冲突与禁止排序时回滚。写入的 `orderBy` 复用查询排序输入，仅读取受影响的可见行，删除按删除前的快照排序。

## M02 输入校验和预设值 {#m02}

项目在首个无效输入处返回错误，保留上游汇总错误的原始预期。专项逐个校验六次失败均无数据 SQL，合法请求核对完整返回值。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: {id: 4, name: "水"}) { id } }
```

- 变量 `{}`
- 预期结果　新增 4，由宿主绑定租户 A。空白名称按示例业务约束拒绝。
- 执行检查　租户不在公开写入类型内，拒绝篡改。业务校验失败不得落库。
- [宿主输入校验](../transactions.md#写入输入校验)将规则注册在表突变上。三库[上游数据测试](../../tests/graphjin/replay_test.go)读取 `Example_insertInlineWithValidation` 的变量。缺失姓名由 GraphQL 必填变量拒绝，提供姓名后拒绝错误邮箱，修正邮箱后拒绝编号 1007 的纯空白姓名。另测空邮箱、超过 100 字符的邮箱和编号 1006。六次拒绝均为零条数据 SQL。修正后新增成功，独立 SQL 核对编号、姓名和邮箱，随后回滚。上游客户端声明的 `@constraint` 和一次返回多个错误的格式未对齐。
- 预设验证　[宿主适配](../../tests/graphjin/roles_test.go)把上游单个 `$user_id` 新增预设映射到 `Resource.Presets` 和 `Grant.Match`，取值来自可信身份。两种列名写法在测试桥归一，生产 schema 只公开一种。三库显式重放 `Example_insertWithPresets` 和 `Example_insertWithCamelToSnakeCase`，保留原始商品和关联账号断言。原文缺少变量声明，仍被拒绝。SQLite 原始种子的旧标签是普通文本，不能当作 JSON 数组读取。
- 原文与断言　[Example_insertInlineWithValidation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L331) · [Example_insertWithPresets](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L410)

### 按请求提供新增默认值

[三库测试](../../validation_test.go) 覆盖一次批量回调、显式 null 和 0、嵌套新增、upsert 两个分支、校验、列授权和重复注册。关联场景覆盖显式连接、清空、跨租户拒绝和 upsert 保留原关联。独立 SQL 核对写入结果，非法默认字段和校验失败不执行数据 SQL。用 [InsertDefaults](../transactions.md#新增默认值) 配置可覆盖的标量值或关联 ID，强制预设仍由行策略处理。

## M03 主键更新 {#m03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation Rename($id: ID!) { products(id: $id, update: {name: "绿茶"}) { id name } }
```

- 变量 `{"id":"1"}`
- 预期结果　返回 [{"id":"1","name":"绿茶"}]。不可见 3 得 []。
- 执行检查　复用更新谓词与写权限，检查修改后可见性。禁止 id 和 where 并传。
- 原文与断言　[Example_update](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L61)

[三库对照](../../tests/graphjin/replay_test.go)从上游变量读取商品编号、名称和描述。将预期单对象包为一项列表，再核对返回的编号、名称以及独立 SQL 读出的描述。SQLite 和 PostgreSQL 通过 `RETURNING` 执行 1 条数据 SQL，MySQL 更新并回读共 2 条。

## M04 条件修改与保护 {#m04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(where: {price: {lt: 15}}, update: {price: 12}) { id price } }
```

- 变量 `{}`
- 预期结果　仅 1 改为 12。省略条件或传空条件必须失败。
- 执行检查　在事务中固定可写集合，拒绝同时传两个动作。不能把空条件折叠成全表更新。
- 原文与断言　[TestWritableDB_MutationsAllowed](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L228)

## M05 按主键写入或更新 {#m05}

[编译器写入专项](22-compatibility.md#多角色授权与自省示例)核对带 where 的 upsert 拒绝、显式主键的两个分支、删除前值和 M06 唯一键回读。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(upsert: {id: 1, name: "新茶"}) { name } }
```

- 变量 `{}`
- 预期结果　已存在则更名，换成 4 则新增。
- 执行检查　新增和更新权限均须通过，冲突目标必须是授权主键，禁止跨租户抢占。
- 原文与断言　[编译器 upsert 样例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/mutate_test.go#L9)

## M06 冲突取已有行 {#m06}

[宿主预设](22-compatibility.md#按宿主预设判断唯一键冲突)可以提供全部或部分唯一键。冲突回读必须使用实际写入值，查询时检查所有公开目标列的过滤权限。唯一键包含隐藏租户列时，归属由 Grant.Tenant 确定，新增和回读均须授权。自省只列出「租户（服务端）」和其余成员。见[租户唯一键](22-compatibility.md#租户唯一键和订阅初始化)。

[非目标约束专项](../../tests/graphjin/conflict_test.go)使用上游 categories 原表。101 字符名称触发长度检查，核对 PostgreSQL 23514、MySQL 3819、SQLite ErrConstraintCheck 和对应约束。客户端仅收到 operation failed 且无数据，SQL 确认零行。合法重试与同键不同名称请求都返回首次写入的单元素列表，每次独立读取数据库确认原值。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，仅用于单行新增。三库均支持显式主键和唯一键。MySQL 省略主键要求 AUTO_INCREMENT

```graphql
mutation { products(insert: {id: 1, name: "新茶"}, onConflict: get) { name } }
```

- 变量 `{}`
- 预期结果　仍返回茶，记录不变。无关唯一约束错误必须保留。
- 执行检查　并发插入只能出现一个胜者，其余请求在授权后回读。[三库竞争测试](../../conflict_test.go)使用八个并发调用者，核对不同租户、读写拒绝、其他唯一键、嵌套新增回滚和独立 SQL。PostgreSQL 额外等待数据库报告另一条 INSERT 正在被获胜事务阻塞，再提交获胜者，检查单独回读语句可见已提交的数据。
- [唯一键回读](../../conflict_test.go)　使用数据库生成主键，按邮箱或地区与本地编号组合判断冲突。验证八路并发、同一行的跨租户请求、拒绝按邮箱过滤、空值或多组候选时零 SQL 和目录快照恢复。单行新增与冲突都使用一次写入与一次授权读取。PostgreSQL 和 SQLite 使用 RETURNING，MySQL 成功后取 LastInsertId，冲突时仅接受与目标表和索引名一致的 1062 错误。原元数据批量查询保留索引名，排除前缀和表达式索引。遇到已有记录时按唯一键查找，避免在同一语句快照中读取未提交的胜者。
- [三库原查询专项](../../tests/graphjin/conflict_test.go)　保留原请求、六个竞争者和禁止 UPDATE 的触发器。MySQL 上游 users.id 没有自增，在隔离的 LIKE 副本上仅补齐主键自增。逐一核对所有响应和独立 SQL 读取的唯一记录。另在第一个事务提交前确认第二次 INSERT 已到达。PostgreSQL 检查 pg_blocking_pids，MySQL 核对 InnoDB 阻塞事务编号，SQLite 通过连接授权回调观察 INSERT 准备并确认持锁期间未提前返回。SQLite 的观察不能直接读取锁等待关系。
- [上游并发断言](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L146-L211)以查询文本中的 `_gj_inserted_0` 和等待事件判断是否到达冲突点。2026-12-16 在独立 PostgreSQL 12 + PostGIS 3.3 上加载固定版本原表和种子，提取同一个突变并经自省转换。持有未提交的唯一邮箱，发起第二次新增。在 `pg_blocking_pids` 确认阻塞者是第一个事务时，等待语句没有该标记。提交后回读一行，编号为字符串 `9800123`，邮箱和姓名均为获胜记录的值。独立 SQL 核对该行仍存在且未被覆盖。上游还要求数字编号，严格回放仍记失败。持续回归由 [checkConflictWait](../../conflict_test.go) 使用数据库报告的阻塞关系验证。
- 边界　依赖数据库事务隔离级别。持有旧快照的外部事务需要调用方处理序列化冲突或重新开始事务。本例没有验证与并发删除交错的场景。
- 原文与断言　[TestInsertOnConflictGetHandlesConcurrentSQLiteWinner](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L227) · [TestInsertOnConflictGetPreservesUnrelatedConstraintErrors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L135) · [TestInsertOnConflictGetRetriesPostgresStatementSnapshotRace](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L156) · [TestInsertOnConflictGetReturnsStoredRowUnchanged](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L57)

## M07 异值批改 {#m07}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(changes: [{id: 1, patch: {price: 11}}, {id: 2, patch: {price: 22}}]) { id price } }
```

- 变量 `{}`
- 预期结果　回读 1 为 11，2 为 22。重复键拒绝。
- 执行检查　按键匹配，禁止笛卡尔更新，批量处理避免逐行 SQL，失败回滚。
- 原文与断言　[TestBulkUpdateMatchesRowsByPrimaryKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L490)

[带条件的批量更新](../operations.md#写入)在锁定主键时同时计算条件。每项可用 `expected` 检查该行原值，复用过滤字段权限，任一不符时整批失败。三库并发写同一快照只允许一个提交，冲突时只读一次，不执行派生输入处理。可写但未命中的行不进入写入和回读，主键缺失或跨租户仍拒绝整批。[TestAdminOperations](../../backend_test.go) 核对乱序输入、不同列、字段拒绝、空条件、未传变量、跨租户和 SQL 次数。[TestDerivedWritePaths](../../cms_test.go) 核对跳过的行不会消费暂存输入。

[上游编译器用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/bulk_update_dialects_test.go#L15-L46)按 SQL 字符串检查主键连接。[三库执行对照](../../tests/graphjin/compiler_test.go)读取两份原始文档，按自省转为 `changes`。编译器使用的名称 `a`、`b` 不满足集成库的名称长度约束，整批拒绝且不标注具体行。改用 `aa`、`bb` 后，带 `where` 和省略 `where` 都只更新 1、2 号商品。每次锁定、合并更新、回读各一条 SQL。独立 SQL 对照全部 100 行。该对照不计入上游原断言统计。

[批量修改失败的输入位置](../operations.md#批量修改失败的输入位置)使用提交时的下标。[TestChangeInputPath](../../validation_test.go) 在前一根已更新后触发错误，核对别名、原始错误码、过滤前的序号和整笔回滚。重复主键、空修改、非空列传 null 和无效条件可定位。过期快照、跨租户目标和合并 SQL 约束冲突不返回具体下标。[TestSnapshotRestore](../../snapshot_test.go) 核对恢复操作不暴露内部批改路径。

[上游批改输入检查](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/bulk_update_test.go#L85-L148)在同一文档下复用多组数据。回放器从 Go 语法树提取八组变量，分别检查缺少主键的两种写法、空列表、后续项缺列或多列、非对象、嵌套变更、内联列表。另查单对象无条件更新。兼容转换或实际 GraphQL 校验拒绝时均为零条数据 SQL。原始接口要求同列，原生 `changes` 允许逐项使用不同补丁。上游无条件批改只选 id 的文档也以双字符名称核对全部 100 行。

[输入位置](../operations.md#批量修改失败的输入位置)在绑定阶段复用写入字段定义。三库测试覆盖反向新增中的无效正向关联、过滤后的自定义文本、JSON 替换超过 200 行、无效成员合并。批量目标不可用仍由共享检查处理。

普通表的逐行更新与示例宿主的访问规则共用 [catalog.CaseAssignment](../../catalog/catalog.go)。它按主键生成单列 CASE 赋值表达式，未命中的行沿用原列，参数按主键、值的顺序绑定。普通表继续使用已有类型转换与 JSON 合并。示例宿主只负责三张业务表的锁定、原值校验、主体转移和字段映射。字段统一赋值时只绑定一个值。调用方须限定写入范围并在事务中执行，生成表达式本身不做授权。

- [嵌套新增与批改](../../tests/graphjin/qcode_conflict_test.go)　同一突变先新增父子记录，再按 expected 批改两行。次行条件失配时所有写入回滚，提交通知为零。成功后按 id 降序返回两行，冲突重试只回读已更新的记录。

### 有序集合移动

`Table.ManualOrder(ctx)` 与执行路径共用排序字段的读取和移动授权判断。[moveTo](../operations.md#手动排序) 与 `changes` 共用写入校验、派生列、批量赋值和变更跟踪。先在授权交集内按主键顺序锁行，再按已锁定的值稳定排序。仅写入变化行，按每批最多 200 项分批，所有批次处于同一事务。[三库用例](../../manual_order_test.go)覆盖重复值、空值、跳号、反向移动、拒绝读取和修改、跨租户、不在可读范围的主键及后续根字段失败回滚。

[并发和分配验证](22-compatibility.md#手动排序的锁与分配)检查同时新增的空排序值、整数上界、两次移动共用事务时的文本主键。驱动返回的主键字节须在读取下一行前复制，写入批次和最终校验只保留独立的字符串。复用缓冲前清空行和键。超过 32,768 行容量或 1 MiB 主键容量的缓冲直接释放给垃圾回收器，不作为接口上限。

## M08 多根删除 {#m08}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { first: products(id: 1, delete: true) { name } second: products(id: 2, delete: true) { name } }
```

- 变量 `{}`
- 预期结果　本例移除引用约束数据，分别返回茶和咖啡。回读均为空。
- 执行检查　事务内保留删除前授权快照，拒绝 delete: false 和空筛选。
- 原文与断言　[TestMultiAliasDelete](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L422)

### 更新和删除的行数检查

[写入参数](../operations.md#写入)中的 `expectedCount` 复用已授权的 `where` 谓词，按主键顺序锁定至多比期望数多一条的记录。少于或多于指定数量时，在绑定有副作用的输入及写入前返回相同的冲突错误。与 [M09](#m09) 一样，独立执行的其他根字段一并回滚。三库 [TestAdminOperations](../../backend_test.go) 对照独立 SQL 验证数量、跨租户筛选、相同值更新、变量缺失和两根回滚。应用示例见[媒体混选](22-compatibility.md#媒体混选)。

不回读且不带关联写入的更新或删除允许 `expectedCount` 跨过 200。先锁定完整集合，再把同一补丁按主键分批应用。每批最多 200 个键，复用赋值参数，不重新按已改变的字段筛选。成功严格返回空列表。需要回读或同时写入关联时仍限制在 200 行以内。三库 [TestCheckedBatchWrite](../../backend_test.go) 验证 201 行的两批更新与删除，每个操作一次查询和两次写入。第 201 行约束失败时整笔事务回滚。

## M09 多根顺序与回滚 {#m09}

[上游多别名对照](../../tests/graphjin/replay_test.go)的 `alias_updates` 在 SQLite、PostgreSQL 和 MySQL 分别回放两根与三根更新。每例从真实自省补齐变量声明，在同一外部事务执行上游变更和恢复文档。每次写入独立查询商品名称，核对 87、88 以及 81、82、83 号商品和各别名的一项列表，结束后回滚测试事务。原断言尝试将每个根解码为单个对象，继续保留差异。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { a: products(where: {id: {eq: 1}}, update: {price: 11}) { price } b: products(where: {id: {eq: 1}}, update: {price: 12}) { price } }
```

- 变量 `{}`
- 预期结果　a 得 11，b 得 12，最终为 12。向第三根注入约束失败后恢复 10。
- 执行检查　串行执行且中间返回值不能被后续写入覆盖。检查外部事务归属。
- 原文与断言　[TestMultiAliasUpdate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L294) · [TestMultiAliasUpdateThreeRoots](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L359)

### 最终状态校验

[ValidateRows](../transactions.md#事务内结果校验) 由 [TestValidateRows](../../write_relation_test.go) 在三库核对。关闭回读新增父子行仍能拿到两个生成主键。两个根先后互换标题只校验一次。批改、新增、嵌套修改和按条件更新产生重复标题时拒绝整笔写入，用独立 SQL 检查旧标题及父行名称。没有目标行时不执行回调。

### 一次创建父记录和子记录

可写的单列外键指向父主键时，父表 insert 输入可自省到对应的反向列表。子输入不提供回指父记录的字段，由引擎绑定新主键。子行可使用数据库生成的主键。正反向新增共用八层上限，不自动穿过中间表。同层同一关联在一次批量新增中合计最多 200 个子项。详见 [N02](15-nested-mutation.md#n02)。

```graphql
mutation {
  folders(insert: {name: "x", entries: [{title: "a"}, {title: "b"}]}) {
    name entries { title }
  }
}
```

[三库测试](../../write_relation_test.go)核对逐行创建授权、父键绑定、租户范围和失败回滚。多父记录按关联合并写入，测试中两次写入、一次外键检查、一次关联回读。主键冲突返回已有记录时不追加子项。

## 快照恢复

通过 [Schema.Restore](../../snapshot.go) 在现有表突变上显式登记 `restore`。输入指定记录主键、版本主键和非空 `expected`，示例见[从只读快照恢复](../operations.md#从只读快照恢复)。历史记录和目标分别授权。目标的条件匹配、写入锁、字段校验、关联解析和返回值均复用 [M07](#m07)。不登记时没有该参数。

[独立测试](../../snapshot_test.go)在 SQLite、PostgreSQL 和 MySQL 验证恢复外键、清空关联和写回 null。拒绝不存在或归属错误的版本、历史行过滤、历史列撤权、目标写入拒绝、两表授权租户不一致、关联记录不可访问、混用写入操作、空条件及过期原值。第二次恢复失败时回滚同一突变中先前成功的恢复。另核对不可写列、主键、归属列与不存在的列不能登记。
