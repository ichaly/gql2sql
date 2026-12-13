# P2 能力差异与验证记录

[计划](README.md) · [202 个函数与旧基线](../graphjin-cases.md) · [来源范围](../graphjin-operations.md)

## 比较口径

兼容性只衡量业务语义。旧 API 和 GraphJin 原文不要求继续执行。保留历史数据用于定位能力，不能当作新规格通过率。例如原来断言单个对象的测试改成验证列表基数和行内容，同时保留旧预期与变化理由。

上游 v3.28.38 的 332 个集成测试声明中，202 个 SQL 范围测试各关联一个主要 Case，其余 130 个保留在 [baseline.tsv](../../internal/graphjintest/baseline.tsv)。2,111 个源码位置包含重复、负例、辅助函数与编译器片段。P2 应先复核 qcode、psql 和 graph 下的独立语义，再按其他后端、服务和 SDK 分组处理。动态文档通过源函数和实际调用恢复。未归类的语料不能计入已支持。

## 首批三库实测

2026-12-14，版本 `cd1e102`，Go 1.27.4，PostgreSQL 18.4、MySQL 8.4.2、SQLite 3.54.1。通过临时容器和内存库运行，未修改引擎。使用 GraphQL.js 16.15.0 的标准自省请求，以返回结果重建客户端 schema 后检查文档。以下结论限于所列子场景。

| Case | 三库共同结果 | 仍需处理 |
|---|---|---|
| [Q01](02-query.md#q01) | 完整权限下查 1 返回茶，查 3 或 99 都返回空列表，每次 1 条 SQL。显式 null 失败，意外返回 1、2 | 仅 get 时不存在 products，需保留同名根并要求 id。显式空值必须在执行前拒绝 |
| [M03](14-mutation.md#m03) | 校验失败，Mutation.products 不接受 id，0 条 SQL，原名称不变 | 混用 id 和 where 也因未知参数失败。互斥、越权、回滚均未测，不能记为保护已通过 |
| [L01](16-subscription.md#l01) | 完整权限首帧价格 10，修改后 11，删除后空列表。取消后通道关闭。关闭刷新时无订阅根，直接调用也被拒绝 | 仅 get 时缺同名入口。未统计后台每轮 SQL，未测长时间无变化和中途撤权 |
| [I02](20-introspection.md#i02) | 自省请求通过，0 条业务 SQL。三个根均有 products 和 products_by_id。前者为 `[Product!]!`，后者为 `Product`，与目标不符 | 去掉旧根，将类型名改为 Products。不能只删除旧根，否则仅 get 资源将失去入口 |
| [I04](20-introspection.md#i04) | 校验失败，找不到 orderItems，0 条 SQL。当前实例缺少 stripTablePrefixes，实际公布 biz_shop_order_items | 先确定物理名映射和复合键标量规则。最长前缀、冲突及显式名优先级尚不可验收 |

### 主键空值复现

在完整实例下，以下三种请求均执行一次列表读取，返回当前租户的 1、2。第二个操作本应拒绝。变量版在传入 `{"id":null}` 时也返回两行。三库均未返回租户 B 的 3。此处发现的是查询范围被意外放大，未观察到跨租户泄漏。

```graphql
query Omitted { products { id } }
query Literal { products(id: null) { id } }
query Variable($id: ID) { products(id: $id) { id } }
```

逐个按操作名执行。Q01 自身的 `$id: ID!` 拒绝 null，因此需另测可空变量和字面量。[table_query.go](../../table_query.go) 以 `args["id"] != nil` 选择主键路径。这一步无法区分省略与显式 null。下一步追踪参数强制转换前后的值，覆盖变量未提供、默认值、显式 null 和仅 get 配置，校验拒绝时业务 SQL 为零。

### 可复现实验条件

使用独立空库，设置连接池最大连接数为 1。按下列 DDL 准备最小数据。SQLite 使用内存库，另两库用 [测试脚本](../../scripts/test.sh) 相同的临时镜像。示例未启用 NumericScalars。

```sql
CREATE TABLE products(id INTEGER PRIMARY KEY, name VARCHAR(20) NOT NULL, price INTEGER, tenant_id VARCHAR(5));
INSERT INTO products VALUES (1,'茶',10,'A'), (2,'咖啡',20,'A'), (3,'茶',30,'B');
CREATE TABLE biz_shop_order_items(order_id INTEGER, line INTEGER, PRIMARY KEY(order_id,line));
INSERT INTO biz_shop_order_items VALUES (7,1), (7,2);
```

1. 开启自动发现与 CompositeReads，策略返回租户 A，Refresh 为 50ms。分别用完整配置、products 的 Operations 仅 get、仅 list、Refresh 为零、订单行资源名覆盖为 ShopLine 五种配置构建。前三种保持订阅开启。
2. 完整自省后检查三个根的字段和参数。仅 get 时查询和订阅只公布 products_by_id，返回单对象。仅 list 时只公布 products 且拒绝 id 参数。两种受限配置都不开放商品写入。
3. 复用 [P1 目录](README.md)中的文档与变量。普通请求通过 ExecuteOn 配合 [counting](../../transport_test.go) 计数，写入失败后直接回读原行。最后通过 Subscribe 订阅 1，收到首帧后将价格设为 11，收到第二帧再删除 1。收到空列表后取消并等通道关闭。
4. I04 另用物理根名将 `where` 改成 `{order_id:{eq:7}}`。PG 和 MySQL 的比较类型为 IntComparison，返回两行。SQLite 为 StringComparison，必须传字符串 `"7"`，输出 line 也是字符串。两种输入交叉测试均校验失败。覆盖名 ShopLine 时三库均生成 shopLines。这里验证了现有自动复数化行为，尚未验证目标中的公开名直用。

本次使用本地临时的 TestP2Probe，通过 Go overlay 运行。采集文件留在本机 `out/p2/`，不纳入版本库。该探针只用于诊断，测试进程成功不代表目标 Case 全部通过。P4 将以上场景纳入长期断言。

## 证据要求

- 每条结论标记代码版本、数据库版本、配置和角色。附测试名、可重放命令与预期差异，隐藏连接凭证。
- 分别记录文档语法、真实自省重建后的标准校验、变量强制转换、授权、SQL 执行及响应断言。记录首个失败点，未到达的环节标记未测。
- 状态使用通过、失败、配置缺口、未测、不适用。拒绝类测试须命中预期错误并验证无副作用。不能把任意错误当通过。
- 同库查询记录 SQL 次数，写入记录事务边界及回读次数，订阅记录每轮查询、帧顺序和取消。性能对照保持同样投影、数据与负载。
