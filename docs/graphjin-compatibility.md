# GraphJin 官方用例对照

GraphJin 的参考页面从测试生成，仓库里还有查询、写入、订阅、SQL 编译器和数据库集成测试。这里固定使用 `v3.28.38`（`555f86664021dddbe0a325486127c8ff4c97d71e`），在 gql2sql 上运行能找到的三库业务测试。通过一个版本的所有已知用例，也只能证明该版本的用例覆盖。[官方用例索引](https://deeporg.io/reference/test-backed-examples/) · [固定版本的测试说明](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/TESTS.md)

[查询、突变、订阅的逐例结果](graphjin-cases.md) · [隐式写法、自省设计和离线索引](graphjin-operations.md)

## 验收范围

清单记录了上游 `tests/` 下的 332 个 `Test*` 和 `Example*` 声明，其中包括测试入口 `TestMain`。本次选取 202 个涉及目标数据库的用例。其余 130 个保留在清单中，包括其他后端、跨数据源操作、SDK 配置和服务管理接口。每个方言独立统计。PostgreSQL 专用文件与 AdventureWorks 不进入另外两库的分母。通用文件里由上游按运行环境跳过的用例仍在分母中。

最新三库数字和未完成项见[项目契约验收](spec/22-compatibility.md#项目契约验收)。逐例索引按本轮三库报告更新，早期结果保留在 `tests/graphjin/baseline.tsv`。

原文通道保留上游查询、参数、Go 断言和预期输出。显式通道仅通过实际自省公布的字段、参数和输入类型改写请求，然后执行同一断言。例如，`query($id: ID!) { users(id: $id) { id } }` 返回至多一条记录的列表。上游断言要求单个对象时，数据一致也会报告形状差异。两种通道独立运行。对象与列表、数字与字符串、null、记录顺序和订阅的后续消息都影响结果。

项目语义按 [gql2sql 设计基线](spec/00-principles.md)验收。没有契约冲突时直接采用显式通道的原断言。已确认的差异逐项登记在 `tests/graphjin/contracts.tsv`，每项记录上游预期、项目预期、依据和验证位置。登记后只接受对应测试实际生成的证据。单条根结果必须是 `[记录]`，未命中必须是 `[]`。列表对照完整行数、值、类型和顺序，单值关联保持自省声明的类型。严禁同时接受对象与列表、包装实际结果或静默丢弃字段。

Webshop 使用 PostgreSQL 12（PostGIS 3.3）、MySQL 8.4.2 和启用 FTS5 的 SQLite，在三库分别用上游 SQL 建库，各写入用例在自己的数据库副本中运行。测试宿主将默认页长设为 20，启用 `NumericScalars`，让数字主键和精确数值以 JSON 数字返回。默认引擎沿用原有的字符串输出。原例显式设置的页长优先。宿主配置缺少对应实现时记录 `setup-gap`。用例只检查并收到错误时，保守记录为 `negative-only`，两种情况都不计通过。

AdventureWorks 使用固定版本的原版 DDL、通过摘要校验的公开样例数据和只读 PostgreSQL 15。恢复后有 121,317 行销售明细。22 个业务查询中，原文通过 1 个，显式写法通过全部 22 个。每个通过的操作只执行一条数据 SQL，覆盖单层到跨 schema 的多层联查。[22 个业务问题、查询复现及后续开发清单](adventureworks.md)

## 清单外专项

[外围来源](spec/22-compatibility.md#外围用例分组)保留 130 个声明，按数据库、宿主和集成能力记录缺口。编译器清单还包括 core 下的服务行为和局部表达式。[关联授权与已发布表](spec/22-compatibility.md#关联授权与已发布表)验证 SQLite 原始种子、继承规则、空关联、错误提示和自省范围。这些结果单独统计，不改变 SQL 集成的分母。

## 复现和定位

在仓库根目录运行。需要 Go、Docker、Python 3.10+、Git、curl 和 SQLite 命令行。脚本创建临时数据库并在退出时清理。默认报告目录为 `tests/.cache/graphjin`。

```sh
./scripts/test-graphjin.sh
python3 tests/graphjin/coverage.py tests/.cache/graphjin --require-all
```

第一条命令生成对照结果。第二条复用已有实测结果，只要任一数据库还有用例未通过项目契约验收，就返回非零退出码。也可直接运行 `./scripts/test-graphjin.sh --require-all`。

| 文件 | 内容 |
| --- | --- |
| `tests/graphjin/baseline.tsv` | 随仓保存的逐用例基线，列出范围与各数据库两种写法的结果 |
| `tests/.cache/graphjin/coverage.tsv` | 上游原文与显式通道的逐例结果，保留原断言 |
| `tests/.cache/graphjin/project.tsv` | 按数据库列出显式通道状态、项目状态及契约测试路径 |
| `tests/.cache/graphjin/differences.tsv` | 对显式或项目未通过项，按登记理由、数据库与两种状态分组。项目已通过表示差异有专项证据，项目未通过须继续排查。未登记的差异保留原状态，不自动豁免 |
| `tests/.cache/graphjin/contracts-*.json` | 每个数据库实际完成的项目契约检查。缺少对应证据记为未运行，路径错配会报错 |
| `tests/.cache/graphjin/groups.tsv` | 按[逐例索引](graphjin-cases.md)的查询、突变、订阅、读写组合、自省文件分组，逐库保留两个通道和每种状态的数量。仅排除不适用项，缺失和重复归属会报错 |
| `tests/.cache/graphjin/assertions-*.tsv`、`adventureworks.tsv` | 原始 Go 断言的结果、首条错误或跳过原因 |
| `tests/.cache/graphjin/equivalents-*.jsonl` | 显式通道通过时实际提交的 GraphQL 和变量 |
| `tests/.cache/graphjin/inventory.tsv` | 2,111 个静态文档位置、动态变量或需运行时构造的调用位置，包括编译器和其他后端 |
| `tests/.cache/graphjin/postgres.tsv`、`mysql.tsv`、`sqlite.tsv` | 单份完整 JSON 示例的补充回放，以及 3 份编译器语料在共享数据上的对照。使用统一配置，与原 Go 用例分开统计 |

各数据库的总分母按命名用例计数，重复文档、编译器内部中间结果和源码出现次数不会增加通过数。普通新增、事务新增、批量新增、按主键更新、带去重的分页以及比较 10 次快照的订阅都有上游断言。上游单对象定位、递归查询、JSON 路径与嵌套写入等原始差异单独保留。项目按列表基数、字段值、顺序与实际写入结果验收，剩余缺口见[项目契约验收](spec/22-compatibility.md#项目契约验收)。
