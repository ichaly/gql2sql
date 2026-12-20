# 变量与片段

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

同一文档在扫描 512 份一次性文档后仍可复用。变更变量与身份须重新得到对应的可见行或空列表。即使缓存索引相同，也只有原文完全相同才允许复用，见 `TestDocumentCacheChurn`。[本轮复核](core-review.md#engine-paths)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

[重复字段错误](22-compatibility.md#重复文档与纠错)使用完整原文摘要。片段位置、别名、原始错误和候选列表在重复请求中保持一致，修改某次返回值不影响其他请求。未登记文档不得通过历史诊断获得提示。

## V01 默认变量与覆盖 {#v01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Detail($id: ID! = "1") { products(id: $id) { name } }
```

- 变量 `{}`
- 预期结果　默认得茶，传 2 得咖啡。删掉定义保留变量引用时标准校验失败。
- 执行检查　复用已校验结构，变量每次独立绑定，禁止把首次参数写入缓存。
- [执行计划复测](core-review.md#execution)　`TestVariableDefaultIsolation` 和 `TestOperationPlanIsolation` 核对省略、显式空值和覆盖。两种身份并发执行同一文档的两个操作，字段别名和 `@include` 只影响当前响应。
- 原文与断言　[Example_queryWithVariables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1041) · [Example_queryWithVariablesDefaultValue](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1069)

[嵌套默认值](../../tests/graphjin/literals_test.go)将编号列表绑定到 in 条件，另用自省获得的 where 类型声明包含 or 分支的非空输入对象。每份文档按省略、覆盖、再次省略的顺序执行。结果须与独立 SQL 按主键排序后的完整列表相同，覆盖时输入顺序 4、2 应返回 2、4。

### ID 与整组条件

`query Find($filter: UsersWhere!) { users(where: $filter) { id } }` 可以把整组筛选作为变量。列表和对象内的 ID 与根参数共用[输入校验](../../id_input_test.go)。传字符串或整数，超长编号优先传字符串。Go 的有限整数值浮点数可用，json.Number 必须保留整数形式。布尔、对象、小数或非法数字不能隐式转成文本主键。查询、突变和订阅均有反例，见[三库记录](22-compatibility.md#外键路径与条件变量)。

### 宿主提供的价格阈值

[TestReplay/price_variables](../../tests/graphjin/replay_test.go) 读取上述两份上游文档。显式通道把编号和原价格条件合并到同一个 `where`，保留原字段选择。宿主在绑定前设置数值 `product_price=50`，覆盖客户端同名值。省略类型的编号默认值改为 `$product_id: ID! = 70`。其余声明由自省生成。仅在测试宿主支持这一种配置，不能将变量合并用作任意文档的访问控制。

三库每份文档依次核对 70、1、71、70，首尾两次使用原始变量。中间两次请求都附带伪造的零阈值，商品 1 仍返回空列表，71 可见。每次一条业务 SQL，独立查询按编号和 `price > 50` 核对编号、名称及空列表。上游原断言要求单对象，仍计失败。

[TestAggregateExpression](../../aggregate_test.go) 同时验证标准 `Float` 的默认值、有限小数和嵌套列表输入。字符串、布尔、无穷值和 NaN 在发送 SQL 前被拒绝。

## V02 片段复用 {#v02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Both { a: products(id: 1) { ...Card } b: products(id: 2) { ...Card } } fragment Card on Products { id name }
```

- 变量 `{}`
- 预期结果　a 为茶，b 为咖啡。循环片段应在校验阶段拒绝。
- 执行检查　合并重复字段，按实际投影授权，别名不能绕过冲突校验。
- 原文与断言　[Example_queryWithFragments1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1131) · [Example_queryWithFragments2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1166) · [Example_queryWithFragments3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1202)

### 片段与字面量

[独立三库对照](../../tests/graphjin/literals_test.go)使用同一份自省类型和正常执行入口。片段可先引用后定义，重复使用同一个子片段不会丢字段。对同一响应键，字段和参数相同则合并选择，参数不同应使用别名。嵌套关联与根字段遵循同一规则。

[操作原文](../../tests/graphjin/literals_test.go)按完整文档登记。前置注释、片段前置和后置、匿名操作分别检查。具名操作允许只传名称。显式提交正文时删除前置注释或追加空格都应在 SQL 前拒绝。嵌入的订阅文本、JSON 文本、路径和控制符作为普通字符串数据按原值比较。

- V01 校验两个默认值独立绑定，覆盖其中一个或两个后再省略，恢复默认结果。数字比较参数按列的自省类型声明。指数形式与 SQL 数值比较，13 种非法数字在执行前拒绝。
- V02 按文档检查展开后的深度和数量。选择深度上限 24，选择总数上限 2048，计入定义和每次展开。只有一个商品根、22 层片段和最终字段的文档可用，多一层拒绝。含两个相同展开的样例中，681 个字段计 2046 项，682 个字段计 2049 项。
- [登记查询测试](../../persisted_test.go)核对转义前后的文档摘要、未登记等价正文和缓存命中。[词法测试](../../internal/querylimit/limits_test.go)覆盖普通字符串、块字符串、注释、制表符、字面反斜线和两个连续参数。
