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
