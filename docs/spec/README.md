# gql2sql 开发计划

**P2 持续核对，P3–P6 按业务流程同步推进。** P0 已记录确认的设计决策，P1 已整理 20 类、72 个目标 Case，并关联固定基线中全部 202 个 SQL 测试。已合并表操作入口，首批规格接入三库测试，[独立 CMS](../cms.md) 已有可运行示例。当前可执行 API 见[使用文档](../operations.md)，目标 API 见[命名与类型](01-naming.md)。

## 开发主线

以 gql2sql 为交付主体。用 Directus 场景暴露通用能力缺口，先实现并独立验证项目公开 API，再由 CMS 宿主和管理前端示例做端到端验收。控制台仅演示引擎配置。交接时分别记录引擎能力、示例接入和未验证行为。

已在示例内实现的文件读写、分享与权限、历史版本、自动化等逐项复核。仅提取跨业务机制。流程定义、角色和数据模型留在示例宿主，展示约定放在可选扩展。下一步由示例客户端消费分段查询，再核对上传和对象存储生命周期。

[文件分段读取](../operations.md#按版本分段读取文件)已移至可选包 `extensions/files`，通过引擎的受权查询访问记录。独立 `TestFileChunks` 在 SQLite、PostgreSQL 和 MySQL 验证跨段字节、版本、租户、行约束、字段拒绝与无效偏移。每段按主键发出一条 SQL，未测量数据库内部扫描字节数。隔离 S3 服务的 `TestObjectLifecycle` 验证分享范围和撤销。运行 `scripts/test.sh`、独立模块检查和文档构建通过。两种存储模式均从真实自省校验 15 段 CMS 文档，与前版干净种子库的 23 个集合结果一致。[独立模块回归](22-compatibility.md#引擎与示例隔离)覆盖现有下载路径。浏览器尚未接入按需分段下载。

## 阶段和退出条件

| 阶段 | 状态 | 交付与完成条件 |
|---|---|---|
| P0 设计基线 | 已记录 | [设计原则](00-principles.md)和[命名约定](01-naming.md)明确单一路径、列表返回、权限、性能以及无兼容要求 |
| P1 用例规格 | 已整理 | 每个 SQL 测试有主归属。目标文档和变量通过[测试模型](schema.md)静态校验。新增需求单独标注 |
| P2 能力差异 | 进行中 | 在[差异矩阵](22-compatibility.md)逐例记录现状、实际自省、错误层次、方言和证据。补查编译器与非 SQL 来源，列明新增场景或排除理由 |
| P3 架构设计 | 进行中 | 用 P2 的失败样本证明模型、校验、授权、事务和方言的职责边界。写清单一路径、复用决策、替换范围及性能预算 |
| P4 可执行验收 | 进行中 | 从规格复用文档和变量，接入真实自省与隔离库，验证结果、负例、SQL 次数、回滚、竞态和性能。记录预期失败及原因 |
| P5 引擎重构 | 进行中 | 按读取、变更、订阅依次完成纵向切片。同步替换仓库调用方和文档，清理旧路径，每批以 P4 验收 |
| P6 独立通用 CMS | 进行中 | 关闭配置控制台，按[中英文端到端验收](21-cms.md)在真实浏览器、引擎和隔离库之间完成业务流程，覆盖第二套数据模型 |

P4–P6 按业务流程循环推进。先定义浏览器操作与数据断言，再补引擎、接入 CMS、用真实后端复测。失败时保留复现条件，修复后重跑当前场景和已通过的回归集。完成一个流程后继续下一个，分别记录引擎用例和 CMS 流程的结果。

## 接手步骤

1. 阅读仓库根目录 AGENTS.md 和 P0。先看 `git status --short`，区分已有差异。不要把目标示例直接写进生产使用手册。
2. 从[已跑用例和缺口](22-compatibility.md)及 [TestSpecification](../../spec_test.go) 开始。复用规格里的文档和变量。72 个主场景均已接入回归，其中 G01 须单独运行 `sh scripts/test-postgis.sh`，M06 已核对并发竞争、主键外唯一冲突和副作用回滚。J02–J05 已接入三库和商品规格编辑。Q05 已核对只读视图、跨 schema 冲突及补货清单订阅。R04 已接入多态关联和跨集合活动记录，核对分支授权、空目标和 SQL 预算。B01–B03 已接入数组过滤、整体写入和关联授权，媒体库支持标签。S01 已验证 PostgreSQL 全文检索、搜索列权限和 GIN 索引可用性。X01–X02 已接入参数化计算字段和单值关联投影，商品页可显示封面描述。H05 已核对分区约束、隐式时间列和授权豁免。C01、C03 已核对编辑元数据与状态动作的原子性。X03 已验证 PostgreSQL 表返回函数及行权限，G01 已验证 PostGIS 严格包含与空间索引。继续按下方业务验收推进，主场景覆盖不等于所有原例和 Directus 功能验收通过。不要通过改预期掩盖驱动类型差异。
3. 查看[工作台与当前限制](../cms.md)，运行 `GQL2SQL_CMS_E2E=1 sh scripts/test.sh`。按[后续业务验收顺序](21-cms.md#后续业务验收顺序)结合 [Directus 功能对照](23-directus.md) 按业务任务推进。每批同步验证直接 GraphQL 与浏览器调用。控制台只做配置。已补跨集合活动记录、邮箱找回、双因素认证、默认视图、限时分享、多级目录和商品封面引用保护与反向导航、分片续传、图片编辑、媒体标签、图片宽高和大小筛选、焦点裁剪、通用文件内容识别与分享、PNG/JPEG 预设、混合文件与整目录 ZIP 下载、多文件上传队列、按租户计量和事务限额、S3 原件存储。使用 `sh scripts/test-s3.sh` 核对真实对象字节、授权、事务失败和回收。已补双连接写入与回收竞争及 SQLite 进程异常退出复核。已补来源受限的网址导入、二进制分片、8 MiB 文件、替换时的摘要校验及原表单或队列重试时的创建回执。已补刷新后按会话恢复回执、并发替换时先锁定版本再解析分片。双进程已覆盖同账号上传限额、分片争用、取消及同版本替换，浏览器本地文件采用流式摘要与逐片编码。下一批推进服务端流式合并、原件按需读取和下载，验证大文件的内存与授权边界。
4. 每批更新差异矩阵和本页交接点。写明 Case 编号、命令、环境、通过和未验证部分，留下一个明确的下一步。不要重新编号已引用的 Case。

## 用例目录

| 主题 | 编号 | 目标 Case | 上游 SQL 函数 |
|---|---|---:|---:|
| [基础查询](02-query.md) | Q01–Q06 | 6 | 14 |
| [条件与运算符](03-filter.md) | F01–F05 | 5 | 10 |
| [排序](04-order.md) | O01–O02 | 2 | 3 |
| [分页与游标](05-pagination.md) | P01–P04 | 4 | 19 |
| [关联](06-relation.md) | R01–R04 | 4 | 31 |
| [递归](07-recursive.md) | T01–T02 | 2 | 3 |
| [聚合与分组](08-aggregate.md) | A01–A03 | 3 | 8 |
| [数据库函数与表达式](09-function.md) | X01–X03 | 3 | 18 |
| [JSON 与 JSONB](10-json.md) | J01–J05 | 5 | 12 |
| [数组](11-array.md) | B01–B03 | 3 | 9 |
| [全文搜索](12-search.md) | S01 | 1 | 1 |
| [地理空间](13-geo.md) | G01 | 1 | 2 |
| [表写入](14-mutation.md) | M01–M09 | 9 | 17 |
| [关联写入](15-nested-mutation.md) | N01–N04 | 4 | 11 |
| [订阅](16-subscription.md) | L01–L03 | 3 | 3 |
| [指令](17-directive.md) | D01–D02 | 2 | 8 |
| [变量与片段](18-variable.md) | V01–V02 | 2 | 5 |
| [权限与租户](19-permission.md) | H01–H06 | 6 | 25 |
| [自省](20-introspection.md) | I01–I04 | 4 | 2 |
| [CMS 元数据与动作](21-cms.md) | C01–C03 | 3 | 1 |
| 合计 | | 72 | 202 |

[逐条查阅上游原文和三库结果](../graphjin-cases.md) · [完整源码索引与复现](../graphjin-operations.md) · [P2 差异矩阵](22-compatibility.md)

## 统一数据与断言

下列夹具使用数据库物理名，GraphQL 文档使用[公开名称](01-naming.md)。每例独立重置。默认租户 A，有示例需要的权限，按完整主键升序读取。ID 输出字符串，价格为整数，统计按默认字符串输出。表格中的 NULL 为数据库空值。产品均上架销售，发布动作测试单独将商品 1 设为草稿。

| products.id | 租户 | name | price | category_id | doc | tags |
|---|---|---|---:|---|---|---|
| 1 | A | 茶 | 10 | 7 | `{"rank":2,"title":"春"}` | `["茶叶"]` |
| 2 | A | 咖啡 | 20 | 7 | `{"rank":1}` | `[]` |
| 3 | B | 茶 | 30 | NULL | NULL | `[]` |

- A 有分类 7 饮品和 8 冷饮，8 的父级为 7。仅商品 1 关联标签 9 热卖。订单 7 的两行依次关联商品 1、2，复合主键为 order_id 和 line。news 有记录 1，feed 有一项指向商品 1。视图 public_products 仅投影允许读取的商品。
- 案例中的局部变更优先于默认数据。没有特殊说明时，查询和每轮订阅遵循 P0 的单条数据 SQL 预算。所有写入都测试失败回滚，所有读取都用 B 重放验证隔离。未指定顺序的批量写入按主键比较结果集。
- 预期结果描述 GraphQL data 下的投影。正例与反例分别执行。源样例与本地夹具不同，保留链接中的原始配置、变量和断言作为独立测试。一个目标 Case 可能对应多个上游场景，通过本地示例不能自动判定所有上游断言通过。
- 规格里的“三库”表示目标范围。方言专属项只在满足条件的实例中公布。现状标签依据已有代码和文档，未经 P2 逐项验证。CMS 元数据已有实现，函数等新增字段仍需验证。

## P1 复核方法

本次用 GraphQL.js 16.15.0 对候选 SDL 执行自省，重建客户端模型，校验 72 份文档和变量。另核对 202 个函数唯一归属及双向链接。此检查不访问数据库。以下命令在仓库根目录执行，依赖安装在临时目录。

```sh
work=$(mktemp -d)
npm install --prefix "$work" --ignore-scripts graphql@16.15.0
NODE_PATH="$work/node_modules" node <<'JS'
const fs = require('node:fs'), g = require('graphql'), assert = require('node:assert/strict')
process.chdir('docs/spec')
const read = f => fs.readFileSync(f, 'utf8')
const block = text => text.split('```graphql\n')[1].split('\n```')[0]
const schema = g.buildClientSchema(g.introspectionFromSchema(g.buildSchema(block(read('schema.md')))))
const cases = new Map()
for (const file of fs.readdirSync('.').filter(f => /^\d\d-/.test(f))) {
  for (const section of read(file).split(/^## /m).slice(1)) {
    const id = section.match(/^([A-Z]\d{2}) /)?.[1]
    if (!id) continue
    assert(!cases.has(id), id)
    const doc = g.parse(block(section))
    assert.deepEqual(g.validate(schema, doc), [], id)
    const vars = JSON.parse(section.match(/变量 `([^`]+)`/)[1])
    assert(!g.getVariableValues(schema, doc.definitions[0].variableDefinitions, vars).errors, id)
    cases.set(id, { file, section })
  }
}
const seen = new Set()
for (const [, id, path, anchor, name, url] of read('../graphjin-cases.md').matchAll(/\| \[(\w+)\]\(spec\/([^#]+)#(\w+)\) · \[(\w+)\]\(([^)]+)\)/g)) {
  const entry = cases.get(id)
  assert(entry.file === path && anchor === id.toLowerCase(), id)
  assert(entry.section.includes('[' + name + '](' + url + ')') && !seen.has(name), name)
  seen.add(name)
}
const baseline = read('../../internal/graphjintest/baseline.tsv').split('\n').map(row => row.split('\t'))
assert.deepEqual(seen, new Set(baseline.filter(row => row[2] === 'sql').map(row => row[1])))
console.log(cases.size, seen.size)
JS
```
