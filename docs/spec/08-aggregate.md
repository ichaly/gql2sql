# 聚合与分组

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[编译器聚合对照](22-compatibility.md#编译器写入与聚合约定)覆盖聚合包装的项目映射、真实表名冲突、无主键表、别名和订阅首帧。

[表达式排序回归](v1.md#自省生成查询与真实执行)覆盖多根、子关系和空集。按 aggregate 排序时只选择一个表达式，别名及其前面的输出字段不影响排序。

## A01 全局统计 {#a01}

[经营分析示例](v1-graphjin.md#dashboard-examples)使用独立 SQL 对照 SUM、COUNT、AVG，核对租户范围、组合过滤与撤权。

[可空列计数](22-compatibility.md#可空列计数与跨来源结果)区分所有可见行、非空值及不同非空值。列值为 0 时参与计数，null 不参与列计数。别名仅改变响应键，不能改变所选列、统计函数或授权。独立 CMS 在同一商品集合上比较 countRows、countCategoryId 和 countDistinctCategoryId，分别以 COUNT(*)、COUNT(category_id) 和 COUNT(DISTINCT category_id) 为准。

[公式及缓存对照](22-compatibility.md#表达式与角色过滤)核对全局统计只有一行，分组与别名排序依照独立 SQL。缓存命中时仍保持相同的列表形状。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products { countRows sumPrice } }
```

- 变量 `{}`
- 预期结果　一项，计数 "2"、合计 "30"。空集返回计数 "0"、合计 null。
- 执行检查　先做行权限，禁止 count 权限自动获得 sum。只保留平铺指标。
- 原文与断言　[TestAnalyticsMode_SingleAggregateQuery](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/analytics_mode_test.go#L110) · [Example_queryWithAggregation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L818) · [Example_queryWithGlobalAggBrokenMdFix](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2827) · [Example_queryWithHasuraCompatibleAggregation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L841)

[去重聚合](../operations.md#去重聚合)沿用平铺指标。只对 `Groups` 中的标量列开放，按原列记录到 `Access.Measures`。同时属于 `Sums` 的列还提供去重求和和去重平均值。与 `distinct` 分组或每组取首行独立。只授予全局行数权限无法查询该指标。[三库测试](../../aggregate_test.go)在同一条数据 SQL 中比较行数、非空数、去重数，并覆盖空集、分组排序、隐藏排序列权限和订阅分组变化。

### 外部响应计数

[上游 managed_query_aggregate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/managed_query_aggregate_test.go#L50-L125)与[三库专项](../../internal/graphjintest/remote_test.go)共用 one、null、空字符串三行。上游处理器忽略 where，按 title 非空筛选后 count_id 仍期望 3，count_title 还排除空字符串，期望 1。项目按 SQL 先过滤并只排除 NULL，两项严格预期均为 "2"。未筛选时 countRows 为 "3"，空集为 "0"。普通明细保留三行及空值区别。

[外部列表计数](../extensions.md#外部列表计数)在一次已授权响应上按所选指标扫描，不做排序，不更改缓存。三库回环 HTTPS 对照各核对三处上游文档、片段、别名、跳过字段和空集。每个成功请求一次远端读取、零业务 SQL。混合明细、页长或增量订阅在远端读取前拒绝。普通游标读取与计数共享缓存时另验只有一次远端读取。

只查询 countRows 且没有筛选时直接读解码后的数组长度。Apple M1 Max、Go 1.27.4，运行 [BenchmarkResponseCount](../../extensions/openapi/count_test.go)，每轮 200 ms，以下为 3 轮中位数。只测已解码数据上的本地计算，不包含网络、解析和授权。同期浏览器回归占用机器，过滤路径数据存在波动，不据此判断提速。

| 响应行数与查询 | 优化前 ns/op | 优化后 ns/op | 两次 B/op 与分配次数 |
|---|---:|---:|---:|
| 100 行，仅计行数 | 449.4 | 178.4 | 352 / 3 |
| 10,000 行，仅计行数 | 24,012 | 354.6 | 360 / 4 |
| 100 行，非空筛选后计两项 | 1,738 | 1,924 | 448 / 4 |
| 10,000 行，非空筛选后计两项 | 193,261 | 185,276 | 464 / 6 |

### 多层数值引用

[GraphJin TestExprRelColMultiHop](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/expr_test.go#L326) 在采购记录上经客户引用用户的数值列。[公开语法](../stats.md)逐层声明单值关系和目标列。自省复用目标表的 NumberRef 输入类型，编译时限制三层并计入表达式预算。每层检查读取和统计权限，行条件放入左连接，游标记录沿途授权范围。

[关联路径对照](../../internal/graphjintest/compiler_test.go)沿用 GraphJin 的 TestExprRelCol 和 TestExprRelColMultiHop，比较采购数量乘商品单价和采购数量乘用户编号。三层读取沿商品的两级上级取价，四层拒绝。TestExprRelColTooManyHops 在上游只有注释，项目用真实四层数据检查。TestExprRelColOneToManyRejected 要求拒绝把明细集合当作单个数值，明细数量与总和应从集合本身读取。

## 条件聚合

[公式示例](../stats.md#条件聚合)对应 GraphJin 的 [TestExprCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/expr_test.go#L471)。自省按表生成 `Case` 和 `CaseArm` 输入。只允许在聚合函数内使用分支，每个分支和结果消耗公式节点预算，条件复用当前行的筛选编译、关联授权和筛选深度限制。条件不替代根查询的必需分区条件。公式排序的游标同时绑定条件、参数和关联筛选的授权范围。

### 统计聚合

[总体和样本统计](../operations.md#方差与标准差)复用数值列登记、指标授权和分组排序。按列名生成四个平铺字段，并在[多列聚合](../stats.md#多列聚合)输入中公开同一组统计函数。SQLite 的平方偏差和与非空计数共用一次编译的操作数，按 SQL 中的出现顺序重复绑定该操作数的参数。单独用于排序的指标也必须检查原列权限。扩展 SQLite 驱动在每个连接上登记聚合函数，使用 Welford 算法，同一列的四项指标按组[共用计数、均值与平方偏差和](22-compatibility.md#统计聚合与单列复用)。

[GraphJin 查询形状测试](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/queryshape/statistical_aggregate_test.go)中，两种上游写法经[测试适配器](../../internal/graphjintest/compiler_test.go)映射到同一个自省字段。指标名用作普通列别名时仍应逐行返回。这些编译器用例独立计数。

### 日期极值

[日期极值](../operations.md#日期极值)使用可空的 `String`，沿用原列的日期序列化规则。开启数值标量也不改变返回类型。分组可以按极值排序和翻页，排序字段即使没有出现在选集里也要检查原列的聚合权限。时间极值可用于排名，不用于移动求和或平均值，数值图表的指标列表保持不变。

[三库测试](../../time_bucket_test.go)覆盖日期和时间戳。SQLite 混存 Unix 时间和 ISO 文本时按数据库原生比较规则取极值，游标保留排序值的存储类型。需要按时间先后比较的列应统一存储格式。

[上游排序](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/orderby_agg_test.go#L61-L127)的分组键只取商品名称。对重复名称、不同价格、空值及其他租户记录，[三库用例](../../internal/graphjintest/compiler_test.go)核对显式合计、公式别名和未选中的合计排序。公式别名仅在唯一表达式且不与现有排序键冲突时映射至 `orderBy.aggregate`。转换只在上游回放中使用，业务客户端仍使用自省公开的字段。

### 上游范围计数

[显式回放](../../internal/graphjintest/explicit_test.go)在自省确认根字段与全部指标存在时，将[上游聚合](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/hasura_aggregate_test.go)的浅层、包装层及列参数形式映射为平铺指标。保留根别名和计数别名，拒绝部分映射、未授权指标、歧义与不支持的子选集。SQLite 数值比较变量按自省从 `Int` 改为 `DatabaseNumber`。原文的整型编号变量按目标输入声明为 `ID`，保留必填约束和默认值。

[三库对照](../../internal/graphjintest/replay_test.go)使用上游 `Example_queryWithHasuraCompatibleAggregation` 文档和变量，核对 1 至 100 的闭区间。独立 SQL 和 GraphQL 各得到 100，GraphQL 执行一条数据 SQL。根列表中的平铺计数与原断言要求的嵌套对象结构不同，严格回放仍失败。

## A02 分组与排名 {#a02}

混合投影默认按可见普通列和关联在本表使用的键分组，遵守资源分组白名单。显式传入 distinct 时只使用指定的键。[三库测试](../../aggregate_test.go)覆盖同一文档按条件指令切换分组与全局计数，关联键隐藏时对照独立 SQL，拒绝越权、空分组列表下选择普通列及按未分组列排序。[调用示例](../operations.md#聚合分组)。

[跨服务分组](../gateway.md#按关联键统计)使用真实关联引用的来源列推断分组，沿用 `Groups` 和统计授权。[三库对照](../../extensions/gateway/aggregate_test.go)分别核对省略及显式分组、来源租户、无客户编号、目标不可见、拒绝分组维度和遗漏分组键。目标服务只收到一次批量查询。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(distinct: [categoryId], orderBy: {countRows: desc}) { categoryId countRows } }
```

- 变量 `{}`
- 预期结果　分类 7 一组，计数 "2"。选未分组 name 报错。
- 执行检查　分组前授权，按聚合值和分组键稳定排序。拒绝通过未分组键关联。
- 原文与断言　[Example_queryWithAggregationBlockedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L919) · [Example_queryWithAggregationOrderedByAggregate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L880) · [TestStage3_DistinctAggregateNestedJoinThroughNonDistinctColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2881)

### 分组后的关联键

[三库回放](../../internal/graphjintest/replay_test.go)使用上游 `TestStage3_DistinctAggregateNestedJoinThroughNonDistinctColumn`。显式转换依据自省的 `PurchasesDistinct` 枚举将 `product_id` 对应到 `productId`，常量列表和变量列表共用转换。只按商品分组却要返回购买者时，三库均在执行前指出分组缺少 `customer_id`，数据 SQL 为零。加入购买者键并按两键排序，前三组的商品、数量合计和购买者编号与独立 SQL 一致，每库执行一条数据 SQL。原用例接受编译期拒绝，严格报告只记录为 `negative-only`。

### 明细窗口

[窗口计算字段](../operations.md#窗口计算字段)保留明细行，通过 `Computed.Window` 登记并由自省公开。[上游编译器样例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/window_test.go#L70-L97)的分区键、顺序、累计和最近三行平均值由[三库回放](../../internal/graphjintest/window_test.go)读取。测试将编译器的 `user_id` 对应到商品种子表的 `owner_id`，保留原别名并按独立 SQL 比较。多列分区使用同一份 `PartitionBy` 列表。[游标翻页](05-pagination.md#p03)保留整个可见窗口。当排序前缀属于所有选中窗口的分区键时，按[分区续页](05-pagination.md#分区续页)缩小输入范围。[窗口边界](../operations.md#窗口边界)由宿主按相对位置声明，在构建 schema 时确定。对照上游[边界定义](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/window.go#L100-L163)，支持逐行偏移、范围偏移及无界端点。测试另从[编译器](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/window_test.go#L12-L50)和[查询解析器](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/window_test.go#L27-L86)读取四条累计和六行平均原文，分别检查主键分区、货主分区、降序与单元素分区列表。

[边界专项](22-compatibility.md#窗口边界和通知来源)用同一组带并列值、缺口和空值的记录，对照 12 个不同的 SQL 窗口。逐行窗口按主键打破并列，按值窗口保留同值组。

[组合过滤专项](22-compatibility.md#窗口计算前的多条件过滤)按同一过滤结果分别核对明细窗口、分组窗口和双向续页。过滤发生在窗口输入和分组之前。[关系过滤](22-compatibility.md#关系过滤与窗口分组)要求同一条关联记录满足整组条件。多个关联命中时，父行只参与一次累计。

### 分组窗口

[上游混合聚合样例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/window_test.go#L188-L204)仅断言进入分组模式。显式回放以货主与创建时间为分组键，先计算每组 `sumPrice`，再按货主累计各时刻的合计。此处补充的时间分组和累计口径是本项目的明确选择。三库按 4 位货主、2 个时刻验证 8 行，与独立 CTE 对照。见[调用示例](../operations.md#分组后排名与累计)。

[TestWindowFieldsGrouped](../../window_test.go)另验双列分区、并列排名、跳过首行、上一期计数、未投影的汇总值、授权、越权零 SQL 和底层行变化后的订阅。无分组键、缺少分区或排序维度、混合明细与分组窗口均拒绝。

## A03 按组取首行 {#a03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(distinct: [categoryId], orderBy: {price: desc}, limit: 1) { id } }
```

- 变量 `{}`
- 预期结果　返回 2。价格并列取较小主键。
- 执行检查　每组先排序选代表，再全局分页。不能对完整投影简单去重。
- 原文与断言　[Example_queryWithLimitOffsetOrderByDistinctAndWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L338)

## 日历分组

[跨服务一对多集合](../gateway.md#每位客户金额最高的月份)沿用目标时间列、日历粒度和时区参数。先按父键和时间范围筛选，再按本地日历分组，聚合排序和分页对每个父键独立生效。

CMS 展示层按所选粒度补零，最多显示最近 20 个连续时段。只对计数与求和类指标开放。三库浏览器回归测试用独立 SQL 确认闰日没有记录，切换到年分组后验证中间年份的零值，关闭补零后重新显示实际年份。引擎只返回经筛选的实际分组。

[评论时间序列](../cms.md#评论时间序列)示范 `bucket: { createdAt: month }`。支持统计的表只为可分组的日期和时间戳列生成输入字段。自省中日期字段使用 `DateUnit`，时间戳字段使用 `CalendarUnit`。两者均支持下列五种分组。

| 粒度 | 输出示例 | 含义 |
|---|---|---|
| year | 2025 | 自然年 |
| quarter | 2025-Q1 | 自然季度 |
| month | 2025-01 | 自然月 |
| week | 2024-12-30 | 所在周的周一，可能落在上一年 |
| day | 2025-01-01 | 自然日 |

时间戳额外支持 `hour` 和 `minute`，分别返回 `2025-01-01T13:00` 和 `2025-01-01T13:45` 这样的本地时间标签。夏令时结束时，两次出现的相同本地时间归入同一组。每个指定列必须出现在投影和分组中，必须有聚合，空对象无效。可结合普通维度，where 和聚合函数仍读原值。空时间单列为一组，权限按原列检查。查询和订阅使用同一编译路径。

PostgreSQL 带时区时间戳按 UTC 分组，MySQL TIMESTAMP 使用数据库会话时区。跨库报表请统一使用 UTC 会话，写入无时区时间时统一业务时区。SQLite 使用 strftime 可解析的 ISO 日期时间。分组表达式不会代替原始时间列的范围条件，大表先用索引列限定区间。CMS 对自定义日期使用原始列的 gte 和 lt，结束日期加一个日历日作为排他上界，与面板筛选条件取交集。三库测试核对 2024-02-29 的零点和最后一秒都计入，次日零点排除。

有可分组时间戳的表公开 `timeZone: String`。非 UTC 分组使用 IANA 时区名，可在顶层 `where` 按各分组时间戳列提供 UTC 下界 `gte` 和排他上界 `lt`，格式为 YYYY-MM-DD 或 YYYY-MM-DD HH:mm:ss。纯日期列不做时区转换。使用 UTC 数据库会话和 UTC 存储，SQLite 请使用相同的日期时间文本格式。浏览器与服务端应保持时区数据一致。

引擎通过 Go 时区库计算区间内的偏移，固定偏移直接计算，跨夏令时时按转换点分段。SQL 仅使用引擎生成的时间点和秒数。范围谓词仍使用原列。每个分组列最多展开 64 个时区区间边界，过长区间返回错误。无效时区、日期格式错误、区间倒置或缺少分组时均在查询前拒绝。省略边界时从已有边界向另一端展开，均省略时覆盖整个日期范围。时区计算不豁免[分区要求](../operations.md#分析模式)。SQL 优先匹配最近的时区偏移，切换时刻使用新偏移。测试覆盖纽约 23 和 25 小时自然日、加德满都 5 小时 45 分钟偏移的关联分组和跨日订阅更新。

```graphql
{
  comments(bucket: { createdAt: day }, timeZone: "Asia/Shanghai", orderBy: { createdAt: desc }) {
    createdAt
    countRows
  }
}
```

[三库回归](../../time_bucket_test.go)通过上海夏令时和标准时间对照。UTC 1990-07-01 15:30 归入当地 7 月 2 日，2024-07-01 15:30 归入当地 7 月 1 日。上海可省略任一端或两端，纽约全时段超过预算，须缩小区间。实际可用范围取决于运行环境的时区数据库。保存报表前可用 `CheckCalendarRange(zone, first, last)` 校验当地日期，两个参数均含当天，空字符串表示该端不限。查询的 `lt` 仍为 UTC 排他上界。

[三库测试](../../time_bucket_test.go)将闰月计数和求和与独立范围 SQL 比较，检查单次查询、跨租户隔离、权限拒绝、订阅重分组和空值排序。
