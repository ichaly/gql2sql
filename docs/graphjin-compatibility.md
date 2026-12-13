# GraphJin 官方用例对照

GraphJin 的参考页面从测试生成，仓库里还有查询、写入、订阅、SQL 编译器和数据库集成测试。这里固定使用 `v3.28.38`（`555f86664021dddbe0a325486127c8ff4c97d71e`），在 gql2sql 上运行能找到的三库业务测试。通过一个版本的所有已知用例，也只能证明该版本的用例覆盖。[官方用例索引](https://deeporg.io/reference/test-backed-examples/) · [固定版本的测试说明](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/TESTS.md)

[查询、突变、订阅的逐例结果](graphjin-cases.md) · [隐式写法、自省设计和离线索引](graphjin-operations.md)

## 验收范围

清单记录了上游 `tests/` 下的 332 个 `Test*` 和 `Example*` 声明，其中包括测试入口 `TestMain`。本次选取 202 个涉及目标数据库的用例。其余 130 个保留在清单中，包括其他后端、跨数据源操作、SDK 配置和服务管理接口。每个方言独立统计。PostgreSQL 专用文件与 AdventureWorks 不进入另外两库的分母。通用文件里由上游按运行环境跳过的用例仍在分母中。

| 数据库 | 原文通过 | 显式等价写法通过 |
| --- | ---: | ---: |
| PostgreSQL | 37/202（18.3%） | 62/202（30.7%） |
| MySQL | 17/162（10.5%） | 37/162（22.8%） |
| SQLite | 17/162（10.5%） | 35/162（21.6%） |

原文通道保留上游查询、参数、Go 断言和预期输出。显式通道仅通过实际自省公布的字段、参数和输入类型改写请求，然后执行同一断言。例如，上游 `users(id: $id)` 的对象查询可以写成 `query($id: ID!) { users: users_by_id(id: $id) { id } }`。两种通道独立运行。对象与列表、数字与字符串、null、记录顺序和订阅的后续消息都影响结果。

Webshop 使用 PostgreSQL 12（PostGIS 3.3）、MySQL 8.4.2 和启用 FTS5 的 SQLite，在三库分别用上游 SQL 建库，各写入用例在自己的数据库副本中运行。测试宿主将默认页长设为 20，启用 `NumericScalars`，让数字主键和精确数值以 JSON 数字返回。默认引擎沿用原有的字符串输出。原例显式设置的页长优先。宿主配置缺少对应实现时记录 `setup-gap`。用例只检查并收到错误时，保守记录为 `negative-only`，两种情况都不计通过。

AdventureWorks 使用固定版本的原版 DDL、通过摘要校验的公开样例数据和只读 PostgreSQL 15。恢复后有 121,317 行销售明细。22 个业务查询中，原文通过 16 个，显式写法通过全部 22 个。每个通过的操作只执行一条数据 SQL，覆盖单层到跨 schema 的多层联查。[22 个业务问题、查询复现及后续开发清单](adventureworks.md)

## 复现和定位

在仓库根目录运行。需要 Go、Docker、Python 3.10+、Git、curl 和 SQLite 命令行。脚本创建临时数据库并在退出时清理。默认报告目录为 `out/graphjin`。

```sh
./scripts/test-graphjin.sh
python3 internal/graphjintest/coverage.py out/graphjin --require-all
```

第一条命令生成对照结果。第二条复用已有实测结果，只要任一数据库还有用例未通过显式通道，就返回非零退出码。也可直接运行 `./scripts/test-graphjin.sh --require-all`。

| 文件 | 内容 |
| --- | --- |
| `internal/graphjintest/baseline.tsv` | 随仓保存的逐用例基线，列出范围与各数据库两种写法的结果 |
| `out/graphjin/coverage.tsv` | 本次重新生成的逐用例结果 |
| `out/graphjin/assertions-*.tsv`、`adventureworks.tsv` | 原始 Go 断言的结果、首条错误或跳过原因 |
| `out/graphjin/equivalents-*.jsonl` | 显式通道通过时实际提交的 GraphQL 和变量 |
| `out/graphjin/inventory.tsv` | 2,111 个静态文档位置、动态变量或需运行时构造的调用位置，包括编译器和其他后端 |
| `out/graphjin/postgres.tsv`、`mysql.tsv`、`sqlite.tsv` | 单份完整 JSON 示例的补充回放，以及 3 份编译器语料在共享数据上的对照。使用统一配置，与原 Go 用例分开统计 |

各数据库的总分母按命名用例计数，重复文档、编译器内部中间结果和源码出现次数不会增加通过数。普通新增、事务新增、批量新增、按主键更新、带去重的分页以及比较 10 次快照的订阅都有上游断言。Webshop 默认配置下仍有复合键查询未通过，递归查询、JSON 路径、嵌套关联写入和游标订阅也有待补齐。
