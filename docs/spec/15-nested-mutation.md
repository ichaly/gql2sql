# 关联写入

[写入生命周期](dbhooks.md)补充约定。子行与父行共享事务，回退保存点时一同丢弃后登记的通知和失效标记。受管表可嵌套新增，禁止通过关联改绑、关联更新或集合编辑绕过受管目标的主键和版本检查。

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

批量新增由引擎传递父键，目标可见性检查与显式连接相同。即使指定 `returnRows: false`，不可见的父行仍使整笔写入回滚。`TestChildInsert` 用独立 SQL 核对结果。[本轮复核](core-review.md#engine-paths)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

父行内的 [JSON 对象数组](10-json.md#j01)与关联表分开处理。整列保存时只校验已登记的关联目标，不创建目标记录。显式开放 `Writable` 后，新增、更新和批量变更共享同一个输入类型和目标校验。

## N01 连接已有记录 {#n01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: {id: 4, name: "水", category: {connect: 7}}) { category { id } } }
```

- 变量 `{}`
- 预期结果　4 关联 7。目标不存在或不可见时不创建 4。
- 执行检查　同时授权源写入与目标连接，禁止通过 ID 探测其他租户。
- 目标原值　[U172](22-compatibility.md#编译器关联写入与严格输入) 使用 `{connect: 5, expected: {email: {eq: "test@test.com"}}}`。自省中的 Connect 和 Link 输入共享目标 Where 类型。附加条件不能扩大服务端授权，同列每个目标仍共用一次锁定查询。违反条件时回滚，包括同一次写入新建的其他关联。
- 原文与断言　[Example_insertIntoTableAndConnectToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L757) · [Example_updateTableAndConnectToRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L147)

[按主键调整子记录归属](../operations.md#更新父记录并调整子记录归属)已接入上游同时绑定和解绑的例子。[三库测试](../../tests/graphjin/replay_test.go)从原始文档和变量生成一个用户突变，更新用户 100 的姓名、移入商品 99、移出商品 100。按原始用户对象逐字段对照并用独立 SQL 核对两个商品的归属。尝试移出属于用户 98 的商品 98 时，用户姓名和商品 98 至 100 的归属保持不变。上游断言要求单个用户对象，项目按根列表返回该对象。

CMS 单独调整子项归属时使用[逐行带条件批改](14-mutation.md#m07)。每条子项可以有不同的原父键，保存时只更新子表。若用户同时修改父记录，仍可用上面的父表 `update` 配合 `attach` 或 `detach`。示例界面把父资料编辑与子项归属调整分开提交。

### 按条件绑定 {#condition-match}

2026-12-20 [上游解析器](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/mutate.go#L747-L781)直接将 connect、disconnect 内容作为条件。项目保留 N01 的主键与原值约定，无主键时改用目标表自省声明的 `where`。单值关系要求唯一可见命中，反向移入和移出各限 1 至 200 行，可用 `expectedCount` 核对数量。多个条件可能选中同一行，按主键顺序锁定并逐个核对。重复引用允许，两个方向同时选中同一行则回滚。空匹配、拒绝目标和缺失目标都不暴露隐藏记录。

- [三库竞态及自省](../../relation_match_test.go)验证插入三行、两个条件指向同一目标、换绑、双向调整、跨租户、原值过期、空条件、重叠、数量不符、越权与多根回滚。三条插入只需一次目标锁定和一次写入。联合调整另需三次查询、三次写入，提交后独立 SQL 逐行核对 8 个外键。自关联回读只使用实际锁定的主键。
- [编译器专项](../../tests/graphjin/psql_write_test.go)保留 U172 的 id 和邮箱双重断言。新增去掉 id、只按邮箱选取的变体验证回读与数据库外键，不增加上游用例计数。首次独立 MySQL 专项遗漏脚本的 `parseTime=true`，日期显示格式不同。恢复固定连接选项后该库原断言通过。
- SQLite 10,000 个有唯一索引的目标，三轮交替各 350 ms 取中位数。200 项条件绑定将投影的重复拼接改为一次拼接，6.18 → 5.85 ms/op，2,322,736 → 1,173,585 B/op。1 项与 20 项耗时分别 +1.77%、−4.52%。对比引入条件绑定前，既有 11 项嵌套新增及修改基准三轮各 260 ms 的耗时变化 −7.54% 至 +3.14%。

## N02 创建关联记录 {#n02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(insert: {id: 4, name: "米", category: {insert: {id: 9, name: "粮食"}}}) { category { name } } }
```

- 变量 `{}`
- 预期结果　创建分类 9 和商品 4，回读粮食。
- 执行检查　依赖有序写入，批量子项失败整体回滚。禁止 insert 和 connect 同时出现。
- [TestNestedParents](../../spec_test.go) 用同一批两条采购记录交叉新建和绑定客户、商品，再由商品绑定已有负责人。三库均执行 3 次写入和 4 次查询，包含三次目标校验和一次选集回读。另用独立 SQL 连接三张表，核对每条采购的外键配对和租户。指定另一租户的负责人时整批回滚，三表都不留下新增记录。
- 反向新增通过 `categories(insert: [{id: 9, name: "粮食", products: [{id: 4, name: "米"}]}])` 自动写入父键。[N02 children](../../spec_test.go) 在三库分别新增两条分类和三件商品，2 次写入、2 次查询，独立 SQL 核对归属。重复子主键会回滚所有写入。子输入不公开父键或返回父级的关联，两种覆盖尝试都在 SQL 前拒绝。
- [TestNestedChildren](../../write_relation_test.go) 验证两级反向列表。两条父记录、三条中间记录、三条末层记录，独立 SQL 核对跨层配对与租户。显式主键共 3 次批量写入、2 次目标校验与 1 次回读。自动生成主键时对前两层分别取回 2 和 3 个键，末层仍只写入一次，共 9 条 SQL。末层权限拒绝、约束错误和同批 201 个子记录均回滚。SQLite 的 `TestNestedChildCycle` 覆盖两张表互相引用时八层成功、第九层回滚。自引用单表沿用 [N03](#n03)。
- 同一用例的 `optional columns` 在三层分别省略列、写入 null 或具体值。四条末层记录中前两条合并，第三条写 null，第四条恢复数据库默认值。两次父级写入、两次中间级写入、三次末层写入、两次目标校验与一次回读共 10 条 SQL。独立 SQL 验证末层主键顺序与跨层归属。末组违反约束时三表均为空。
- [TestInsertInputPath](../../write_relation_test.go) 核对同一故事的负责人和编辑均指向作者时，两种反向新增分别绑定对应外键。子项校验失败按原始父项和子项下标报告，保留响应别名、应用错误码和错误链。正向新增排除同时出现的已有记录连接。多行 SQL 失败时不猜测失败行。
- [TestWriteJSONRows](../../json_rows_test.go) 在同一次新增中保存分类计数数组及两条子表记录。独立 SQL 确认两条子记录都属于新父行及其租户。更新已有主键的数组保留子记录。子键冲突时父行回滚，显式指定父键的子输入被拒绝。
- 上游 `Example_insertIntoTableAndRelatedTable1` 和 `Example_insertIntoTableBulkInsertIntoRelatedTable` 新建用户 1005 或 10051 时，仍在子商品中指定 `owner_id: 3`。[上游编译器](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/mutate.go#L822-L945)先保留关系外键，再跳过已由关联填写的同名标量。测试客户端仅在自省中确认子表存在该列、普通新增可绑定该父表、嵌套输入移除了这个关联且未另行传入绑定对象时，省略该标量。引擎只公开自动绑定父键的嵌套输入。传入其他未知字段、对象、空值或重复关联仍交由校验拒绝。三库各用 5 条 SQL 完成单件和两件商品的新增及回读，独立 JOIN 核对归属。
- [嵌套关联回放](../../tests/graphjin/replay_test.go)沿自省中的父表输入与输出关系找出子表。子行的其他单值外键可转成 `connect`，例如 `topic_id: 7`。父键由新建作者绑定，未填写标题的文章使用数据库默认值。拒绝未声明的外键、同一关联重复输入和无效目标。该场景是独立补充测试，不计入上游原始通过数。
- [显式回放客户端](../../tests/graphjin/explicit_test.go)仅在自省声明单值关联输入时，将变量中的裸关联对象转换为 `insert`，将 id 条件转换为 `connect`。同一对象内的其他非空等值条件按自省放入 `expected`，不支持的字段和空值保留原输入使校验拒绝。没有直接写字段时，按读选集相同的规则查找唯一关联。例如 `user_id` 对应的目标只有在公开 ID 绑定时才可连接。保留额外条件和冲突字段让校验拒绝，JSON 标量内部键不参与转换。引擎仍只公开上面的标准输入。
- 原文与断言　[Example_insertIntoMultipleRelatedTables](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L504) · [Example_insertIntoTableAndRelatedTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L573) · [Example_insertIntoTableAndRelatedTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L634) · [Example_insertIntoTableBulkInsertIntoRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L682)

## N03 递归写入 {#n03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { categories(insert: [{id: 9, name: "茶类", parentId: 7}, {id: 10, name: "绿茶", parentId: 9}]) { id } }
```

- 变量 `{}`
- 预期结果　生成 7 → 9 → 10。循环引用拒绝。
- 执行检查　预检依赖环与父节点权限，按依赖批次执行，不为每层生成不同入口。
- 原文与断言　[Example_insertIntoRecursiveRelationship](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L852) · [Example_insertIntoRecursiveRelationshipAndConnectTable1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L895) · [Example_insertIntoRecursiveRelationshipAndConnectTable2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/insert_test.go#L937)

[上游显式转换](../../tests/graphjin/explicit_test.go)仅在自省中有唯一可写的同表父键、各层有独立编号、`where.id.in` 恰好等于整批编号时，把 `find: "children"` 的新增链展开为同列批次。根行父键为 null，子行引用上一级编号。回读直接使用本批新增行。筛选子集、额外编号、反向查找和冲突父键不作该转换。[测试](../../tests/graphjin/replay_test.go)核对三层结果和拒绝场景。原始 GraphJin 语法仅供对照。

[三库原始变量对照](../../tests/graphjin/replay_test.go)取自 `Example_insertIntoRecursiveRelationshipAndConnectTable1` 和 `Example_insertIntoRecursiveRelationshipAndConnectTable2`。分别创建评论 5003、5004，把已有评论 5、6 从原父键 4、5 换绑到新评论。第二例还连接商品 26 与用户 3。在同一个根字段返回新评论和子列表，通过独立 SQL 自连接确认实际归属和外键。每库两例各执行 5、7 条数据 SQL。显式回放从自省确认同表关联和可写父键后，将仅含 `find: "children"` 与精确主键 `connect` 的对象移到 `attach`。第一例把恰好覆盖父子两个编号的条件传给 [returning](../operations.md#回读自关联变更)，保留降序和同层列表。第二例省略回读条件，单个父对象仍在列表中，保留与上游 `@object` 断言的差异。

新建父记录时，用 [attach](../operations.md#新增父记录并移入已有子记录) 绑定已有子记录。使用 `expected` 校验原父键。[N03 attach](../../spec_test.go) 在三库用独立 SQL 核对父子关系。子记录跨租户或原父键不匹配时，新父记录也回滚。

```graphql
mutation Attach($id: ID!) {
  categories(
    insert: {id: 9, name: "Root"}
    attach: {categories: {ids: [$id], expected: {parentId: {eq: 7}}}}
  ) { id parentId categories { id parentId } }
}
```

GraphQL.js 从三库自省重建 schema 并校验换绑文档。传入 `{"id":"8"}`，根列表返回新分类 9，其子列表返回分类 8。[TestSelfReturning](../../write_relation_test.go) 还核对同层返回、移出后父键为空、无关主键排除、禁止过滤时回滚及空结果。

## N04 修改关联 {#n04}

[三层提交专项](../../write_relation_test.go)在 SQLite、PostgreSQL、MySQL 各验证每层 1、50、200 行。最末叶子冲突时，错误路径必须包含对应下标和 expected，原有冲突值不变，其余全部回滚。行校验登记通知后、提交前取消请求，独立 SQL 检查全部行仍为原值，通知次数为零。使用原输入重试成功，按层核对每行，禁用回读时返回空列表，只通知一次。该夹具没有租户列，跨租户约束和读写分权由独立夹具验证。

[中间层旧值校验](../../write_relation_test.go) `TestGuardedIntermediateRows` 覆盖全层只校验和同层混合修改。三层各读取一次，分别写两次和三次。中间项仍参与授权、归属检查和目标锁定，只有实际修改的记录交给写入校验器。过滤只校验项后，错误下标仍对应原请求。旧值不符或末层失败时整批回滚。

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
mutation { products(id: 1, update: {category: {connect: 8}}) { category { name } } }
```

- 变量 `{}`
- 预期结果　商品 1 转入冷饮，原分类 7 保留。
- 执行检查　禁止借换绑修改目标表。同时修改目标行使用 [related](../transactions.md#更新已关联记录)，分别验证两端读取和修改权限。支持最多八层正向、反向及[自关联更新](../transactions.md#多层关联更新)。重复命中同一行时拒绝操作。两端均有单列主键时支持[复合外键](../transactions.md#复合外键)。不含复合主键表写入、中间表或更新时同时换绑。
- 逐项修改　[TestRelatedChanges](../../write_relation_test.go) 按请求顺序标记重复主键、其他归属、原值不符和单项输入错误。嵌套两层的不同补丁共三次锁定和三次合并更新，独立 SQL 对照各条名称、未选项和上级校验失败后的回滚。
- 多层验证　[TestNestedRelatedUpdate](../../write_relation_test.go) 在文件夹下筛选条目，再同时修改条目的作者与笔记。根条件须命中一条，条目和笔记各核对两条。计数越界、显式空值、遗漏变量和部分命中均须失败。笔记层计数冲突返回 `["related","entries","related","notes"]`。核对布尔条件、隐藏行、不可读的中间外键、末层撤权、循环命中和上层约束失败时整笔回滚。TestRelatedDepth 使用递归变量，八层成功，第九层在数据 SQL 前拒绝。
- 原文与断言　[Example_updateMultipleRelatedTables1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L98) · [Example_updateTableAndRelatedTable](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/update_test.go#L191)
