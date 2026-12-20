# 条件与运算符

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[筛选与自省对照](22-compatibility.md#engine-size)覆盖普通标量、数组和 JSON。列比较与行条件按字段排序后绑定参数，布尔列表保留输入顺序。

[批量等值条件](22-compatibility.md#批量等值条件与逐项修改)沿用 `or`。当 2 至 200 个分支都包含主键且每个分支对相同的普通列或已登记的 JSON 成员各做一次非空等值比较时，编译器按列配对生成 `IN`，保留参数绑定和字段授权。当主键以外的条件在所有分支中均相同时，公共条件只绑定一次，再按主键集合查询。不同归属或不同旧值仍逐行匹配，避免错误地交叉组合。空值、混合列、范围和自定义转换继续按原表达式处理。无需调整客户端文档。

[列表参数验证](../../predicate_keys_test.go)在三库使用同一份文档连续传入 500 项 `in` 与非空或空的 `notIn`。两个条件取交集。空 `in` 恒假，空 `notIn` 恒真。普通筛选和批量主键选择复用占位符生成逻辑。

[外部文本](../../cms_test.go)的 `eq`、`neq` 在每个比较叶子调用配置的存储键转换，嵌套 `and`、`or`、`not` 也适用。三库用存储键写出的独立 SQL 核对逻辑值匹配的主键。`isNull` 直接判断数据库空值。

## 列间比较

[上游列引用](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/colref_test.go)共七处，含两种成功查询各自的编译检查和 SQL 检查，以及三种拒绝。[查询示例](../operations.md#列间比较)展示统一入口。两列类型、可用运算符和单值目标均随表生成，可用变量传入右列枚举。

[三库对照](../../column_compare_test.go)将同表比较与关联比较放入布尔条件，按独立 SQL 检查结果。关联目标缺失、不可见或字段为空时，`not` 保留 SQL 的未知值。续页时更改关联授权拒绝旧令牌。订阅在关联底价变化后重算，条件更新只改三条可见记录。无效字段、类型不匹配、多值路径、访问被拒以及目标缺少必要的分区约束时均不发数据 SQL。

[上游重放](../../tests/graphjin/compiler_test.go)使用独立小表保留上游编译器用例的 `user_id` 名称。加上[跨方言的两份文档](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/colref_dialects_test.go)，六个成功请求的完整结果分别与普通列比较和相关子查询核对。三个负例核对拒绝与零条数据 SQL。详见[成本与验证](22-compatibility.md#列间比较)。

[列表变量四份文档](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/in_variable_dialects_test.go)在同一批三库样本中验证文本列与数字列的 `in` 和 `notIn`。使用带加号的邮箱、普通文本、空值及数字主键，按独立 SQL 的主键列表逐项核对。测试层按自省映射上游 `nin`，公开接口只保留 `notIn`。

[筛选权限与空值](22-compatibility.md#筛选和排序的列权限)按投影、列比较、条件投影、嵌套关系和宿主过滤区分实际依赖。聚合结果作为比较值时，先查询再传入标量变量。

### 空值与列模式匹配 {#column-pattern}

[上游操作符](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/exp.go#L557-L600)中的 `distinct` 将 SQL NULL 也视为一个值。项目使用 `distinct` 与现有的 `not` 组合表达相反判断。与分组参数同名，但在比较输入中使用。例如 `where: {not: {compare: {valueA: {distinct: valueB}}}}` 同时命中相等的非空值和两个空值。普通 `eq` 或 `neq` 的 SQL 空值行为保持原约定。

文本列与同表或单值关联的另一列比较时，右列可作为 `like`、`iLike` 模式。提供正则能力的方言还发布 `regex`、`iRegex`。仅 PostgreSQL 发布 `similar`，按 SQL 标准对整个字符串匹配。上游的取反拼写统一使用 `not`。例如 `where: {compare: {label: {via: {pattern: {iLike: mask}}}}}`。不可见的右行按 NULL 参与比较，列权限仍独立校验。

[三库及标准客户端对照](../../column_compare_test.go)逐行检查同值、异值、单空、双空、关联为空、跨租户、大小写、否定和不支持的运算。每次正常查询 1 条 SQL。无权读取任一比较列或连接键时 0 条 SQL。

## F01 同列范围 {#f01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {price: {gte: 10, lt: 20}}) { id } }
```

- 变量 `{}`
- 预期结果　仅 1。下界改为 20 后为空。
- 执行检查　比较取交集，保留开闭边界。过滤列也须授权。
- 原文与断言　[Example_queryMultiOperatorRange](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/multi_operator_filter_test.go#L10) · [Example_queryWithWhere1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L377)

[筛选编辑器](../cms.md#筛选与排序)的闭区间组合已有的 `gte` 和 `lte`，日期保持字符串，数值沿用该字段的输入转换。空文本判断由 `or`、`eq` 与 `isNull` 组合。两项只作为界面选项，GraphQL 不引入第二套范围或空值参数。

[上游多运算符编译器用例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/multi_operator_filter_test.go#L7-L26)包含七组紧凑条件与显式 `and`。三库[回放](../../tests/graphjin/compiler_test.go)在独立事务中设置 9、10、15、20、21 等价格，对照字面量、数值变量、计数、开区间与 `or`、关联范围、关联多列及其析取。每份文档执行一条数据 SQL。用户 1 的两件商品分别满足价格和编号条件，没有单件同时命中。用户 5 的两件商品分别超出上界和下界，均不能命中闭区间。

原编译器变量声明为 String。显式回放为上下界提供数字 10、20，按自省改为 Float 或 DatabaseNumber，保留非空限制。只在目标是这两种数值类型、实际提供数字且无默认值时转换。生产引擎继续按公开类型校验，原始文档统计保持独立。

[上游关联更新范围与逐条件检查](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/multi_operator_filter_test.go#L11-L68)使用同一套显式转换。先把 1、2、4、5 号商品归给用户 90，保留原有的 90 号商品。提交闭区间 2 到 4 并更新姓名。只有 2、4 的商品名称改变，3 仍属于其他用户。回读五项关联，独立 SQL 核对所有 100 件商品与父项姓名。另测受限价格、未知运算符和比较值内嵌聚合，均拒绝且不执行数据 SQL。

在相同用户和商品范围上，[扩展用例](../../tests/graphjin/compiler_test.go)加一层评论更新。评论条件为编号等于 1 或至少为 2，同时排除编号 4。上层只有商品 2 和 4 命中，最终只改评论 2。三库核对 100 条评论、100 件商品与用户姓名。这是额外的组合验证，不计入原始断言。

[日期窗口回放](../../tests/graphjin/window_test.go)使用上游[四个边界与计数查询](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/date_window_test.go#L39-L42)和[账户最新时间查询](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/agent/eval/families_read_test.go#L181-L202)。后者经显式字段映射后取本租户的最大时间，再用本项目追加的两天付费账户过滤检查下界，并对照独立 SQL。

## F02 重复键改为布尔列表 {#f02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {or: [{price: {lt: 11}}, {price: {gt: 19}}]}) { id } }
```

- 变量 `{}`
- 预期结果　返回 1、2。重复对象键在标准校验时拒绝。
- 执行检查　按括号保持优先级，租户条件始终在整个 OR 外。
- 原文与断言　[Example_queryWithWhereGreaterThanOrLesserThan](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L471)

[示例编辑器](../cms.md#筛选与排序)可递归组合布尔条件。子组取反使用 `not` 包裹该组的 `and` 或 `or`，与同级规则保持独立。三库浏览器测试按相同括号写独立 SQL 核对每条标题和总数。

## F03 集合变量 {#f03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Names($names: [String!]!) { products(where: {name: {in: $names}}) { id } }
```

- 变量 `{"names":["茶","茶"]}`
- 预期结果　只返回一次 1。空集合预期零行。
- 执行检查　参数化集合，禁止空集合省略过滤。验证引号和特殊字符。
- 原文与断言　[Example_queryWithWhereIn](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L411) · [Example_queryWithWhereInTextVariable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/where_in_text_test.go#L14)

## F04 NULL 与否定 {#f04}

字面匹配操作 `contains`、`startsWith`、`endsWith` 和对应的忽略大小写版本共用模式转义与参数绑定。[自省](../../table_compiler_test.go)核对 `TextComparison`、`RegexTextComparison`、`SimilarTextComparison`，数值列不公开文本匹配。[特殊字符用例](../../backend_test.go)匹配含 `%_!` 的真实记录。[组合用例](../../spec_test.go)核对绑定值、前后缀、嵌套否定、租户隔离和越权拒绝。

文本模式取反复用列内 `not`。三库验证 `iLike`、变量绑定和关联过滤。PostgreSQL、MySQL 和[启用正则的 SQLite](../../dialect/sqlite/extended/driver.go) 提供 `regex` 和 `iRegex`。默认 SQLite 仍不公开这两个条件。[独立回归](../../sqlite_regex_test.go)核对自省、跨连接执行、参数绑定、Unicode、空值否定、错误模式、租户和单条 SQL。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {not: {price: {isNull: true}}}) { id } }
```

- 变量 `{}`
- 预期结果　把 2 的价格置 NULL 后仅得 1。
- 执行检查　生成空值判断，不能用等号比较 NULL。拒绝空逻辑对象。
- 原文与断言　[Example_queryWithNullLiteralFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2749) · [Example_queryWithWhereNotIsNullAndGreaterThan](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L438)

## F05 多个关联条件 {#f05}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(where: {category: {name: {eq: "饮品"}}}) { id } }
```

- 变量 `{}`
- 预期结果　返回 1、2。隐藏分类后为空。
- 执行检查　同一关联对象中的条件必须由同一可见行满足，使用半连接。独立关联组可以命中不同记录，否定组包含无可见关联的行。见[多对多用例](../../many_test.go)和[关联条件](../operations.md#关联条件)。
- 原文与断言　[Example_queryWithConditionOnRelatedRows](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L558) · [Example_queryWithSeveralConditionsOnRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L533) · [Example_queryWithWhereOnRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L504)
