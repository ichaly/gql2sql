# 数据库元数据与类型

例如，SQLite 表里的 `id INTEGER PRIMARY KEY` 会公开为 GraphQL `ID`，同表的普通 `stock INTEGER` 会公开为 `String`，以保留 64 位整数的精度。可运行下面的测试核对读写结果。

```sh
go test -run "^TestSQLiteIntegerPrecision$" -v .
```

方言把物理元数据转换成同一套 Go 类型，schema 和查询执行使用这份描述。接入已有数据库时先确认连接选中的库或 schema，以及运行账号能看到哪些表和约束。

| 接口 | 返回信息 | 引擎用途 |
|---|---|---|
| `catalog.Dialect` | 列名、标准化类型、是否必填、有默认值、主键、生成列，以及标识符引用和绑定参数语法 | 构建资源、输入类型、生成 SQL |
| `catalog.NestedSQL` | 行和集合的 JSON 编码、顺序聚合 | 自定义方言通过此接口支持同库嵌套投影；可用 `catalog.JSONDates` 适配驱动时间转换。`DateProbe` 返回一组常量表达式，`DecodeDate` 按相同顺序读取探测值 |
| `catalog.Tables` | 当前命名空间中的普通表 | 自动发现入口 |
| `catalog.Relations` | 按来源表、约束和列位置组织的单列与复合外键 | 生成正向与反向关联，推导多对多 |
| `catalog.UniqueKeys` | 按物理表分组的无条件唯一索引列 | 推断多对多、校验关联替换、发现冲突回读键 |

## 接入自定义方言

列、外键和唯一索引都按物理表名集合读取。原来逐表读取的 Go 方言需要更新方法签名。宿主只使用内置方言调用 `gql2sql.New` 时无需改配置。

```go
Columns(context.Context, *sql.DB, []string) (catalog.ColumnSets, error)
Relations(context.Context, *sql.DB, []string) (catalog.RelationSets, error)
UniqueKeys(context.Context, *sql.DB, []string) (catalog.KeySets, error)
```

- `Columns` 是必需方法，按物理列顺序返回。只取单表可以用 `catalog.TableColumns(ctx, db, d, name)`。
- 依赖外键时实现 `Relations`。每张表的 `Single` 对应单列外键，`Composite` 每组对应一条复合约束，组内保留键列顺序。同名或同编号的约束不能跨表拼接。
- 需要唯一键推断或校验时实现 `UniqueKeys`。排除部分索引和附加列，保留索引标识和列顺序。PostgreSQL 排除表达式索引，SQLite 和 MySQL 在表达式位置保留空列名，避免把普通列误当成独立唯一键。
- 三种内置方言分别为每类元数据绑定一个 JSON 表名参数。空清单和快照恢复均不访问数据库。控制台只按选中的字段读取当前页，触发器迁移只读取跟踪的资源。快照序列化格式仍为 2。

## 列类型

默认以 GraphQL ID 公开单列主键。普通列按方言读出的类型映射：

| GraphQL | 常见数据库类型 |
|---|---|
| Int | int2、int4、int、smallint、tinyint、mediumint |
| Float | real、float、float4、float8、double、double precision |
| Boolean | bool、boolean |
| String | 字符串、日期与时间、UUID、bigint、int8、numeric、decimal、PostgreSQL money |

大整数和定点数使用字符串可保留数据库返回的精度。JSON 与 JSONB 使用 JSON 标量，二进制、数组和未识别的类型默认跳过。主键各列均须有支持的标量类型。复合主键的集合读取见[发现配置](discovery.md)。单列类型的特殊处理见各方言页面。

[接口定义](../catalog/catalog.go) · [多对多判断](many.md) · [返回模块目录](../README.md)
