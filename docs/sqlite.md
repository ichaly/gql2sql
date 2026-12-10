# SQLite 方言

宿主导入驱动 `github.com/mattn/go-sqlite3` 并取得连接池，再用 `gitee.com/ichaly/gql2sql/dialect/sqlite` 构建引擎。以下片段中的 dsn 由宿主提供，authorize 是项目自己的策略。

```go
db, err := sql.Open("sqlite3", dsn)
if err != nil { return err }
db.SetMaxOpenConns(1) // 本例假设 dsn 为 :memory:
engine, err := gql2sql.New(ctx, db, sqlite.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
mux.Handle("/graphql", authenticate(engine))
```

## 内存库与字段类型

读取 main 中的普通表，使用 PRAGMA 取得主键、生成列、外键和唯一索引。INTEGER 或 INT 普通列按 64 位整数处理，GraphQL 返回 String；INTEGER PRIMARY KEY 公开为 ID。嵌套集合使用带 ORDER BY 的 json_group_array，建议使用项目锁定的驱动；链接系统 SQLite 时使用 3.45 或更新版本。示例驱动需要启用 CGO 和 C 编译器。内存库使用 :memory: 并设 db.SetMaxOpenConns(1)，确保每次操作使用同一数据库。生产可使用文件数据库。REPLACE 的隐式删除涉及递归触发器，详见变更时钟。

普通 CRUD 只要求访问元数据及业务 SQL 所需权限。触发器迁移由部署人员单独应用。宿主管理连接池生命周期；使用 GORM 时可复用已有连接。

[字段类型](catalog.md) · [变更时钟](change.md) · [三库验证记录](verification.md) · [返回模块目录](../README.md)
