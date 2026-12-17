# 分页与游标

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## P01 页长和偏移 {#p01}

[分页变量、复合路径与角色合并的三库对照](22-compatibility.md#分页变量、复合路径与角色合并)保留上游预期与项目调整依据。

[分析模式专项](../../internal/graphjintest/analytics_test.go)保留默认页长 50。上游 20 和自定义 7 由宿主配置，按库选择分析模式也由宿主完成。用 100 行和两个各含 25 条子记录的父行核对无限制读取与分父行限额。另以 400 条消息核对轮询游标，并验证双层游标独立推进。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Page($n: Int!) { products(limit: $n, offset: 1) { id } }
```

- 变量 `{"n":1}`
- 预期结果　返回 2。普通查询默认页长 50，宿主可配置[实例页长上限](../operations.md)，0 返回空，负数或超过 200 拒绝。专用[分析实例](../operations.md#分析模式)省略页长时不截断。三库均用 257 条可见记录对照根列表、关联、去重和 offset 续读。
- 执行检查　先过滤再分页。测试宿主默认 20 和嵌套分页。[TestAnalytics](../../analytics_test.go) 用独立 SQL 对照页长上限 2、偏移 1 和变量页长 50，核对去重、嵌套订阅、零条、自省说明和无效配置。[分页提示](../operations.md#分页提示)覆盖无限分析查询、普通页、排序取前 N 名、服务端裁剪、按键定位、空页、纯聚合与分组。别名和嵌套多根查询共用一条 SQL。两个父记录各一行时，子页长度为 1。拒绝查询不回调。[缓存回归](../../engine_test.go)覆盖缓存读取改别名和撤权。
- 原文与断言　[TestAnalyticsMode_CustomDefaultLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L50) · [TestAnalyticsMode_ExplicitFalseReturns20](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L38) · [TestAnalyticsMode_OffNestedHasImplicitLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L62) · [TestAnalyticsMode_OffReturns20](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L26) · [TestAnalyticsMode_OnReturnsAll](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L90) · [TestAnalyticsMode_PerDBOverride](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L147) · [Example_queryWithLimitOffsetVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/limit_variable_test.go#L12) · [Example_queryWithLimitVariableCappedAtDefaultLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/limit_variable_test.go#L36) · [Example_queryWithVariableLimit](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L482) · [TestResultTruncatedRoots](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L3018)

[分页订阅专项](../../internal/graphjintest/analytics_test.go)从受测实例自省声明变量。订阅首帧后将调用方变量改成 1，再把授权范围缩至主键 2 至 29、清空、恢复。原页长 3 的订阅逐帧返回 3、3、0、3 行，原偏移 26 且页长 5 的订阅返回 5、2、0、5 行。按独立 SQL 逐项核对主键与顺序，空页严格返回空列表，取消后通道关闭。此处不把测试宿主的 20 行上限当作引擎默认值。

## P02 主键续页 {#p02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Next($last: ID!) { products(after: $last, limit: 2) { id } }
```

- 变量 `{"last":"1"}`
- 预期结果　只剩 2。传 2 得空页。
- 执行检查　按主键升序排除起点，拒绝与非零 offset 混用。旧加密格式不要求兼容。
- 原文与断言　[Example_queryWithBackwardCompatibleCursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2492) · [Example_queryWithCursorPagination1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1636) · [Example_queryWithCursorPagination2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1692) · [Example_queryWithCursorShortLastPage](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1803)

[整数边界与原始文本](22-compatibility.md#原始主键与游标文本)核对 after 和 before。十进制字符串保留大整数精度。负数按有符号 64 位、非负数按无符号 64 位检查格式与上限，物理列的实际可用范围仍由数据库类型决定。非整数列不做这项转换。

## P03 复合排序的续读位置 {#p03}

[关联筛选与续读](22-compatibility.md#关联筛选与续读)核对嵌套布尔条件下目标表和多对多中间表的授权。权限范围变化时在数据 SQL 前拒绝旧游标。仅用于展示的子列表不会改变父级游标范围。[列值列表](04-order.md#按输入列表排序)的列名和有序值同时参与游标校验。旧版仅绑定主键列表值的令牌须从首页重新获取。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(orderBy: {price: desc}, limit: 1) { id cursor } }
```

- 变量 `{}`
- 预期结果　首行 2。沿用排序，将其 cursor 传给 after 后得 1。将 1 的游标传给 before 返回 2。
- 执行检查　同条 SQL 产生排序值和唯一键。使用[加密游标](../operations.md#读取与分页)校验方向、过滤范围与租户，拒绝串用游标。按单值关联排序时，游标还要求关联列的读取权限，并绑定目标表的行授权。关联目标不可见按空值处理。
- 并发验证　[三库独立回放](22-compatibility.md#关联筛选与续读)在写入期间用每行实际返回的游标逐页续读，首尾检查空页面。上游原测试限定 MSSQL。
- 原文与断言　[TestCursorPageAndCursorAreReadTogether](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/cursor_page_read_test.go#L22) · [Example_queryWithNamedCursorInvalidVariable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2462) · [Example_queryWithNamedCursorPagination](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2338) · [Example_queryWithNamedCursorPaginationMultiplePages](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2396)

GraphJin 的[命名游标约定](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/args.go#L437-L450)只在上游用例转换时生效。前后翻页使用 `$cursor` 或以当前字段名加 `_cursor` 开头的变量，如 `$users_cursor_1`。嵌套页分别验证，缺少变量值也不能混用字段名。原生 GraphQL 变量名由调用方选择，服务端验证令牌内容与使用范围。

[TestWindowPages](../../window_test.go) 对每个边界分别向前和向后取两行，核对明细窗口、按计数或求和排序的分组、并列与空值。排序键和分组键一起定位。授权、筛选在内层生效，窗口与分组完成后才在外层应用续读条件。仅请求 `__typename` 时也要保留分组行数。切换维度或时间粒度拒绝旧令牌。

[TestAggregateExpression](../../aggregate_test.go) 验证按单个 `aggregate(expr: ...)` 排序的分组。游标绑定公式输入及关联读取、统计两层授权。变更响应别名可续读，改常量、改操作数或撤权在执行前拒绝。公式投影只绑定一次参数，多根查询共用一条 SQL。

[TestCursorDateOrder](../../cursor_test.go) 用并列时间戳逐条续页，校验直接读取和多根查询的游标一致。SQLite 和 MySQL 驱动可能改变时间的文本格式，游标取数据库原始排序值，客户端仍接收统一的日期格式。升级前若使用了时间列排序，建议从第一页重新生成游标。

### 分区续页

当排序前几列在所有选中窗口的每个分区内都保持不变时，内层可以排除已经越过的整个分区。若只有部分排序列满足条件，内层保留边界分区，外层按完整游标严格比较。若全部排序列满足条件，直接在内层完成定位。全局窗口、按汇总值排序和时间分桶不能把对应边界推到原始行。空值位置与反向排序沿用普通游标逻辑。[实测](22-compatibility.md#窗口分区续页)同时覆盖第二页和深页。

当补齐后的排序列恰好是全部分组维度时，SQL 按分页列顺序生成 `GROUP BY`，游标作用域和窗口内并列行的排序规则保持不变。必填普通列可省略窗口内的空值排序键，分组时间列仍保留该键以兼容分桶表达式。PostgreSQL 对同向且全部非空的多列分区前缀使用包含边界的行比较，反向读取时一并翻转比较符。混合方向、可空列和其他方言按列比较，外层仍按完整游标排除边界行。见[执行计划与耗时](22-compatibility.md#分组顺序与分区索引)。

## P04 嵌套独立翻页 {#p04}

[跨服务集合](../gateway.md#续读每位客户的订单)支持目标公开的 `after` 和 `before`。每个父键作为目标独立根列表的条件，因此加密游标绑定该父键。多父键分别续读用根别名，主键升序的原始主键边界可共用。见[三库验收](22-compatibility.md#跨源集合游标)。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ categories { id products(after: 1, limit: 1) { id } } }
```

- 变量 `{}`
- 预期结果　分类 7 下为 2，空分类 8 下为 []。
- 执行检查　每个父行独立限制。after 与 before 互斥。before 从边界向前取最近一页，SQL 反转全部排序方向及空值位置，输出恢复原顺序。令牌仍按原排序和授权范围校验。普通快照订阅可翻页，follow 不接受 before。[TestNestedCursors](../../cursor_test.go) 同时传入根列表与关联游标，对照独立 SQL 检查多父行、并列值、空值、空页、跨租户和筛选条件变更。父子页合用一条 SQL。关联游标绑定父表和关联名，同一字段内的多个父行共用排序位置。
- 原文与断言　[Example_queryWithNestedIndependentCursors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2548)

## 远端列表续页

[远端编译器对照](22-compatibility.md#操作头与远端根字段)将上游隐式 `policies_cursor` 映射到统一的行字段 `cursor`。只有显式声明稳定唯一键和调用者范围的 [OpenAPI 根列表](../extensions.md#openapi-查询)启用此能力。远端 GET 若只返回一页，本地续页不会读取下一页远端数据。

[专项测试](../../extensions/openapi/cursor_test.go)以 SQLite 独立排序为参照，覆盖并列和空值、正反翻页、边界行删除、请求条件及范围变化、无效键和并发缓存复用。扩展与 SQL 共用引擎游标编解码，各自绑定独立范围。只包装当前页的行，选择游标时才编码，不改写缓存中的对象。

## 文件列表续页

[文件扩展](../extensions.md#文件列表和续读)复用引擎游标，绑定资源名、宿主授权范围、字面前缀和键排序方向。对不可变有序索引二分定位页边界，按页大小收集元数据。未登记索引时不公开分页。见[三库对照](22-compatibility.md#文件列表与来源授权)。
