# 权限与租户

[写入生命周期](dbhooks.md)补充约定。托管列不能由客户端或写入策略覆盖。启用软删除后，读取和关联统一排除已删除行。`restore` 和 `purge` 要在 `Operations` 单独声明并按各自动作授权，保留租户和行条件，且仅匹配已删除的行。

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## 字段用途与操作范围

[字段检查](../../policy_fields_test.go)分别保留返回、筛选、聚合、输入四种用途。策略调用 `Access.Fields()` 时才生成独立的有序并集。同一字段参与多个用途时只出现一次，修改并集不影响原始切片。[公开命名](01-naming.md)与权限标识分别校验。

[标准操作](../../readonly_test.go)使用 `Resource.Operations`，自动发现和显式资源的删除默认值见[声明可用操作](../discovery.md#声明可用操作)。未开放时自省中无删除参数。开放后由策略拒绝的删除不能改变数据库记录。[控制台](../../extensions/console/workspace_test.go)不能超出宿主允许的操作。

## 角色查询与身份有效性

对照 [role_query_graphql_test.go](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/role_query_graphql_test.go)。[三库专项](../../tests/graphjin/role_lookup_test.go)用 Authenticate 在当前 Runner 上执行宿主私有 GraphQL 文档，业务 schema 仅发布 id 和 email。角色列和匹配规则留在宿主。固定来源的七处文档中六处用于正反例，第 108 行关联字符串规则的初始化错误，项目没有同样的配置语言，不计为已执行。

| 原预期 | 项目预期及理由 |
|---|---|
| 角色值命中或编号小于 10 时取得管理角色 | 宿主使用类型明确的条件。原有 1、20、30 号加上仅满足一个分支的 5、40 号，共五个身份。对目标 1 和 20 各检查一次，独立 SQL 按请求主键和角色范围取交集。每次一条身份查询、一条业务查询 |
| 角色列字面值 admin 仍使用普通角色 | 不能根据同名文本授予权限。普通身份请求 1 得到空列表，请求 20 得到完整单元素列表 |
| 身份查无记录时默认普通角色 | 本例要求现存账号。按项目会话契约返回 session expired，无数据，只有身份查询。已订阅账号删除后下一轮同样终止 |
| 多行时对外报告角色查询细节 | 宿主拒绝歧义，OnError 收到具体原因，客户端收到 operation failed，无数据且不发业务 SQL |

首次独立 SQL 错把管理权限映射成只请求管理员自身。改成同时约束实际请求主键和可见范围后，三库竞态通过，未变更引擎授权逻辑。

## 只写权限

[只写结果](14-mutation.md#只写结果)允许独立授予写权限。没有列表权限时，默认突变回读失败，整个操作回滚。显式关闭回读后不执行结果投影，租户范围及条件检查仍生效。

## H01 角色合并与行范围 {#h01}

宿主可以在同一事务[批量检查读取范围](../transactions.md#批量检查读取范围)，按实际接收人的字段和行权限筛选可见主键。

[字段覆盖检查](../policy.md)按本次访问把物理列映射到公开名。宿主在同一行范围内合并字段，多个范围分别验权。[三库对照](../../tests/graphjin/qcode_access_test.go)使用 [GraphJin 的三个过滤片段](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/role_union_internal_test.go#L14-L16)。价格大于 10、名称等于 x、指定用户各自构成行条件。独立 SQL 按编号检查组合后的 4、5、4、6 行及全部名称，重叠记录不能重复出现。财务单角色可读取价格和总额，合并后缺少对应列授权时，投影、筛选、排序和求和都返回 access denied 且零 SQL。不同范围分别只允许编号、名称时不能跨行合并。空分支列表只返回空列表。

上游相同过滤器可以合并列。项目先由宿主确定哪些授权在同一行适用，再做字段检查，保持已有 ReadRanges 各规则独立限制列的契约。CMS 的主键、分类和作者规则留在[示例宿主](../../examples/cms/policies.go)。三库策略、角色层级与限制专项竞态通过，另有每库六项 Chromium 专项。上游角色缓存、写入、函数开关和限额不由这三条片段证明。

Apple M1 Max 上四列、四组映射，三轮 300 ms 的中位数，原内联判断 143.2 ns，通用方法 147.3 ns，两者均为零堆分配。用 [BenchmarkCoversFields](../../policy_fields_test.go) 测试，不含身份读取和数据库访问。

[角色合并对照](22-compatibility.md#分页变量、复合路径与角色合并)使用 [ReadComparison](../policy.md#只读比较) 合并金额阈值和文本前缀。宿主仍需核对每个参与角色允许读取的列。

[GraphJin 合成表](../../tests/graphjin/replay_test.go)的 `current_user` 在三库以 `me` 公开当前账号，隐藏用户原表与敏感列。四个账号并行查询，调用者变量不能改变身份。`transfer` 同时订阅两个账号的商品列表，在库中改绑一件商品。分别查询每个账号名下该商品的数量，对照两个订阅的首帧和改绑后的新帧。该独立测试保留列表契约，未将上游 `@object` 计作通过。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products { id } }
```

- 变量 `{}`
- 预期结果　宿主只授予 A 的 1 时仅得 1。授予 1、2 两行时仍不得返回 3。
- 执行检查　身份从上下文获取。由宿主给出最终授权，核对上游多角色合并、分组和优先级差异。
- 原文与断言　[Example_queryBlockWithGraphQLRoles](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2179) · [Example_queryBlockWithRoles](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2139) · [Example_queryWithUser](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L163) · [Example_queryUnionRolesFirstModeUnchanged](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L71) · [Example_queryUnionRolesMergesRules](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L36) · [Example_queryUnionRolesWithGraphQLRolesQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L142) · [Example_queryUnionRolesWithSQLRolesQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L178) · [Example_queryWithGroupsFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/role_union_test.go#L95)

[上游角色并集对照](../../tests/graphjin/replay_test.go)配置财务、销售、支持三个角色。财务可见 1、2，销售可见 99，支持也可见 2。GraphJin、独立 SQL 和引擎的 `MatchAny` 返回同样三个编号。加入 `id > 1` 后，按游标逐页得到 2 和 99，两页的总行数和非空编号数均为 2。每页列表与计数合用一条 SQL。上游与引擎都拒绝读取价格。引擎还核对价格筛选、排序及非空计数在执行 SQL 前返回 `access denied`。此处验证宿主传入的最终行与列权限，角色配置解析仍由宿主决定。

[示例访问策略](../cms.md#访问策略)在一次认证查询内合并个人和角色链上的启用策略。先按租户和策略编号去重，再分别读取授权与角色限制，避免两组规则相乘。引擎只使用宿主计算的最终授权。[TestPolicies](../../examples/cms/accounts_test.go)核对无角色个人授权、跨租户拒绝、重复来源、撤销后订阅关闭和分享可见性。字段规则见[按操作授权字段](#按操作授权字段)，任意行条件与字段权限的组合仍需核对。

[可信分组](../policy.md#按可信分组限制读取)在宿主策略提供最终文本集合，列表、主键读取和统计共用绑定条件。[三库测试](../../policy_set_test.go)对照同租户独立 SQL，检查空集合、同名请求变量、重复项、游标范围和写入拒绝。分组样例限单角色和一个 `in: $user_groups` 条件。

多角色读取由宿主按首个命中或合并规则生成 [ReadRanges](../policy.md)。行范围取并集，查询涉及的列须由每条参与规则授权。不同列的条件由宿主使用 [MatchAny](../policy.md#合并多列行条件) 合并。`TestReadAlternatives` 核对租户、公共条件、父表继承、计数、游标和只读条件拒绝写入。[TestMatchAnyWrites](../../policy_set_test.go) 对照独立 SQL 检查成对条件下的更新、删除、空范围和禁止修改条件列。测试适配器仅映射同表整数 id 范围与列白名单，不能混入任意表达式。

### 窗口、聚合与排序的列权限

[关联条件与窗口权限](22-compatibility.md#关联条件与窗口权限)验证子表的行范围先于父表分组和累计生效。仅在关联筛选中引用的价格列同样需要授权。

[编译器授权对照](../../tests/graphjin/column_policy_test.go)从固定上游语料选取 16 份文档。即使响应只包含别名或编号，分区、排序、分组、公式和聚合使用的物理列也要经过授权。按关联姓名排序时分别检查本表外键和关联表姓名。允许外键后仍禁止按未授权的邮箱排序。拒绝时验证策略实际收到的列、统一错误、无数据和零 SQL。允许时对照独立 SQL 的逐行结果及顺序。

### 禁用账号

[测试宿主](../../tests/graphjin/roles_test.go)只接受两份已核对的禁用账号规则，包含指定的身份查询、匹配条件和单表禁止读取。SQL 和 GraphQL 配置都取可信上下文中的账号编号，归一到仅允许读取该编号状态的内部 GraphQL 文档。外部接口只暴露编号、全名和邮箱。无需为每个根字段再次查询身份。变更条件、表名或附加角色的配置不按这两份规则执行。

[TestReplay/account_block](../../tests/graphjin/replay_test.go) 在三库使用同一事务与独立 SQL 对照。启用账号同时读取两个别名，账号和业务各一条 SQL。禁用或不存在的账号只查一次身份，匿名请求无业务查询。伪造同名变量和继承旧授权均无效。事务内停用立即拒绝，回滚后可以建立订阅，随后提交停用，下一轮返回 `access denied` 并关闭通道。上游原断言要求 `{"users":null}`，拒绝行为单独记录。CMS 使用自身的会话过期规则，参见[账号与权限](21-cms.md)。

[校验规则](../cms.md#写入校验)与授权独立。示例宿主在加载有效策略的同一条 SQL 中取回规则，按集合和操作分组。即使另一条策略允许修改，账号仍需满足全部有效校验。引擎在写入回调中传递请求上下文，策略表、合并方式和字段映射均归示例宿主。

## H02 来源与嵌套授权 {#h02}

[数据源权限三库对照](v1-graphjin.md#compiler-sources)在原六张发票上追加两张，分别仅直接账户或订阅账户满足条件。企业角色仍只见 1、3、4，合计 800，普通角色见全部八张。将整表对财务角色关闭后，查询、插入、更新、合并、删除均须返回 access denied、无数据且零 SQL，销售角色仍可读到原值。隐藏表实例与缺表实例的自省结构及相同无效请求的完整错误必须一致。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ categories { id products { id } } }
```

- 变量 `{}`
- 预期结果　禁止读取 2 时，7 下只有 1，8 下为空。禁止整个数据源时返回授权错误。
- 执行检查　对每层附加权限，检查缓存按租户和授权范围隔离。
- 原文与断言　[Example_queryWithRowRulesCarriedToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/source_grants_test.go#L84) · [Example_queryWithSourceAccessGrants](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/source_grants_test.go#L11)

[测试适配器](../../tests/graphjin/roles_test.go)将默认单库的多角色同表授权映射到 H01 的范围规则。已认证单角色还可对不同表配置编号范围、屏蔽表或停止继承。未映射任意过滤表达式及跨库传播。

[关联行权限](../policy.md#继承关联表的行权限)由宿主逐表启用。[三库回归](../../policy_set_test.go)对照独立 JOIN 和 EXISTS，检查父表授权自动限制子表计数与求和、多路径、空外键、四层传播、游标与订阅。附件通过回复、备注、工单继承团队和区域限制。列表、统计、按主键查询在上级拒绝时均不执行数据 SQL。另测第 16 条边的授权仍生效，第 17 条边及并行外键合计超过 200 条时拒绝读取。CMS 在[仪表盘共享](../cms.md#仪表盘共享)中按读者身份启用面板权限继承。

[TestInheritedWrites](../../policy_set_test.go) 将区域、团队和工单串联。标准更新、删除与子表操作的固定条件取交集，批量修改中任一目标不可用则整批回滚。测试还检查允许读取全部启用工单时逐条查询的更新、删除权限和 SQL 次数。CMS 的译文与评论按原文范围继承，见[关联写入与原文范围](22-compatibility.md#关联写入与原文范围)。

### 多对多成员范围

[TestMemberOf](../../policy_member_test.go) 以独立 EXISTS 查询核对有效成员和共享团队，检查主键、列表、计数和工单继承只发一条业务 SQL。分别验证直接条件和条件并集、不同账号的游标隔离、无权读取中间表、错误租户、无效关联、空身份和直接写入拒绝。仅删除成员记录，订阅应移除失去权限的团队。见[宿主配置](../policy.md#按多对多成员限制读取)。

### 单条状态动作

[状态动作回归](../../cms_test.go)核对动作条件、读取范围、父表范围、状态列可见性和原状态。未选择动作时不求值，选择后与其他权限共用一条 SQL。状态或上级范围在提交前发生变化时，条件更新必须失败。见[单条状态动作验收](22-compatibility.md#单条状态动作验收)。

### 关联替换权限

[独立验权](../../backend_test.go)以主键、租户、标题和价格的 SQL 条件为对照。来源记录的读取、替换条件同时成立才返回关联名。拒绝目标表或中间表访问时隐藏，主键跨租户时整项为空。每次一条数据 SQL。[CMS 投影](../../cms_test.go)验证字段别名和片段下的 `@include`。不选择关联时不检查替换授权，选择时集合和记录分别检查一次。

### 动态行范围

[关联筛选与续读](22-compatibility.md#关联筛选与续读)覆盖权限变化后的父级筛选、子列表翻页和追加订阅。CMS 的 [TestRoleRestrictions](../../examples/cms/accounts_test.go) 用管理员突变修改商品分类范围，验证商品游标与按商品筛选的分类游标同时失效。

[CMS 示例](../cms.md#行范围)用单次账号查询取得限定分类或当前作者条件。[新增默认值](../transactions.md#新增默认值)与显式输入都不能给强制范围列赋值。宿主把分类写入商品和补货清单的 `Grant.Match`，评论署名取可信账号。通用的 [TestFixedInputAccess](../../extension_test.go) 核对固定列的元数据、直接写入拒绝和省略时自动填入。三库真实会话测试验证范围收紧和撤销时原订阅继续输出，范围变化前签发的游标失效。分享检查在访客认证查询中直接核对当前分类，不沿用创建时的分类。

### 整数集合行条件

[IDSet](../policy.md#按整数集合限制行)复用 `Grant.Match`、集合规范化与 SQL 绑定。用 [TestIntegerScope](../../policy_set_test.go) 覆盖同租户多门店、空集合、空列、顺序变化、游标失效、跨租户过滤、批量更新删除、限制列改写和错误类型。核对更新和删除后符合条件及保持不变的实际记录。

[示例策略](../cms.md#访问策略)将商品和文章授权按操作、字段、可选分类与文章作者合并。同一策略可为一个字段配置多个分类。按字段做并集，再对请求涉及的字段求交。修改与删除同时检查筛选范围。新增时只有一种组合才能自动填写分类或作者。文章修改与删除还要与已有的草稿限制取交集。当前支持分类和文章作者，不支持任意表达式或对同一结果中部分行的字段动态置空。

### 按操作授权字段

引擎通过 [Access.PublicFields](../policy.md) 公开字段名序列。[JSON 成员测试](../../json_fields_test.go)允许修改单个成员，拒绝同时修改其他成员、移除受限成员和读取完整对象。[私有依赖测试](../../loader_test.go)确认未映射列保留为空名，不能被白名单静默忽略。

示例宿主使用同一组集合和字段定义生成角色限制与策略授权的表约束及选择项。按集合、操作合并有效授权。访问限制继续优先。测试验证个人多策略合并及暂停，检查仅允许姓名新增的账号不能批量写入介绍，删除不能使用无权读取的字段筛选。字段权限不改变共享自省结构。工作台按当前账号的 `cms` 和 `cmsItemPermissions` 选择展示和编辑字段。

### 动态角色限制

[示例角色树](../cms.md#角色管理)由宿主解析，账号的角色名与继承所得的权限分开保存。层级编辑复用[批量更换上级](../transactions.md#批量更换上级)。[角色继承测试](../../examples/cms/accounts_test.go)覆盖上级变更、继承限制、分享暂停与恢复。不同集合操作可跨策略合并，任意字段与行条件组合仍在核对。

[示例宿主](../../examples/cms/restrictions.go)在一次认证查询中读取账号的个人和角色策略、角色及上级的限制。规则按公开集合名、操作和字段索引，作用域仅为当前请求。订阅重新鉴权时重新获取规则。数据库唯一索引限制重复配置，MySQL 对选项值按二进制比较。通用授权接口提供稳定资源标识、公开集合名和 `Access.PublicField` 字段映射，角色、操作映射和规则表留在示例。

[TestRestrictionBatch](../../examples/cms/accounts_test.go) 还会在独立事务中按主键和条件读取规则、批量创建、逐条更新、带原值修改及删除，独立 SQL 核对重复批改失败后仍保存首次写入的两条规则。

[TestRoleRestrictions](../../examples/cms/accounts_test.go) 用真实会话验证终止正在读取计数的订阅、嵌套聚合拒绝、状态流转和多对多替换拒绝、明细可读及撤销后恢复。限制价格访问时，同样验证进行中的价格订阅终止。同文件的 TestRestrictionBatch 覆盖受限正文的版本应用、审核状态更新和同列不同 JSON 成员的写入。访问规则另验反向关联、条件批改、版本复制、补货清单、发布者既有分享和访客会话。浏览器另验价格受限时库存仍能保存、关联赋值与多列聚合拒绝、管理员通过通用表单保存、账号不可自授权、跨租户隔离、角色限制重名及非法值、批改和 upsert 拒绝与独立 SQL 对照。

## H03 只读资源 {#h03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(where: {id: {eq: 1}}, delete: true) { id } }
```

- 变量 `{}`
- 预期结果　只读实例不公布写入口。对已有可写 schema 中的只读身份拒绝执行。读取权限不受影响。
- 执行检查　拒绝发生在写 SQL 前。匿名、无角色、已配置角色分别复测。
- 原文与断言　[TestReadOnlyDB_AnonRole](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L201) · [TestReadOnlyDB_NoRolesNoTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L139) · [TestReadOnlyDB_RolesButNoTableConfig](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L167) · [TestReadOnlyDB_WithRolesAndTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L102)

[数据源只读测试](../../readonly_test.go)在三库核对自省、别名和片段、两种执行入口的零 SQL 拒绝、单条 SQL 关联读取和外部更新后的订阅结果。[工作区测试](../../extensions/console/workspace_test.go)覆盖宿主限制、发布和恢复。[完整 CMS 示例](../../examples/cms/readonly_test.go)核对管理员可读取文章且集合不提供写权限。另用 Chromium 在 SQLite 上验证独立 CMS 可读且隐藏新增按钮，控制台发布只读后拒绝更新，取消后再次发布可写。

## H04 文档白名单与持久化 {#h04}

[三库缓存与登记文档回归](v1-graphjin.md#compiler-cache)分别检查 HTTP 文档摘要和结果缓存。只发摘要仍执行当前身份的授权。宿主记录学习文档时只保存成功操作，订阅刷新不重复保存。片段必须随完整文档提交，注释不会触发导入。

宿主决定文档集的所有者和范围。[定义数上限](../operations.md#按名称执行已登记操作)随引擎传递。达到上限允许等量替换，拒绝新增定义时原集仍可执行。目录随已发布版本切换，恢复模式返回空目录。

控制台通过[已加载的注册文档](../console.md#已加载的注册文档)核对当前实例的操作签名、片段和版本。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Allowed { products { id } }
```

- 变量 `{}`
- 预期结果　登记文档按授权返回 1、2，未登记的读写操作拒绝。
- 执行检查　白名单按宿主隔离。APQ 命中仍须授权，未知哈希不得执行。[自动持久化查询](../operations.md#自动持久化查询)使用版本 1 和 SHA-256。引擎只按文档摘要查找。对照客户端把上游 APQKey 映射到摘要，第二次不发送全文，仍由原断言检查响应形状。
- [命名操作](../operations.md#按名称执行已登记操作)在实例构建时索引已有文档。H04 三库对照同名不同选择集和行条件，拒绝未登记的替换正文、未知名称与匿名身份。测试宿主分开加载 web 和 api 两个命名空间，以独立 SQL 验证同名请求各自返回商品 2 和 3。命名空间缺失时拒绝执行。完整文档精确匹配，保留上游按名称覆盖正文的差异。
- 共享模型时，[独立文档集](22-compatibility.md#文档集隔离与跨库重启)按宿主选择。个人和全局同名查询各自执行，不接受另一方的正文。受限实例不能扩大范围，空集和未登记文档均拒绝。命名操作索引和 APQ 互相隔离。
- 原文与断言　[TestAPQ](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L55) · [TestAllowList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L92) · [TestAllowListWithNamespace](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L161) · [TestAllowListWithMutations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L1005)

## H05 分析查询分区约束 {#h05}

三库 · [已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ products(where: {id: {in: [1,2]}}) { id } }
```

- 变量 `{}`
- 预期结果　本例设主键为必选分区过滤键。缺失时拒绝，具备分析豁免时仍过滤租户。
- 执行检查　在数据 SQL 前验证有效约束。普通模式另验隐式 created_at、自省提示、单边范围拒绝、逻辑分支、关联键和策略限定。[TestAnalytics](../../analytics_test.go) 单独验证分析实例允许单边范围、所有或分支受约束、授权豁免、跨租户和订阅刷新。
- 原文与断言　[TestAnalyticsMode_ImplicitPartitionFromCreatedAt](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L69) · [TestAnalyticsMode_PartitionNoneConfigAllowsUnfiltered](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L108) · [TestAnalyticsMode_PartitionRequiredNoFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L29) · [TestAnalyticsMode_PartitionSuppliedSucceeds](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L47) · [TestAnalyticsMode_UnrestrictedBypassesImplicitTemporal](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_partition_test.go#L87)

### 上游分析分区对照

[三库回放](../../tests/graphjin/replay_test.go) 用固定上游的五份文档检查显式列、自动推断、免分区表及授权豁免。上游只计 PostgreSQL，本项目另外在 SQLite 和 MySQL 种子库执行相同请求。缺少范围时检查错误包含资源名、公开字段名和物理列名，未授权的 `unrestricted` 也在发 SQL 前拒绝。自省仅在推断模式提供该参数。显式上界 2100-01-01 不会另加最近 30 天限制。三种成功读取均用独立 SQL 逐条核对 100 个编号和顺序，每次一条数据 SQL。

### 实例与附加策略

上游 `TestAnalyticsMode_PerDBOverride` 只调用 GraphJin 自身的配置方法。gql2sql 由宿主为每个实例提供 `Config.Analytics`。[控制台三库测试](../../extensions/console/workspace_test.go) 使用同一数据库构建普通实例和分析实例，复用资源定义，检查普通实例不接受 `unrestricted`，分析实例要求有效分区条件。附加策略和宿主都允许时才授予豁免，仍仅返回当前租户。去掉附加策略后继续按宿主授权。此测试不计为上游配置方法断言通过。

### 跨数据源关联

[网关测试](../../extensions/gateway/partition_test.go)使用 SQLite 订单源，客户目标分别接 SQLite、PostgreSQL、MySQL。核对关联参数自省、日期边界、缺少分区范围、申请豁免、切换账号及租户。使用独立 SQL 核对客户名称，并用查询观察器检查目标页没有同租户的无关客户。HTTPS 场景另外覆盖拒绝用未授权列筛选、显式 null、跳过关联及 201 个不同键的分批读取。见[参数示例](../gateway.md#筛选跨服务关联)。

## H06 并发与配置复用 {#h06}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Shared($id: ID!) { products(id: $id) { id } }
```

- 变量 `{"id":"1"}`
- 预期结果　并发轮换 A 和 B，前者得到 1，后者得到 []。重用配置创建实例结果稳定。
- 执行检查　复用只读模型，绑定参数和策略状态不得跨请求污染。运行竞态检查。
- 原文与断言　[TestConfigReuse](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L326) · [TestParallelRuns](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L376)

[上游并发测试](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/core_test.go#L376)中四个账号分别两次并发建引擎，原文和显式转换均执行原 Go 断言。上游仅检查请求没有报错。另用[当前账号投影](02-query.md#当前账号投影)在三库核对四个有效账号并发复用同一引擎。每次用一条数据 SQL 同时查本人、嵌套商品、商品根列表和伪造编号别名，独立 JOIN 核对邮箱和商品，别名为空。
