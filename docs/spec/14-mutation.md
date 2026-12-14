# 表写入

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## M01 单条与批量新增 {#m01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: [{id: 4, name: "水"}, {id: 5, name: "奶"}]) { id } }
```

- 变量 `{}`
- 预期结果　返回 4、5 两行。单条对象按 GraphQL 列表输入规则处理，仍返回列表。
- 执行检查　同一输入定义。统一列集，批次冲突全部回滚，不依赖数据库隐式返回顺序。
- 原文与断言　[Example_insert](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L17) · [Example_insertBulk](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L461) · [Example_insertInlineBulk](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L374) · [Example_insertWithCamelToSnakeCase](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L801) · [Example_insertWithTransaction](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L282)

## M02 输入校验和预设值 {#m02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: {id: 4, name: "水"}) { id } }
```

- 变量 `{}`
- 预期结果　新增 4，由宿主绑定租户 A。空白名称按示例业务约束拒绝。
- 执行检查　租户不在公开写入类型内，拒绝篡改。业务校验失败不得落库。
- 原文与断言　[Example_insertInlineWithValidation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L331) · [Example_insertWithPresets](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L410)

## M03 主键更新 {#m03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation Rename($id: ID!) { products(id: $id, update: {name: "绿茶"}) { id name } }
```

- 变量 `{"id":"1"}`
- 预期结果　返回 [{"id":"1","name":"绿茶"}]。不可见 3 得 []。
- 执行检查　复用更新谓词与写权限，检查修改后可见性。禁止 id 和 where 并传。
- 原文与断言　[Example_update](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L61)

## M04 条件修改与保护 {#m04}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(where: {price: {lt: 15}}, update: {price: 12}) { id price } }
```

- 变量 `{}`
- 预期结果　仅 1 改为 12。省略条件或传空条件必须失败。
- 执行检查　在事务中固定可写集合，拒绝同时传两个动作。不能把空条件折叠成全表更新。
- 原文与断言　[TestWritableDB_MutationsAllowed](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/readonly_test.go#L228)

## M05 按主键写入或更新 {#m05}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(upsert: {id: 1, name: "新茶"}) { name } }
```

- 变量 `{}`
- 预期结果　已存在则更名，换成 4 则新增。
- 执行检查　新增和更新权限均须通过，冲突目标必须是授权主键，禁止跨租户抢占。
- 原文与断言　[编译器 upsert 样例](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/psql/mutate_test.go#L9)

## M06 冲突取已有行 {#m06}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，仅用于带显式主键的单行新增

```graphql
mutation { products(insert: {id: 1, name: "新茶"}, onConflict: get) { name } }
```

- 变量 `{}`
- 预期结果　仍返回茶，记录不变。无关唯一约束错误必须保留。
- 执行检查　并发插入只能出现一个胜者，其余请求在授权后回读。[三库竞争测试](../../conflict_test.go)使用八个并发调用者，核对不同租户、读写拒绝、其他唯一键、嵌套新增回滚和独立 SQL。PostgreSQL 额外等待数据库报告另一条 INSERT 正在被获胜事务阻塞，再提交获胜者，检查单独回读语句可见已提交的数据。
- 边界　依赖数据库事务隔离级别。持有旧快照的外部事务需要调用方处理序列化冲突或重新开始事务。本例没有验证与并发删除交错的场景。
- 原文与断言　[TestInsertOnConflictGetHandlesConcurrentSQLiteWinner](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L227) · [TestInsertOnConflictGetPreservesUnrelatedConstraintErrors](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L135) · [TestInsertOnConflictGetRetriesPostgresStatementSnapshotRace](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L156) · [TestInsertOnConflictGetReturnsStoredRowUnchanged](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L57)

## M07 异值批改 {#m07}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(changes: [{id: 1, patch: {price: 11}}, {id: 2, patch: {price: 22}}]) { id price } }
```

- 变量 `{}`
- 预期结果　回读 1 为 11，2 为 22。重复键拒绝。
- 执行检查　按键匹配，禁止笛卡尔更新，批量处理避免逐行 SQL，失败回滚。
- 原文与断言　[TestBulkUpdateMatchesRowsByPrimaryKey](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L490)

## M08 多根删除 {#m08}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { first: products(id: 1, delete: true) { name } second: products(id: 2, delete: true) { name } }
```

- 变量 `{}`
- 预期结果　本例移除引用约束数据，分别返回茶和咖啡。回读均为空。
- 执行检查　事务内保留删除前授权快照，拒绝 delete: false 和空筛选。
- 原文与断言　[TestMultiAliasDelete](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L422)

## M09 多根顺序与回滚 {#m09}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { a: products(where: {id: {eq: 1}}, update: {price: 11}) { price } b: products(where: {id: {eq: 1}}, update: {price: 12}) { price } }
```

- 变量 `{}`
- 预期结果　a 得 11，b 得 12，最终为 12。向第三根注入约束失败后恢复 10。
- 执行检查　串行执行且中间返回值不能被后续写入覆盖。检查外部事务归属。
- 原文与断言　[TestMultiAliasUpdate](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L294) · [TestMultiAliasUpdateThreeRoots](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L359)
