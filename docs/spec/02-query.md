# 基础查询

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## Q01 按主键定位 {#q01}

[三库上游样例](../../internal/graphjintest/replay_test.go)的 `key_lookups` 对照商品、用户、购买记录、买方邮箱及热门商品视图的独立 SQL。按自省转换 `Example_queryByID`、`Example_queryViewByID`、`Example_queryWithTypename`、`Example_queryWithMultipleTopLevelTables`，每份文档各执行一条数据 SQL。多个根字段仍各自返回列表。类型名来自 schema，分别为 Query 和 Users，保留上游期望的 getUser 和 users 作为差异记录。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
query Read($id: ID!) { products(id: $id) { id name } }
```

- 变量 `{"id":"1"}`
- 预期结果　products 为 [{"id":"1","name":"茶"}]。改传 99 或跨租户 3 得 []。
- 执行检查　主键等值绑定，检查 get。显式 null 拒绝，禁止退化为全表。
- [渲染回归](22-compatibility.md#engine-size)按实际执行的根字段判断投影格式。同表两个别名可合并为一条 SQL。跳过其中一个后按单根处理，保留列表形状和租户隔离。
- 原文与断言　[Example_queryByID](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L607)

## Q02 表名与响应别名 {#q02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ list: products { __typename id } news(id: 1) { id } }
```

- 变量 `{}`
- 预期结果　list 有 1、2，类型名 Products。news 仍按原名返回一项。
- 执行检查　同库合并，别名只影响响应键。构建时拒绝命名冲突。
- 原文与断言　[Example_query](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L18) · [Example_queryWithAlternateFieldNames](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L581) · [Example_queryWithCamelToSnakeCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2217) · [Example_queryWithTypename](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2287)

## Q03 多根查询与空集 {#q03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ a: products(id: 1) { id } b: products(id: 99) { id } }
```

- 变量 `{}`
- 预期结果　a 为 [{"id":"1"}]，b 为 []。
- 执行检查　一次查询中隔离根条件，改变别名不能改变授权。
- 原文与断言　[Example_queryWithMultipleTopLevelTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1095)

## Q04 复合主键与确定顺序 {#q04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ orderItems(where: {orderId: {eq: 7}, line: {eq: 2}}) { line } }
```

- 变量 `{}`
- 预期结果　仅第 2 行。省略 line 则按完整键返回 1、2 行。
- 执行检查　部分键用 where 查询列表。完整定位可使用 `orderItems(id: {orderId: 7, line: 2})`。复合主键的 id 是自省公开的输入对象，各列必填。任一键列未公开则不提供 id。拒绝不稳定游标。另用 [TestCompositeRelations](../../table_compiler_test.go) 将双列主键定位和反向列表与独立 JOIN 对照。
- 原文与断言　[TestCompositePKFilterWhere](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L101) · [TestCompositePKLookup](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L15) · [TestCompositePKOrderBy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/composite_pk_test.go#L61)

## Q05 视图与跨 schema 名称 {#q05}

三库 · [主场景与边界已接入回归](22-compatibility.md#三库规格入口)，跨 schema 限 PostgreSQL

```graphql
{ publicProducts(id: 1) { name } }
```

- 变量 `{}`
- 预期结果　已声明唯一键的只读视图返回茶。无键版本不公布 id 参数、after 和 cursor。声明键实际重复时，根字段按 id 读取失败。
- 执行检查　显式配置可见列及真实来源。重名资源构建失败，视图不开放写入。
- 原文与断言　[TestMutiSchema](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_pg_test.go#L509) · [Example_queryViewByID](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1910) · [Example_queryWithSyntheticTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1008) · [Example_queryWithView](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L1960)

### 按角色绑定 PostgreSQL schema

上游 `TestMutiSchema` 在 20 个 schema 下各建 5 张表，随机选择其中一张空表。[测试宿主](../../internal/graphjintest/roles_test.go)仅接受已核对的单表授权，按角色指定的 schema 构建 `postgres.WithSchemas`，只注册获准的物理表。查询端的 `@schema` 必须与绑定相符，测试适配器才去掉指令并按真实自省转换字段。生产文档直接使用公开根字段，客户端不能修改搜索路径。隐藏的 `colUMN_12` 用作行范围，`Grant.Match` 的 nil 值生成 `IS NULL`，页长上限为 1。

另在两个 schema 中各建一张同名表。[TestReplay/postgres/schema_rule](../../internal/graphjintest/roles_test.go) 在授权表写入一条隐藏行和两条可见行，未授权表写入同编号、不同值的行。按编号排序，核对独立 SQL 返回的编号 2 和 `colUMN_13` 值 22，计一条业务查询。匿名请求执行零条业务 SQL。缺少 schema 声明、指定其他 schema 和不同的角色上限不能走这项测试映射。

### 当前账号投影

[checkCurrentUser](../../internal/graphjintest/replay_test.go) 在 GraphJin 种子库把 users 的公开名设为 me，仅公开 id、email。商品通过 owner_id 关联用户并继承其行范围。自省只含 me 和 products 两个业务查询，无突变。账号编号来自可信上下文，客户端同名变量不能扩大范围。无身份、直接查询 users 或请求未公开列都不执行数据 SQL。四个账号共用一个引擎并发读取，见[权限验收](19-permission.md#h06)。保留列表契约，不公开上游的 `@object`。

## Q06 事务中的查询 {#q06}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
{ products(id: 1) { price } }
```

- 变量 `{}`
- 预期结果　同一事务先改为 11，读到 11。回滚后新请求仍读到 10。
- 执行检查　使用调用者连接，避免读到旧缓存或把未提交值写进共享缓存。
- 原文与断言　[Example_queryInTransaction](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L57)
