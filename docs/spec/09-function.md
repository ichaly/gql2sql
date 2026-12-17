# 数据库函数与表达式

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## X01 受控计算列 {#x01}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
{ products(id: 1) { discounted(percent: 20) } }
```

- 变量 `{}`
- 预期结果　八折得到 8。越界折扣拒绝。
- 执行检查　绑定参数，限制函数签名与底层价格列，拒绝原始 SQL 表达式。
- 原文与断言　[Example_queryWithFunctionAndDirectives](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L450) · [Example_queryWithFunctionFields](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L140) · [Example_queryWithFunctionFieldsArgList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L174) · [Example_queryWithExprBare](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2680) · [Example_queryWithExprMul](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2642) · [Example_queryWithExprRoleAllowlist](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2782) · [Example_queryWithFunctionsBlocked](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L949) · [Example_queryWithFunctionsWithWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L979)

### GraphJin 标量函数对照 {#scalar-fixture}

[原生读取测试](../../internal/graphjintest/replay_test.go)在无租户的公开种子库中区分当前行编号和参数编号。PostgreSQL 直接调用固定 DDL 的 `is_hot_product`，SQLite 和 MySQL 通过 `hot_products` 检验同一条件。该投影由测试宿主显式登记，生产环境仍需审查函数、底层数据可见范围和缓存依赖。

查询商品 50 和 51 时，当前行的热门状态依次是 false 和 true，传入固定编号 51 的结果应始终为 true。条件不匹配时保留键，值为 null。自省核对参数类型和 `where`，同一条查询合并读取复合键、统计、游标及标量投影。独立 SQL 对照两个编号，防止把常量误作当前行编号。

2026-12-15，在三库上把当前商品换成 50、位置参数保留 51，同时查询当前行、指定编号和跳过当前行三个投影，一条 SQL 分别得到 false、true、null。固定上游版本的三个原例在 PostgreSQL 上经显式改写后分别得到 true、true、null。逐项核对编号 51、名称和标量值，均与上游一致。原例要求 `products` 返回对象，项目保留列表，严格结果仍为三项失败。测试里的 `args` 与 `skipIf` 翻译只用于上游对照。

## X02 关联表达式 {#x02}

三库 · 已接入 [TestSpecification](../../spec_test.go)

```graphql
{ products(id: 1) { categoryName } }
```

- 变量 `{}`
- 预期结果　返回饮品。目标不可见时为 null。
- 执行检查　与关联字段共用授权路径，不能通过计算列泄漏不可见名称。
- 原文与断言　[Example_queryWithExprRelatedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2720)

## X03 表返回函数 {#x03}

PostgreSQL · [表行集合主场景已接入回归](22-compatibility.md#三库规格入口)

```graphql
{ bestProducts(min: 15, options: {active: true}) { id } }
```

- 变量 `{}`
- 预期结果　测试函数只返回当前租户价格至少 15 的上架商品 2。
- 执行检查　按签名绑定整数和 JSONB，本例返回登记表的行集合。核对变量、别名、聚合、关联、租户、额外行权限、筛选列授权、游标、订阅和缓存隔离。另测命名复合类型、单行结果与单个具名返回列，不支持无列名的标量集合。
- 原文与断言　[Example_queryWithFunctionReturingTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L208) · [Example_queryWithFunctionReturingTablesWithArgs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L238) · [Example_queryWithFunctionReturingTablesWithNamedArgs](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L270) · [Example_queryWithFunctionReturingUserDefinedTypes](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L302) · [Example_queryWithFunctionReturningSetofTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L363) · [Example_queryWithFunctionReturningTableBlockedColumn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L424) · [Example_queryWithFunctionReturningTableLike](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L332) · [Example_queryWithFunctionReturningTableRow](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L394) · [Example_queryFunctionWithJsonbParam](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2313)

### X03 单行返回

[单行示例](../operations.md#单行函数)和 [TestFunctionResult](../../table_function_test.go) 覆盖 `RETURNS sales`、`RETURNS sale_line` 和多个具名 OUT 参数产生的单行 record。匿名 record 缺少列定义，构建时拒绝。可见、其他租户和缺失主键三种情况各用一条数据 SQL 取原表行、复合结果和计数。独立查询按租户和主键读原表核对。函数返回 SQL NULL 时，先排除空复合值再展开，避免计入一条空记录。隐藏列和禁止访问的指标在执行前拒绝。单行订阅从空列表开始，插入后得到金额 40，变更为其他租户后恢复空列表。切换为 SECURITY DEFINER 或 VOLATILE 均拒绝注册。

### X03 独立结果列与上游差异

[独立结果列](../operations.md#独立结果列)支持显式登记的只读函数。[TestFunctionResult](../../table_function_test.go) 对照独立 SQL，覆盖命名复合类型、RETURNS TABLE、参数顺序、结果投影、聚合、游标和租户订阅，拒绝缺少租户列和公开隐藏字段。

[固定版本的 PostgreSQL 样例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/postgres.sql#L241-L258)中，`get_oldest_users`、`get_oldest5_products` 用 `RETURNS TABLE` 定义独立的结果列，未声明 `STABLE` 或 `IMMUTABLE`。[函数校验](../../dialect/postgres/function.go)继续拒绝默认 VOLATILE 的函数。`get_user_row` 虽返回单行，但也未声明稳定性。上游原函数及其 args 参数对象未通过，不计入覆盖。

用固定的 PostgreSQL 12 + PostGIS 3.3 测试环境原样执行上游 DDL，在 `pg_proc` 核对 `get_oldest5_products`、`get_oldest_users`、`get_product`、`get_products_up_to`、`get_user_row`、`get_users_up_to`、`is_hot_product` 和 `process_user_data`。八项均为 `provolatile = 'v'`。直接调用 `get_user_row(3)` 得到 User 3。该版本数据库将 `TABLE (LIKE users)` 记录为名为 `like` 的 users 复合列，`prorettype` 指向 users。实测 `SELECT id,full_name,email FROM get_users_up_to(2) ORDER BY id` 可读出前两位用户的三个顶层字段。

[单列结果](../operations.md#单列结果)的目录行为不同。PostgreSQL 将 `RETURNS TABLE(point_value int)` 的返回类型记为整数，列名来自 TABLE 输出参数。引擎从目录读取名称和类型，不执行函数探测列。[TestSingleColumnFunction](../../table_function_test.go) 用五行积分含重复值对照独立 SQL，两组最低分分别验证筛选、排序、合计和计数。每个请求两个根字段只执行一条数据 SQL，策略拒绝时零条。无名 SETOF int 在构建时被拒绝。

### X03 上游只读函数副本

[测试脚本](../../scripts/test-graphjin.sh) 从固定数据创建独立 PostgreSQL 副本，只把已核对函数体的七个只读函数标记为 STABLE。未修改函数体、参数、表数据、上游源码或严格重放库。生产引擎继续拒绝 VOLATILE 和 SECURITY DEFINER。

[TestReplay/postgres/table_functions](../../internal/graphjintest/functions_test.go) 从固定源码取出原请求、变量与完整输出。按登记的函数签名展开位置和命名参数，复用自省转换处理列名、变量和数组包含。七个读取分别覆盖前三个商品、两种用户参数写法、复合类型、LIKE users、带数组筛选的 SETOF products 及单行 users。每例仅一条数据 SQL，完整响应与上游 Output 相同。另验原例被禁的 email 字段，策略拒绝时零条数据 SQL。错误文本未对齐。副本结果不计入上游严格通过数。项目通道另验原 VOLATILE 注册被拒、STABLE 副本函数体相同和独立 SQL 结果。三个标量函数场景也核对直接 SQL 与字段遮罩。

同一副本另测全局排除列。通过 `Discovery.Exclude` 排除 `*.email` 后，对比配置前后的自省，`users`、`getUsersUpTo`、`getUserRow` 均保留 id 并移除 email。别名读取、按 email 过滤和排序都在数据 SQL 前拒绝。按 id 排序读取仅执行一条数据 SQL，结果与独立查询 users 表一致。另用 `*.tag_name` 检查独立结果列与显式公开配置冲突，构建直接失败。该验证不计为默认 VOLATILE 函数的原断言通过。

[JSONB 参数用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2313)没有上游输出断言。只读副本上的 `process_user_data(bigint,jsonb)` 直接回传编号和 JSONB 参数。测试从原文读取变量，按自省补齐输入对象声明，完整结果与独立 SQL 构造的 JSON 对照。另用[独立结果列的 JSON 成员](../operations.md#函数结果中的-json-成员)检验 `value > 100` 时返回 Alex 和整数 123。两次各执行一条数据 SQL。原库仍保留默认 VOLATILE，不计入严格通过项。

[JSON 参数专项](../../internal/graphjintest/data_function_test.go)在三库执行同一原始请求。PostgreSQL 读取已审查的 STABLE 副本。MySQL 和 SQLite 由测试宿主通过 catalog.TableFunctions 登记同签名的真实 JSON 函数，分别使用 JSON_TABLE 和 json_each 展开返回值。只验证宿主显式适配能力。原请求与各库独立 JSON 构造 SQL 对照，另以 100 和 123 为下界验证严格大于，前者返回 Alex 和 123，后者为空列表。每次一条数据 SQL。

该专项复现了位置参数驱动把 WHERE 的阈值绑定到 FROM 参数位置的错误。表函数参数现在在投影之后、关联与筛选之前绑定。函数调用仍在授权检查之后生成。

## X01、X02 多列聚合

[聚合表达式](../stats.md#多列聚合)使用数值列枚举和有界的递归输入。测试适配器根据自省把上游简写转换成标准 GraphQL。仅示例数据配置允许对 products.id 求和，自动发现默认排除主键。

| 原例 | 三库核验范围 |
|---|---|
| `Example_queryWithExprMul` | `products` 限定 `id <= 100`，对 `id * 2` 求和，得到 10100 |
| `Example_queryWithExprBare` | 同一范围内以 `SUM(id * 2)` 除以 `SUM(id)`，结果为 2。SQLite 上游跳过，三库引擎测试另测空集、零分母和非整数比值 |
| `Example_queryWithExprRelatedColumn` | `purchases` 限定 `id <= 20`，对数量乘以可见商品单价求和。原例只比较两次响应相等，另用带权限条件的独立 JOIN 核对金额 |

[TestAggregateExpression](../../aggregate_test.go) 核对关联复用、缺失目标、租户切换、字段拒绝、分组与未分组结果及目标价格修改后的订阅帧。非法表达式和越权访问不执行数据 SQL。CMS 示例通过[库存金额](../cms.md#库存金额)验证两个数值字段的配置、保存、重载和分组排序，多个面板合并请求。权限配置和错误文本仍分别跟踪。
