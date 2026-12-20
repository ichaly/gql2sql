# GraphJin 核心语义复核

2026-12-20 · [开发计划](README.md) · [原文与逐条契约](../graphjin-cases.md) · [源码位置](v1-graphjin.md#compiler-documents)

基准固定为 [v3.28.38 的查询编译器](https://github.com/dosco/deeporg/tree/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode)。每项按相同输入和授权比较行、字段、顺序、空值、错误及副作用。客户端只使用项目自省里的标准 GraphQL，重写上游文档的代码只在 [tests/graphjin](../../tests/graphjin/explicit_test.go)。不能用改写后的通过数替代原文通过数。

- [项目规格](README.md#用例目录)共 72 项，其中 69 项是本次核心复核范围。C01–C03 继续回归，只用于验证元数据、动作与宿主边界。
- [编译器目录](v1-graphjin.md#compiler-host)按文件、行、列去重，共 702 个来源位置。位置含非法文档、重复形状、宿主配置和内部接口。按八组逐项列出依据，不把位置数当作独立 SQL 通过数。
- [SQL 集成对照](../graphjin-operations.md)使用固定 202 个测试函数，按数据库适用性分为 PostgreSQL 202、MySQL 162、SQLite 162。每次用 `scripts/test-graphjin.sh --require-all` 核对三条通道和逐项调整理由，保留原例、错误类型、数据和事务断言。对照之外的算子单独验收。

## 编译与执行路径

| 上游入口和预期 | 项目中唯一的公开方式与边界 | 证据 |
| --- | --- | --- |
| `args.go`、`fields.go` 中的单条、列表、复合主键、别名、多根 | 真实表名转小驼峰，`id` 命中返回单元素列表，未命中返回空列表。组合条件放入 `where`。不生成单对象根或 `@object` | [Q01–06](02-query.md)、[多表自省](20-introspection.md) |
| `exp.go` 比较、集合、否定、列引用、空值和字符串模式 | 否定统一用 `not`。`distinct` 按空值安全的不等判断。列间比较和经单值关联取列用 `compare`。按方言公开正则及 `similar` | [F01–05](03-filter.md)、[模式与空值对照](../../column_compare_test.go) |
| `orderby.go`、`args.go` 的列表排序、命名预设、去重、双向翻页 | 宿主预设展开为有序 `orderBy`，同行游标随记录返回。排序键补主键，明确空值位置。无聚合的 `distinct` 每组取一条，存在聚合时固定分组 | [O01–02](04-order.md)、[P01–04](05-pagination.md) |
| `dir.go`、`qcode.go` 的关联路径、跨库、联合类型、递归 | 宿主声明可用的关联名、连接键与路径。无关联查询使用独立根。只通过已登记的资源访问其他 schema。跨服务由可拆卸的网关组合 | [R01–04](06-relation.md)、[T01–02](07-recursive.md)、[三源查询](../../extensions/gateway/multidb_test.go) |
| `expr.go` 和 `fn.go` 中的列聚合、四则运算、取余、负号、条件、空值、显式转换、JSON、关联与变量 | 具名指标和 `aggregate(expr:)`。聚合内逐行计算，聚合之间可组合。敏感列和沿途连接键均授权。数值输出为 Float，非数值列和常量只作计数或转换的中间值 | [公式](08-aggregate.md#numeric-formula)、[原始表达式和附加 SQL](../../tests/graphjin/qcode_expression_test.go) |
| `analytics.go` 九种分析指令，`window.go` 明确拒绝旧 `@window` | 启用 `Config.Analytics` 后用 `window`，多列分区和方向、并列排名、前后首末值、累计和移动指标。宿主固定的计算窗口复用排序渲染。窗口先于外层分页 | [A01–03](08-aggregate.md)、[窗口行与页边界](../../window_fields_test.go) |
| 函数、搜索排序和高亮 | 自定义 SQL 由宿主登记签名和来源。按列授权并绑定变量，表函数只接受可确认结果结构的只读函数。全文搜索按实际索引发布 | [X01–03](09-function.md)、[S01](12-search.md) |
| JSON 路径、键存在性、数组包含、交集、数组外键 | 只发布配置过的类型化路径。`has` 可接一个或全部键，`hasAny` 表示至少一个。数组使用 `containsAll`、`containedIn`、`overlaps`。写入只修改登记成员 | [J01–05](10-json.md)、[B01–03](11-array.md) |
| 地理距离、点与区域拓扑 | WGS84 坐标，距离统一为米。矩形和半径直接比较，复杂区域以 `rings` 描述。点与区域相交和点被覆盖是同一条件 | [G01](13-geo.md)、[PostGIS 独立对照](../../tests/graphjin/point_test.go) |
| `mutate.go` 的新增、更新、批量、upsert、删除、冲突读回、调用 | 同一资源一个突变根。按目标键处理冲突，条件写入校验命中数量，过程按授权动作登记。多根按顺序在同一事务运行。外部副作用受宿主事务边界限制 | [M01–09](14-mutation.md)、[事务](../transactions.md) |
| 条件连接和解除、嵌套新增和修改、自引用、反向关联 | 按主键绑定或在没有键时按 `where` 锁定唯一目标。解除可空单值关系传 null。反向关系按明确集合调整，嵌套更新检查两端权限和实际数量 | [N01–04](15-nested-mutation.md)、[回滚和租户](../../relation_match_test.go) |
| 订阅的刷新、续读、重授权、合并数据库请求 | 单根订阅复用查询。首帧即时返回，刷新时相同 SQL 可合批，按绑定值分发，授权、游标与装载器独立。`follow` 只保证稳定排序的向前续读 | [L01–03](16-subscription.md)、[并发试验](../../subscription_batch_test.go) |
| 变量、片段、角色、预设、分区限制、操作白名单 | 按请求身份授权。`@skip`、`@include` 隐藏键，条件投影使用列的 `where`。拒绝访问时报错。约束由宿主输入规则执行，授权和缓存策略不能由客户端指令覆盖 | [V01–02](18-variable.md)、[D01–02](17-directive.md)、[H01–06](19-permission.md) |
| Hasura 风格的聚合与写入名、隐式函数和语法别名 | 只发布项目选定的一种字段形态。客户端用目标实例的自省重建类型并标准校验，运行期再次检查权限 | [I01–04](20-introspection.md)、[标准客户端](../../tests/client/engine.mjs) |

## 适用范围

1. 服务部署、AI、管理界面、工具命令、模型和厂商接入不参与核心功能计数。[集成和外围来源清单](v1-graphjin.md#integration-sources)保留逐项去向。
2. 只以约定三种 SQL 数据库的实际能力为准。MongoDB、Oracle、Snowflake 等专属执行器不在范围内。SQLite 扩展、PostGIS、全文索引、只读表函数等须满足各自环境要求。网关和远程接口保持可选。
3. 自省只展示实例配置的能力。动态行授权在执行时检查，客户端不能用 role、取消分区限制、任意 SQL 类型或未注册的列代替宿主配置。文档校验成功不授予数据权限。
4. 三库契约通过不表示能原样执行所有上游字符串，也不证明任意组合、未登记函数、超出深度限制的表达式或后续上游版本已验证。

## 本轮验证记录

- 文本比较类型曾在混合网关合并时冲突。现按可用条件区分普通文本、正则表达式和支持 SIMILAR TO 的输入。转换目标也采用不同枚举。三库在同一文档各用对应的输入类型，返回值仍按三项原始数据断言检查。
- [浏览器外的标准客户端套件](../../scripts/test-client.sh)通过后追加布尔常量，复测 [TestGraphQLClient](../../client_contract_test.go)。从真实自省枚举的字段、参数、输入和枚举值分别为 SQLite 254、扩展 SQLite 272、PostgreSQL 283、MySQL 275，各实例未执行项为零。每个租户的[商品查询](../../tests/client/contract.mjs)从 447 项增加到 468 项。原有字段与非法请求断言保留。
- [表达式回放](../../tests/graphjin/qcode_expression_test.go)增加上游的显式和简写变量、布尔常量和自定义公式名。以同一文档把布尔变量从 true 切换为 false，独立 SQL 的有效计数由 2 降为 0。原有 16 个表达式位置和越权拒绝仍单独检查。
- 加入点与多边形条件后，严格项目契约仍为 202/202、162/162、162/162，原文通过 15、6、6，显式转换通过 144、99、96。随后含布尔变量的冻结副本在独立临时库通过 `scripts/test.sh`，当次没有启用 CMS 浏览器矩阵。
- 通读时用右侧模式为 NULL 的两列重现扩展 SQLite 正则回调报错。现在左右任一为空都返回 SQL NULL，取反也不命中。四种数据库配置通过 [TestPatternComparison](../../column_compare_test.go)、标准自省坐标和 [SQLite 专项](../../sqlite_regex_test.go)。[标准客户端](../../scripts/test-client.sh)现同时收录 `TestSQLitePoint`。

### 最终冻结版严格验收

2026-12-20，使用干净的固定版源码和独立临时库，执行 `GRAPHJIN_WORKERS=3 sh scripts/test-graphjin.sh --require-all`。上游版本、适用数据库和 [逐项契约](../../tests/graphjin/contracts.tsv) 均未变动。

| 数据库 | 原文直接通过 | 显式转换通过 | 采用逐项项目断言 | 项目契约通过 |
|---|---:|---:|---:|---:|
| PostgreSQL | 15/202 | 144/202 | 79 | 202/202 |
| MySQL | 6/162 | 99/162 | 68 | 162/162 |
| SQLite | 6/162 | 96/162 | 68 | 162/162 |
| 合计 | 27/526 | 339/526 | 215 | **526/526** |

每列独立统计。311 条沿用显式转换的结果，215 条使用已登记的项目断言，其中 28 条同时通过显式转换。没有把跳过或只有负例、未实际返回结果的记录算作项目通过。`project.tsv` 和 `contract-trace.tsv` 与空间条件补齐后的严格基线逐字节一致。AdventureWorks 原文 1/22、显式转换 22/22，已计入 PostgreSQL。

当前验收结论限定在本页列明的项目语义、固定来源和三库支持范围。原始字符串仍可能需要改用公开字段、列表、标准参数或宿主注册。保留两条上游对照通道，方便后续固定新版本时识别新增差异。构建、性能和回归见[核心代码复核](core-review.md)。
