# SQLite 方言

使用 `modernc.org/sqlite`，驱动名为 `sqlite`。它内置 FTS5，支持 `CGO_ENABLED=0`。宿主创建连接池，再把连接池和 `sqlite.Dialect{}` 传给引擎。[完整的 Go 示例](guide/connect.md) 可以直接运行。

```go
import (
    "database/sql"

    "gitee.com/ichaly/gql2sql"
    "gitee.com/ichaly/gql2sql/dialect/sqlite"
    _ "modernc.org/sqlite"
)
```

以下代码放在服务启动函数中，`ctx` 和 `authorize` 由宿主提供。

```go
db, err := sql.Open("sqlite", "file:app.db?_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)")
if err != nil { return err }
engine, err := gql2sql.New(ctx, db, sqlite.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
```

## 连接设置

- 文件库使用 `file:` URI。上例为每条连接启用外键，并在写锁冲突时最多等待 5 秒。需要 WAL 时追加 `&_pragma=journal_mode(WAL)`。
- 内存库使用 `:memory:`，并在建表前调用 `db.SetMaxOpenConns(1)`，保证每次操作访问同一份数据。
- 日期列默认按 UTC 解析无时区文本。`_timezone=Asia%2FShanghai` 会把无偏移的时间当作上海当地时间，有偏移的时间转换到上海时区。旧驱动的 `_loc` 参数不能直接沿用。
- `DATE`、`DATETIME` 或 `TIMESTAMP` 列以整数存放 Unix 秒或毫秒时，使用 `_inttotime=1` 启用时间转换。默认保留整数值。启用后，绝对值大于 `10¹²` 的整数按毫秒解析，其余按秒解析，较早的毫秒时间戳需要先统一单位。微秒或纳秒需同时指定 `_time_integer_format=unix_micro` 或 `unix_nano`。

## 表和字段类型

读取 main 中的普通表，使用 PRAGMA 取得主键、生成列、外键和唯一索引。INTEGER 或 INT 普通列按 64 位整数处理，GraphQL 返回 String；INTEGER PRIMARY KEY 公开为 ID。嵌套集合使用带 `ORDER BY` 的 `json_group_array`，建议使用项目锁定的驱动。REPLACE 的隐式删除涉及递归触发器，详见变更时钟。

普通 CRUD 只要求访问元数据及业务 SQL 所需权限。触发器迁移由部署人员单独应用。宿主管理连接池生命周期；使用 GORM 时可复用已有连接。

[驱动实测与限制](spec/sqlite-drivers.md) · [字段类型](catalog.md) · [变更时钟](change.md) · [三库验证记录](verification.md) · [返回模块目录](../README.md)
