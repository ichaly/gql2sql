# GraphJin 操作与自省设计

[202 个 SQL 用例及三库结果](graphjin-cases.md) · [基线与执行方法](graphjin-compatibility.md) · [当前引擎写法](operations.md)

[下一版设计基线](spec/00-principles.md)统一使用表名和列表返回值，无旧接口兼容要求。本页保留旧引擎与上游原文的对照，供诊断使用。新文档按[目标用例](spec/README.md)编写。

## 本次盘点

固定使用仓库基线对应的 GraphJin v3.28.38。沿用 `readInventory` 扫描 Go 测试、GraphQL 文件和 corpus。一个位置只计一次，同一文档在不同测试里出现会重复计数。包含负例、局部表达式、配置和其他后端。**位置数不能用作功能通过率**。

| 源码位置 | 全部 | 直接落在 SQL 验收函数内 |
|---|---:|---:|
| 查询，含匿名简写 | 1,427 | 179 |
| 突变 | 386 | 43 |
| 订阅 | 42 | 3 |
| 独立片段 | 9 | 0 |
| 解析失败或仅有局部表达式 | 174 | 24 |
| 动态调用 | 75 | 11 |
| 合计 | 2,111 | 260 |

另有 77 个测试声明未直接提取到文档，其中 SQL 范围占 10 个。5 个分析模式测试调用 `runUsersQuery`，4 个只读测试通过辅助函数验证查询和写入，1 个测试检查生成的自省文件。索引为这些函数单列记录。辅助函数里的文档可切换到全部来源查看。扫描未展开所有运行时拼接，也未遍历任意语言的 SDK 示例。

### 哪些报错无法靠自省解决

对 SQL 范围内的 249 份非空文本用 GraphQL.js 16.15.0 复查。225 份可解析，另 24 份含格式化模板、过滤条件片段或非标准语法。只检查变量是否声明和使用、输入字段和参数是否重名、匿名操作是否独占文档，已有 **88 份** 报错。87 份引用未声明变量，2 份重复输入字段，其中 1 份重叠。剩余文档仍需匹配真实 schema 校验。

- [按 ID 查询](graphjin-cases.md#查询)的原文 `products(id: $id)` 没有声明变量。仅传变量 JSON 无法通过编辑器校验。另一个问题是同名字段必须有固定的返回类型，集合加 id 仍是列表。用别名保留响应键。
- `Example_queryWithWhereGreaterThanOrLesserThan` 在同一个对象里写了两次 price。保留两个分支应写成 `or: [{price: {gt: 20}}, {price: {lt: 22}}]`。转换应在 AST 上进行，先转成字典会丢条件。
- `TestSubscription` 同时重复 id、漏声明变量、使用 `@object`。前两项可改成声明变量及 or 列表。若过滤能命中多行，需要先定义单对象选择顺序、空结果和多匹配语义。只声明指令不能改变返回类型。

参见 GraphQL 规范的[类型系统](https://github.com/graphql/graphql-spec/blob/main/spec/Section%203%20--%20Type%20System.md)与[文档校验](https://github.com/graphql/graphql-spec/blob/main/spec/Section%205%20--%20Validation.md)。

当前引擎的显式等价写法见[旧版基线](graphjin-compatibility.md)。下一版统一在表字段传入 id，参考 [Q01](spec/02-query.md#q01)、[M03](spec/14-mutation.md#m03) 和 [L01](spec/16-subscription.md#l01)。

## 生成离线索引

在仓库根目录执行。只读取固定版本的干净工作树和已有 baseline.tsv，无需数据库。页面默认显示 SQL 范围，可切换全部来源并搜索 `upsert:`、`@object`、函数名或文件名。结果按函数展示，不对单个片段分配通过率。

```sh
work=$(mktemp -d)
GIT_LFS_SKIP_SMUDGE=1 git clone --depth=1 --branch v3.28.38 https://github.com/dosco/deeporg.git "$work/upstream"
(
  cd internal/graphjintest
  GOWORK=off GRAPHJIN_UPSTREAM="$work/upstream" GRAPHJIN_CATALOG=../../out/graphjin \
    go test -count=1 -run '^TestOperationCatalog' .
)
```

打开 `out/graphjin/operations.html`。同目录的 `operations.jsonl` 每行包含位置、函数、范围、文档、缺失原因、操作种类及基线结果。结果依次为 PostgreSQL、MySQL、SQLite 的原文和显式状态。原文仅供本地分析，包含负例和写入，避免对业务库批量执行。

以下可选检查在临时目录安装 GraphQL.js，诊断写入 JSONL，汇总打印到标准错误。工具用于盘点，有诊断也会正常退出。

```sh
npm install --prefix "$work" --ignore-scripts graphql@16.15.0
NODE_PATH="$work/node_modules" node internal/graphjintest/validate.cjs \
  out/graphjin/operations.jsonl > out/graphjin/validation.jsonl
```

传入第二个参数指定标准自省响应文件，可启用完整规则。请先按测试环境筛选 JSONL，同一份 Webshop schema 无法校验 AdventureWorks 或其他角色的文档。校验只读取 Scope 为 sql 的记录，不执行请求。
