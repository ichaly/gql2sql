# 搜索

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## 跨字段搜索

[通用配置](../operations.md#跨字段搜索)由宿主登记可搜索的物理列和类型化 JSON 成员，不能同时指定全文索引。按列类型生成参数化匹配条件，搜索列和搜索词参与游标范围。空白搜索失败，输入不能转换到任何候选列时返回空列表。每个候选列的匹配条件与该列行权限取交集，各分支取并集，再叠加显式请求的权限。仅隐式候选列允许通过 [ErrFieldDenied](../policy.md#搜索字段权限) 排除。计数、列表、订阅和按条件动作共用编译器。普通索引并不保证能加速任意位置的字面子串搜索。

[独立测试](../../search_test.go)覆盖跨租户、参数绑定、通配符、正负整数、前导零、类型越界、游标与订阅。另见[数值转换](../../catalog/quicksearch/kind_test.go)和[访问规则端到端用例](21-cms.md#跨字段搜索)。此项用于验证 Directus 搜索语义，不改变 GraphJin S01 的全文分词规则。

[分组搜索游标](../../search_test.go)同时绑定统计和列表的可见范围。它们可以有不同的行策略。任一策略发生变化后，沿用旧游标会在发出数据 SQL 前报错。升级时正在使用跨字段搜索游标的客户端应从第一页重新读取。

## S01 全文匹配 {#s01}

[关联全文搜索](../gateway.md#关联全文搜索)支持单值和集合。网关复用目标搜索参数和现有批量关联查询。三库逐项对照见[验收记录](22-compatibility.md#跨服务全文搜索)。

追加用例将商品 2 的描述更新为 `tea tea tea`。按 `searchRank: desc` 搜索 tea，逐页依次得到 2、1。每页一条 SQL，分数对照独立 ts_rank 查询。无搜索词、拒绝搜索列及分组聚合均须在发出 SQL 前失败。

同一规格另建存储生成列 `tsv` 与 GIN 索引，检查执行计划选中该索引且查询不再生成向量。验证拒绝搜索权限、排除列和直接读取向量，结果受租户范围限制。

PostgreSQL · [规格回归](../../spec_test.go)覆盖英文词形归并与向量列。三库的多列搜索另见[独立回归](../../search_test.go)。

```graphql
query Search($q: String!) { products(search: $q) { id } }
```

- 变量 `{"q":"tea"}`
- 预期结果　测试文档仅 1 和跨租户 3 含 tea，只返回 1。
- 执行检查　使用指定文本列的 GIN 表达式索引和 english 配置，验证生成 SQL 的 EXPLAIN 计划。参数化检索，拒绝空输入，禁止命中不可搜索列。
- 原文与断言　[Example_queryBySearch](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/query_test.go#L635)

### 多列检索与相关度游标

`TestMultiColumnSearch` 在 SQLite FTS5、PostgreSQL 和 MySQL 上分别验证同一 GraphQL 文档。测试集含跨列、倒序、非相邻、NULL、同序短语和其他租户。按相关度和主键逐行翻页，分数及编号与各库独立 SQL 对照，最后一页之后为空。拒绝任一来源列时，普通查询及相关度查询均不执行数据 SQL。两根字段共一条 SQL，结合带参数的条件投影、列表排序和不同搜索词核对参数顺序。修改描述后，订阅从一条匹配更新为空列表。

PostgreSQL 和 SQLite 的 `green tea` 分别命中同租户 4 行，MySQL 使用连续同序短语，只命中 2 行。SQLite 将取反的 rank 明确转为 REAL，避免与文本游标值比较时重复返回首行。MySQL 在 WHERE 保留 MATCH，直接筛选投影后的分数会导致扫描。回归使用引擎实际生成的 SQL 核对 SQLite 虚拟表和 MySQL fulltext 访问计划。运行 `sh scripts/test.sh` 会启用 FTS5 并使用临时 PostgreSQL 和 MySQL。

### 列级全文高亮

固定版本 [GraphJin 字段解析](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/qcode/fn.go#L56-L66) 从 `search_headline_` 后缀解析列，并要求已有搜索参数。项目按公开命名规则生成[可自省字段](../operations.md#全文高亮)，仅开放索引登记的文本来源。引擎不会推断存量向量里的原始列。

| 方言 | 固定版本生成方式 | 本项目验证 |
| --- | --- | --- |
| [PostgreSQL](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/dialect/postgres.go#L319) | ts_headline，按版本选择查询函数 | 复用匹配时的分词配置和 plainto_tsquery，保留来源列的 NULL |
| [SQLite](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/dialect/sqlite.go#L355) | highlight，列序号为 0 | 在 FTS5 命中表内按实际索引列序号取值，同时验证第 0 和第 1 列 |
| [MySQL](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/core/internal/dialect/mysql.go#L488) | 固定空字符串 | 省略字段，自省和文档校验均反映此差异 |

[独立用例](../../search_test.go)检查多列、别名、相关度同时选择、未选择时的 SQL、分组拒绝和来源列权限。[工作台](21-cms.md#端到端验收)从扩展元数据读取可用字段。[显式转换测试](../../tests/graphjin/replay_test.go) 以两个父级下的笔记为例，将 `search_headline_title` 和带别名的 `search_headline_body_text` 按实际自省改写，核对两个索引列、变量和嵌套结果。运行 `cd tests/graphjin && go test -race -tags sqlite_fts5 -run TestExplicitSearchHeadline .`。这组对照独立于 202 个上游 SQL 用例。

### 其他方言的独立 SQL 对照

2026-12-15，使用 GraphJin v3.28.38 原始建表与种子数据复核 `Example_queryBySearch`。以下仅为数据库行为，未计入引擎通过数。

| 数据源 | 在商品名与描述中检索 Product 3 | 命中 |
| --- | --- | --- |
| SQLite FTS5，products_fts | `MATCH '"Product" AND "3"'` 或 `MATCH '"Product 3"'` | 均只有编号 3 |
| MySQL 8.4.2，FULLTEXT(name, description) | `AGAINST('Product 3' IN NATURAL LANGUAGE MODE)` | 全部 100 行 |
| 同一 MySQL 索引 | `AGAINST('+Product +3' IN BOOLEAN MODE)` | 0 行 |
| 同一 MySQL 索引 | `AGAINST('"Product 3"' IN BOOLEAN MODE)` | 只有编号 3 |

本次 MySQL 实例的 `innodb_ft_min_token_size` 为 3。短语匹配要求相邻且顺序一致，与现有全部搜索词语义有差异。上游固定版本的 core/internal/dialect/mysql.go 中 RenderTsQuery 明确使用短语，已按这一语义接入并写入自省说明。两库索引都覆盖两列，需检查全部来源列的读取与筛选权限。匿名占位符按 SQL 出现顺序绑定，不能直接重复拼接 PostgreSQL 的查询参数。
