# 递归

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## T01 上下级与深度 {#t01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ categories(id: 8) { walk(direction: parents, depth: 2) { id } } }
```

- 变量 `{}`
- 预期结果　父级只含 7。反向从 7 找 children 得 8。
- 执行检查　递归逐层过滤，排除起点并按键去重，深度范围为 1 至 16，越界在 SQL 执行前拒绝。非起点上的环最多展开至深度上限。可见节点不匹配 where 时仍递归，隐藏节点阻断路径。排序、筛选和游标沿用[列表规则](../operations.md#读取与分页)，游标额外绑定遍历方向和深度。
- 原文与断言　[Example_queryWithRecursiveRelationship1](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2001) · [Example_queryWithRecursiveRelationship2](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2039)

### 按路径筛选起点

[输入示例](../operations.md#递归关系)使用 `CategoriesWhere.walk`。三库在同一环路中按名称查找 9。向上找一层得到起点 7，向下找一层得到 8，向下找两层或十六层均得到 7、8。起点 9 不能经环路命中自己。另用下方 T02 的独立 SQL 核对取反后能否保留起点 7。

[契约测试](../../walk_test.go)验证无权使用自关联、键列或目标条件字段时不执行 SQL，缺少方向、缺少条件和空条件也会失败。移动节点后订阅更新祖先集合，隐藏中间节点后整条路径失效。

### 上游样例对照

对照工具仅在自省确认存在自关联 `walk` 后，将同表字段上的 `find: "parents"` 或 `find: "children"` 转成对应方向，并显式指定深度 16。该上限不等同于无限遍历。引擎只公开 `walk`。

[TestReplay/native_reads/recursive](../../internal/graphjintest/replay_test.go) 在三库读取固定版本的三个上游文档和原变量，按真实自省转换后每次请求执行一条数据 SQL。独立的递归 CTE 从两条评论出发核对节点顺序与总数，遍历最多 16 层。三库实测从评论 50 向上按 ID 倒序取前五项，依次为 49、48、47、46、45。从 95 向下得到 96 至 100，聚合计数为 5。三例根字段均返回单元素列表，原断言要求对象，严格对照仍失败。

## T02 递归聚合 {#t02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)

```graphql
{ categories(id: 7) { walk(direction: children, depth: 1) { id products { countRows } } } }
```

- 变量 `{}`
- 预期结果　8 下汇总为 [{"countRows":"0"}]。
- 执行检查　先确定可见节点再聚合，重复路径不应重复计数。
- 原文与断言　[Example_queryWithRecursiveRelationshipAndAggregations](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L2072)

### 环路与行权限

[三库回归](../../spec_test.go)在事务中构造 7 → 8 → 9 → 7 的环和 9 → 10 → 11 的分支。只统计名称匹配的 9 和 11。先隐藏 10，再放开 10，最后隐藏 8。同一 GraphQL 请求依次得到 1、2、0，与按固定路径连接的非递归 SQL 去重计数一致。每次请求只执行一条数据 SQL。

## 自关联写入防环 {#acyclic}

[配置示例](../transactions.md#自关联防环) · [三库用例](../../acyclic_test.go)

| 操作 | 断言 |
|---|---|
| `units(code, org, trunk_ref)`，`a ← b ← c` | 自指、把 a 挂到 c、指向包含跨租户边的链均回滚。直接不可见的上级仍报关联目标不可用。自省使用 `trunkRef`。 |
| 同一事务先把 a 挂到 c，再把 b 改成根 | 最终为 `b ← c ← a`，宿主的 `ValidateRows` 仍收到两个键。最终有环时，前序新增和批量改名一起回滚。嵌套更新和数据库默认值产生的环同样拒绝。 |
| 无租户的 202 层链，批量更新 1、200、201 行 | 触及第 201 个节点的环不能部分提交。指定新上级、检查数量、关闭回读时，分别执行 3、3、4 次查询和 1、1、2 次写入。 |
| 同表 `manager` 与 `mentor` 分别使用手工关联 | 每条链独立。普通标题更新不读祖先，关闭约束允许普通图。 |
| 两个请求分别将根挂到对方的子节点 | 只允许其中一个提交，独立 SQL 检查最终关系。SQLite 的内存测试库串行使用一个连接，PostgreSQL 和 MySQL 使用连接池。 |

### 深树移动与普通写入对照

2026-12-18，Apple M1 Max、Go 1.27.4、SQLite。用 `f2becfd` 和本次工作区各构建测试二进制，旧版移动基准使用同一夹具调用原扩展。按 ABBA 顺序交替运行三轮，每版每项取 6 次中位数，单项 400 ms。耗时包含事务开启与回滚。以下为本机结果。

| 基准 | 耗时 μs/op，原版 → 本次 | B/op，原版 → 本次 | allocs/op，原版 → 本次 |
|---|---:|---:|---:|
| 移动 1 个节点 | 57.58 → 39.31 | 3650 → 4149.5 | 78 → 92 |
| 移动 200 个节点 | 442.18 → 420.64 | 73796 → 71677 | 1777 → 1783 |
| 普通嵌套更新 1 行 | 77.93 → 79.42 | 23899.5 → 23903 | 448 → 448 |
| 普通嵌套更新 50 行 | 195.31 → 199.81 | 50715 → 50770.5 | 566 → 566.5 |
| 普通嵌套更新 200 行 | 527.50 → 529.74 | 135720 → 135724.5 | 1022 → 1022 |

[移动基准](../../hierarchy_test.go)共 402 个节点。将从编号 402 开始的末端节点移到另一棵树的根。只递归新上级，直接锁定待移动节点。两个规模均 1 查 1 写，单条移动多分配约 500 字节。[普通嵌套更新](../../write_relation_test.go)没有启用约束，均为 3 查 3 写，耗时中位数变化为 +0.42% 至 +2.31%。

```sh
go test -run '^$' -bench '^Benchmark(MoveAction|NestedRelated)$' -benchmem -benchtime=400ms -count=6 .
```
