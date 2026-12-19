# 排序

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## O01 动态多列排序 {#o01}

[排序权限](22-compatibility.md#筛选和排序的列权限)按表达式实际使用的列检查。授权后的别名排序、主键隐式补序和更新响应中的关联排序均有三库对照。

[排序列复用](22-compatibility.md#order-projection)仅限同层等价表达式。按某列排序时，给返回字段设置别名或条件不会改变记录顺序。统计结果用于翻页时，排序与游标使用同一个聚合值。

四个显式空值方向见[读取与分页](../operations.md#读取与分页)。单页排序与加密游标必须采用同一空值顺序，切换方向后原游标失效。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Sort($by: [ProductsOrderBy!]!) { products(orderBy: $by) { id } }
```

- 变量 `{"by":[{"price":"desc"},{"id":"asc"}]}`
- 预期结果　先 2 后 1。同价按 id 升序。
- 执行检查　只接受枚举和允许列，每项一列。禁止用户字符串作为 SQL 标识符。
- 原文与断言　[Example_queryWithDynamicOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L191) · [Example_queryWithOrderByList](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L308)

### 动态排序与视图

上游用 `Table.OrderBy` 登记命名排序。显式重放把配置中的列和方向展开成列表变量，经自省字段匹配和标准 GraphQL 校验后进入引擎。未知名称和非法方向拒绝执行。生产引擎只接收类型化的 `orderBy`。[CMS 视图](../cms.md#筛选与排序)保存有序字段列表，恢复时核对当前集合的字段及排序方向。

`Example_queryWithDynamicOrderBy` 两次均未给 `before: $cursor` 传值，只读首屏。测试模块从末行取引擎生成的真实令牌，交给原断言检查。同一文档另传回首行游标，验证 before 排除边界行，见[双向分页](05-pagination.md#p04)。另见[转换边界测试](../../tests/graphjin/replay_test.go)。

### 登记排序与权限

[三库对照](../../tests/graphjin/column_policy_test.go)读取自省返回的 orderBy 类型并登记具名查询。按名称执行四次，按商品名排序成功、按不可读价格排序被策略拒绝、按未公开描述排序被输入校验拒绝，最后按商品名仍成功。两次拒绝都应无数据且不发 SQL。登记允许使用指定文档，行列权限仍逐请求检查。

### 按输入列表排序

[列值列表](../operations.md#按主键列表排序)的输入类型与同一列的 `in` 一致。上游的 `order_by: {id: [$list, "asc"]}` 显式写成 `orderBy: {idList: $list}`，同一个变量可以用于筛选。显式重放只转换已发布的升序列表。引擎按公开列名生成列表参数，支持复合主键表上的单列和已登记的 JSON 标量成员。每次至多指定一个列表，可追加普通排序。

- [列表与关联](../../analytics_test.go)用租户 A 的 257 行和租户 B 的 1 行，比较 `[258, 7, 2, 7]` 排序取前四条与独立 SQL 的结果。隐藏的 258 不得出现，重复的 7 只返回一次。根查询和嵌套查询都只执行一条数据 SQL。
- [翻页](../../cursor_test.go)校验跨实例游标续读，调整输入顺序后旧游标失效。游标同时绑定列表列名和有序值。排序需要目标列筛选权限，输出游标还要求目标列读取权限。
- SQL 将列表的每个值作为绑定参数。单个列表上限 200。表达式按输入项数增长，见 [SQLite 一万行基准](22-compatibility.md#列值列表与手动排序)。

[关联排序验收](22-compatibility.md#关联路径与查询文档)补充 CMS 组合排序和视图恢复。显示列与列表表头共用选项，其他可见目标列按关联名和列名保存。

## O02 关联列排序 {#o02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(orderBy: {category: {name: asc}}) { id } }
```

- 变量 `{}`
- 预期结果　同一分类按主键得 1、2。隐藏分类时仍保留父行。
- 执行检查　只允许单值路径，拒绝直接按集合排序。关联排序列也检查权限。与 [P03](05-pagination.md#p03) 联测时，将商品 2 关联到分类 8，并限制只能读取分类 8。按分类名升序、空值在末尾逐行续读，应依次得到 2、1 和空页。扩大可见范围或撤销名称读取权限后复用旧游标必须失败。
- 原文与断言　[Example_queryWithNestedOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L279)
