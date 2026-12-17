# 数据库元数据与类型

例如，SQLite 表里的 `id INTEGER PRIMARY KEY` 会公开为 GraphQL `ID`，同表的普通 `stock INTEGER` 会公开为 `String`，以保留 64 位整数的精度。可运行下面的测试核对读写结果。

```sh
go test -run "^TestSQLiteIntegerPrecision$" -v .
```

方言把物理元数据转换成同一套 Go 类型，schema 和查询执行使用这份描述。接入已有数据库时先确认连接选中的库或 schema，以及运行账号能看到哪些表和约束。

| 接口 | 返回信息 | 引擎用途 |
|---|---|---|
| `catalog.Dialect` | 列名、标准化类型、是否必填、有默认值、主键、生成列，以及标识符引用和绑定参数语法 | 构建资源、输入类型、生成 SQL |
| `catalog.NestedSQL` | 行和集合的 JSON 编码、顺序聚合 | 自定义方言通过此接口支持同库嵌套投影；可用 `catalog.JSONDates` 适配驱动时间转换 |
| `catalog.Tables` | 当前命名空间中的普通表 | 自动发现入口 |
| `catalog.Relations` | 单列外键的来源列、目标表和目标列 | 生成对象关联 |
| `catalog.CompositeRelations` | 按约束组织、依次对应的本地列与目标列 | PostgreSQL 开启复合表读取后生成正向与反向字段 |
| `catalog.UniqueKeys` | 按物理表分组的无条件唯一索引列 | 推断多对多、校验关联替换、发现冲突回读键 |

自定义方言实现 `UniqueKeys(context.Context, *sql.DB, []string) (catalog.KeySets, error)`。原先接收单个表名的实现需要改签名，否则不会被识别。结果以请求中的物理表名为键，每个索引按键列顺序排列。排除部分索引和附加列，PostgreSQL 排除表达式索引，SQLite 和 MySQL 在表达式位置保留空列名，避免把索引中的普通列误当成独立唯一键。

三种内置方言用一个 JSON 参数传入表名。实时构建仅收集关联表和可用冲突回读的候选表，去重后一次读取。目录快照采集和控制台分别按自己的表清单批量读取。空清单和快照恢复均不查询唯一索引。

默认以 GraphQL ID 公开单列主键。普通列按方言读出的类型映射：

| GraphQL | 常见数据库类型 |
|---|---|
| Int | int2、int4、int、smallint、tinyint、mediumint |
| Float | real、float、float4、float8、double、double precision |
| Boolean | bool、boolean |
| String | 字符串、日期与时间、UUID、bigint、int8、numeric、decimal、PostgreSQL money |

大整数和定点数使用字符串可保留数据库返回的精度。JSON 与 JSONB 使用 JSON 标量，二进制、数组和未识别的类型默认跳过。主键各列均须有支持的标量类型。复合主键的集合读取见[发现配置](discovery.md)。单列类型的特殊处理见各方言页面。

[接口定义](../catalog/catalog.go) · [多对多判断](many.md) · [返回模块目录](../README.md)
