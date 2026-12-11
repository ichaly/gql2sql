# AdventureWorks 的 22 个业务查询

在 PostgreSQL 15、五个业务 schema 和 121,317 行销售明细上，**上游原文通过 16/22，显式写法通过 22/22**。每个通过的操作都执行原来的 Go 断言，并由计数 Runner 验证只发出一条业务数据 SQL。建 schema、自省和上游用于核对结果的 SQL 单独执行。

22 个可直接复制的命名操作已随仓保存，四个有变量的操作在下文附有示例值。[查看完整 GraphQL 查询文件](../internal/graphjintest/testdata/adventureworks/queries.graphql)

固定版本为 GraphJin v3.28.38。测试文件里有 24 个 `TestAdventureWorks*` 函数，其中 2 个检查建库与发现，另外 22 个执行业务查询。上游 Markdown 还列出了按地区统计热销商品的 `TopProductsByTerritory`，此版本的 Go 测试文件中没有该函数。[上游 Go 测试](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go) · [上游清单](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests-large/ADVENTUREWORKS_TESTS.md)

## 业务问题与验收

表中的用例名可直接传给 `--case`，点击可看上游的 GraphQL 原文、SQL 对照和断言。“原文”列给出直接运行的结果，六项差异已在显式写法中通过。

| 用例 | 业务问题 | 原断言核对什么 | 原文 |
| --- | --- | --- | --- |
| **订单与明细**<br>[OrderWithDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L69) | 订单 43659 包含哪些商品、数量和单价？ | 订单号为 43659，明细恰好 12 行。 | 通过 |
| **高价商品的分类层级**<br>[ProductCategoryHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L111) | 在标价超过 3,000 的商品中，按价格降序、名称升序取第一件。 | Road-150 Red, 44，标价 3578.27，子类 Road Bikes，大类 Bikes。 | 改用排序列表 |
| **订单的客户、销售员和区域**<br>[SalesOrderFanOut](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L166) | 小计最高的销售订单由谁购买、谁负责、归属哪个区域？ | 订单号、客户 ID、销售员 ID、区域名称与 SQL 一致。 | 通过 |
| **库存最多的货位**<br>[ProductInventory](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L227) | 哪件商品在哪个地点和货架的库存量最高？ | 核对商品、地点、数量和货架。 | 通过 |
| **最高工序成本**<br>[WorkOrderRouting](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L280) | 在实际成本大于零的工序中，哪道工序成本最高，对应哪个工单产品和地点？ | 核对实际成本、地点及工单关联的产品。 | 通过 |
| **采购订单全链路**<br>[PurchaseOrderChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L339) | 小计最高的采购单来自哪个供应商，如何运输，有多少明细？ | 核对采购单号、小计、供应商、运输方式和明细行数。 | 通过 |
| **订单明细的组合外键**<br>[CompositeFKJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L405) | 取订单 43664 按产品编号排序的前三行，对应哪项产品促销？ | 每行的产品 ID 和优惠 ID 必须同时命中同一条促销记录。 | 通过 |
| **从销售区域追到商品**<br>[DeepCrossSchemaJoin](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L468) | Northwest 区域编号最小的订单中，按产品编号取第一条明细，对应哪个商品？ | 从区域经过订单、明细、优惠产品到生产 schema，核对订单号、产品 ID 和名称。 | 通过 |
| **员工当前部门与班次**<br>[EmployeeDepartment](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L537) | 员工 1 当前在哪个部门、哪个班次工作？ | 部门历史筛选结束日期为空，核对员工、部门和班次。 | 通过 |
| **地址的行政层级**<br>[AddressHierarchy](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L591) | 编号最小的地址位于哪个城市、州省、国家或地区？ | 逐层核对城市、州省和国家或地区名称。 | 通过 |
| **销售明细单价前五**<br>[LargeDatasetFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L639) | 在全部销售明细中按单价降序，再按订单号、产品号升序取前五。 | 逐行核对订单、产品、数量、单价及顺序。 | 改用排序列表 |
| **年内销售额冠军**<br>[TopSalesperson](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L697) | 年内累计销售额最高的销售员是谁，负责哪个区域？ | 核对姓名、区域和累计销售额。查询也返回配额、奖金和提成率。 | 通过 |
| **门店客户负责人**<br>[StoreAccountManagement](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L756) | 按名称排序的第一家门店由谁负责，属于哪个销售区域？ | 核对门店、负责人的名及区域。销售员关联的人员在原例中是列表。 | 通过 |
| **商品资料与库存位置**<br>[FullProductSpec](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L812) | 按商品名称读取型号、子类、大类及库存最多的地点。 | SQL 先选有完整分类且有库存的商品，核对分类路径、最高库存量和地点。 | 补变量声明 |
| **商品当前成本与标价**<br>[ProductMarginAnalysis](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L890) | 先找当前标价与标准成本差额最大的商品，再按名称查询它的两条有效历史。 | SQL 负责挑选商品，GraphQL 核对当前成本和标价。该用例没有在 GraphQL 内计算利润排行。 | 补变量声明 |
| **供应商采购条件**<br>[VendorSupplyChain](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L948) | 标准采购价最高的是哪个供应商的哪件商品，平均交期多长？ | 核对供应商名、商品名、标准价和交期。查询还取信用等级与产品编号。 | 通过 |
| **员工最新薪酬与部门**<br>[ExecutiveCompensation](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1004) | 编号最小的员工叫什么，最近一次薪资是多少，目前在哪个部门？ | 分别按薪资生效日降序、部门结束日为空取数，核对姓名、薪资和部门。 | 通过 |
| **人员联系方式**<br>[CustomerContactDetails](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1079) | 编号最小的人员有哪些邮箱、电话、号码类型及地址？ | 核对姓名、首个邮箱、电话、号码类型、城市和州省。 | 通过 |
| **高额信用卡订单**<br>[CreditCardAnalysis](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1165) | 有信用卡记录的小计最高的三笔订单，分别用的哪类卡？ | 逐行对照订单号、小计、卡类型及顺序。 | 通过 |
| **订单销售原因归因**<br>[SalesReasonAttribution](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1225) | 找出销售原因条目最多的订单，按原因 ID 读取原因名称和类型。 | 核对条数、订单号，以及每行原因名和类型非空。 | 补变量声明 |
| **物料清单一级组件**<br>[BillOfMaterials](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1293) | 按装配件 ID 查询尚有效、层级为 1 的组件用量与计量单位。 | 组件条数与 SQL 一致，每行层级为 1、用量为正、单位有名称。 | 补变量声明 |
| **客户的地理分布**<br>[CustomerGeography](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/adventureworks_test.go#L1355) | 按客户号取前三位关联自然人的客户，分别住在哪个城市、州省和国家或地区？ | 逐行核对姓名及完整地址层级。 | 通过 |

## 在家继续运行

使用 Go 1.27.4 或更高兼容版本、C 编译器、Docker、Git、curl 和 Python 3.10+。在仓库根目录执行下列命令。首次运行会下载固定版本的源码和经过 SHA-256 校验的数据备份，建临时 PostgreSQL，恢复原版约束，并在退出时清理数据库。

```sh
git pull --ff-only
./scripts/test-graphjin.sh --adventureworks --require-all
```

验收输出应为 `original: 16/22` 和 `explicit: 22/22`。`--require-all` 检查显式通道，任一业务断言或单条 SQL 检查失败都会返回非零。单条复现例如

```sh
./scripts/test-graphjin.sh --adventureworks --case CompositeFKJoin --require-all
```

默认产物在 `out/graphjin/`。单例运行写在 `out/graphjin/cases/<用例名>/`，可以与全量报告并存。

| 产物 | 如何使用 |
| --- | --- |
| `adventureworks.graphql` | 包含本次通过的所有显式查询，每个操作按上表英文名命名。可在连接同一数据集、同一配置的 GraphiQL 中选择执行。 |
| `adventureworks-variables.json` | 按操作名查找变量，把该操作对应的 JSON 对象粘贴到 GraphiQL 的 Variables 区。 |
| `adventureworks.tsv` | 两条通道每个用例各一行，记录结果、错误和根表 schema。 |
| `equivalents-adventureworks.jsonl` | 显式通道实际执行的请求正文及变量，保留上游响应别名。 |

### 六条原文差异

`ProductCategoryHierarchy` 和 `LargeDatasetFilter` 的原文把多个排序字段放在一个输入对象里。gql2sql 用列表表达优先级。例如，后者写成 `order_by: [{unitprice: desc}, {salesorderid: asc}, {productid: asc}]`，保持三层排序和原来的前五名。

另四条查询在操作内使用变量，原文省略了变量声明。下列声明来自实时自省，变量值来自本次固定数据集。

| 用例 | 查询声明 | Variables |
| --- | --- | --- |
| FullProductSpec | `query FullProductSpec($name: String)` | `{"name":"Touring Rear Wheel"}` |
| ProductMarginAnalysis | `query ProductMarginAnalysis($name: String)` | `{"name":"Mountain-200 Silver, 38"}` |
| SalesReasonAttribution | `query SalesReasonAttribution($id: Int)` | `{"id":51214}` |
| BillOfMaterials | `query BillOfMaterials($aid: Int)` | `{"aid":775}` |

### 宿主配置与数据来源

宿主用 `postgres.WithSchemas` 明确选择 `sales`、`production`、`person`、`purchasing` 和 `humanresources`。打开 `CompositeReads`、`TableRelationNames` 和 `NumericScalars`。表名解析到固定 schema，复合外键正向和反向联查都使用整组列。数据库中两条由共享业务实体 ID 表达的关系通过宿主配置声明：

- `person.businessentityid → salesperson.businessentityid`。销售员上的反向 `person` 字段返回人员列表，与原例的 JSON 形状一致。
- `businessentityaddress.businessentityid → person.businessentityid`。自然人上的反向字段返回其地址关联，再沿物理外键读取地址。

关系名、列表或对象类型、筛选和排序输入均可通过自省查看。样例使用只读连接与测试策略。上游发布了建表脚本，数据取自固定提交的公开备份，恢复完成后重建上游约束。[宿主配置](../internal/graphjintest/candidate_test.go) · [数据恢复脚本](../internal/graphjintest/adventureworks.py) · [公开备份](https://github.com/timchapman/postgresql-adventureworks/blob/c7569d92771d1f33c764938f50207bb14e3c30ed/AdventureWorksPG.gz)

## 后续开发顺序

AdventureWorks 的 22 个业务读查询已通过显式验收。整个 GraphJin 三库矩阵还包括独立的 Webshop 查询、写入与订阅。下面各项都对应已有上游用例，可逐项交付。

| 优先级 | 可从哪里开始 | 完成条件 |
| --- | --- | --- |
| 1 · 复合键读能力扩展到三库 | Webshop 的 `TestCompositePKOrderBy`、`TestCompositePKFilterWhere`、`TestCompositeFKJoinOrderItemToVariant`、`TestCompositeFKReverseJoin`。先在该宿主开启复合表发现，再给 MySQL、SQLite 接入有序外键列组。 | 三库分别跑原断言，重复第一列或第二列的记录仍只关联正确的行，正向、反向和嵌套筛选均受策略限制。 |
| 2 · 完整复合主键定位 | `TestCompositePKLookup`。为复合主键生成带必填分量的输入对象和单对象查询入口。 | 自省显示每个键的类型及必填性，缺任一分量先报错，通过显式写法命中唯一变体。 |
| 3 · 管理后台的关联写入 | `Example_insertIntoRecursiveRelationshipAndConnectTable1`、`Example_updateTableAndRelatedTable`。先实现普通父子表的嵌套写入，再处理自关联。 | 输入形状可自省，通用写入检查父子双方权限，子项失败整笔回滚，并用三库原断言核对返回值。 |
| 4 · 权限、查询和订阅专题 | 用 `Example_queryWithSourceAccessGrants` 对接宿主权限；用 `Example_queryJSONPathOperations`、`Example_queryWithRecursiveRelationship1`、`Example_subscriptionWithCursor` 分别核对 JSON 路径、递归和游标订阅。 | 每项能力有显式契约和正反向断言。订阅要实际收到后续事件并核对顺序，权限测试要核对受限身份可见的数据。 |

随仓的逐项基线保留了失败、宿主配置缺失和上游跳过等状态。回归三库运行 `./scripts/test-graphjin.sh`，查看 `out/graphjin/assertions-<方言>.tsv` 定位错误；用 `python3 internal/graphjintest/coverage.py out/graphjin --require-all` 检查整个矩阵的显式通过率。[三库结果与统计口径](graphjin-compatibility.md) · [逐项基线](../internal/graphjintest/baseline.tsv)
