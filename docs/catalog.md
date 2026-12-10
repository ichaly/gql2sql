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
| `catalog.UniqueKeys` | 无条件唯一索引的完整列集合 | 判断中间表的一对关联列是否唯一 |

公开主键使用 GraphQL ID。普通列按方言读出的类型映射：

| GraphQL | 常见数据库类型 |
|---|---|
| Int | int2、int4、int、smallint、tinyint、mediumint |
| Float | real、float、float4、float8、double、double precision |
| Boolean | bool、boolean |
| String | 字符串、日期与时间、UUID、bigint、int8、numeric、decimal |

大整数和定点数使用字符串可保留数据库返回的精度。JSON、二进制、数组和未识别的自定义类型不会自动作为标量字段公开。表的单列主键类型必须能映射；复合主键另见中间表说明。单列类型的特殊处理见各方言页面。

[接口定义](../catalog/catalog.go) · [多对多判断](many.md) · [返回模块目录](../README.md)
