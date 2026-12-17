# 指令

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## D01 标准条件选择 {#d01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Visible($show: Boolean!) { products { id price @include(if: $show) name @skip(if: $show) } }
```

- 变量 `{"show":false}`
- 预期结果　返回 id、name，无 price 键。true 时只返回 id、price。
- 执行检查　投影只含需要的列。变量缺失、传字符串或数字均在执行 SQL 前拒绝。跳过整个根字段时也不访问数据库。片段中被省略的列不进入 SQL 投影。
- 原文与断言　[Example_queryWithSkipAndIncludeDirective1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1319) · [Example_queryWithSkipAndIncludeDirective2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1347) · [Example_queryWithSkipAndIncludeDirective3](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1376) · [Example_queryWithSkipAndIncludeDirective4](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1414) · [Example_queryWithSkipAndIncludeIfArg](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1291)

[上游四份条件文档](../../internal/graphjintest/replay_test.go)在 `TestReplay/native_reads/directives` 各核对正反两种条件。角色由对照宿主指定，布尔变量由请求提供。分别覆盖根、字段、所有字段被省略后保留空对象的列表。SQLite、PostgreSQL 和 MySQL 共 24 次执行，每次一条数据 SQL，商品编号、名称和账号编号与独立 SQL 一致。上游断言要求被跳过的键为 null，标准指令省略键，因此严格对照仍失败。

### 逐行条件投影

[列参数示例](../operations.md#读取与分页)以本表的 `where` 输入判断单行，条件为假或未知时仍返回字段键，值为 null。只有宿主在 `Resource.Conditional` 指定的物理标量列和计算字段接受该参数，输出可空。客户端不传条件仍可取原值，服务端必须独立鉴权。空对象、显式 null、未传入的条件变量和聚合行不允许使用条件投影。

[三库回归](../../conditional_test.go)使用独立的 CASE 表达式核对相反条件下同一字段的两个别名。嵌套条件只匹配可见目标。明细、嵌套与多根请求各一条数据 SQL。查询拒绝越权筛选和读取时不执行数据 SQL。首行隐藏编号仍按真实主键翻到第二行。订阅在价格越过阈值时从 null 更新为编号。写入结果使用事务内的授权回读，条件引用的列被拒绝时回滚更新。

计算字段沿用同一条件编译路径，先绑定条件参数，再绑定计算参数。示例商品的 `discounted(percent:20, where:{price:{gt:1}})` 和 `coverDescription(where:{price:{lt:1}})` 使用商品条件。后者还需封面可见。计算字段有必填参数时仍须提供，不传 where 时返回正常计算值。条件用到的筛选列和计算依赖均独立验权。

对照工具仅在自省确认支持列参数后将 `includeIf` 映射为 `where`，将 `skipIf` 的条件置于 `where.not` 中。原始例子比较非空主键。可空列的 SQL NOT 对未知值仍返回未知，需要包含空值时请显式写出 `isNull` 分支。

## D02 角色条件 {#d02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products { id price } }
```

- 变量 `{}`
- 预期结果　无价格权限时拒绝访问或在受限 schema 校验失败，不静默添加字段。
- 执行检查　授权由宿主决定，客户端指令不能切换身份。宿主仍按实际投影鉴权。受限身份传 true 请求价格时必须拒绝，传 false 只返回允许的列和行。
- 原文与断言　[Example_queryWithAddAndRemoveDirective1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1444) · [Example_queryWithAddAndRemoveDirective2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1472) · [Example_queryWithSkippingAuthRequiredSelectors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2111)

### 账号停用与动态授权

[checkAccountBlock](../../internal/graphjintest/replay_test.go)在 GraphJin 的三库种子上对照 `Example_queryBlockWithRoles` 和 `Example_queryBlockWithGraphQLRoles`。测试宿主只从可信上下文取账号，用单独的内部 GraphQL 查询读取 disabled。独立 SQL 核对同一事务的判断结果。账号 50 已停用，9999 不存在，两者均拒绝。账号 1 可读，在事务内停用后重用相同查询立即拒绝。每次只查一次身份，拒绝时不再查询用户列表。请求额外传入的 role 和 user_id 不能改变身份。

这里验证的是策略回调与引擎组合的行为。上游要求返回 `{"users":null}`，本项目拒绝访问时返回 GraphQL 错误，不把这两条记为原断言通过。内部查询使用独立的测试引擎，生产宿主须自行授权身份数据读取，不能将该入口暴露给客户端。

### 对照中的角色与空值

[对照工具](../../internal/graphjintest/candidate_test.go)只在取得请求上下文后判断固定样例中的 `anon` 与 `user`。请求携带的 `role` 变量不能切换身份。无上下文的静态扫描不会推断角色。

- 显式重放时，`@add` 和 `@remove` 按宿主判断结果转为标准 `@include` 和 `@skip`。即使一个对象的全部字段都被省略，仍保留空对象和列表长度。
- 四个 `Example_queryWithSkipAndIncludeDirective` 用例要求保留键并输出 null。标准指令直接省略键。对照保留原断言，不补写响应键。
- [订阅变量](16-subscription.md#l01)验证了首帧和刷新帧的字段选择与筛选条件不会随调用方修改而改变。
