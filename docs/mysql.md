# MySQL 方言

宿主导入驱动 `github.com/go-sql-driver/mysql` 并取得连接池，再用 `gitee.com/ichaly/gql2sql/dialect/mysql` 构建引擎。以下片段中的 dsn 由宿主提供，authorize 是项目自己的策略。

```go
db, err := sql.Open("mysql", dsn)
if err != nil { return err }
engine, err := gql2sql.New(ctx, db, mysql.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
mux.Handle("/graphql", authenticate(engine))
```

## 字段类型与触发器

通过 information_schema 读取 DATABASE() 对应库的元数据，DSN 应指定数据库名。跨库外键不会生成同引擎关系。INT UNSIGNED 读作大整数，使用字符串传输；TINYINT 按整数处理。自增列识别为生成列。启用变更时钟后，请单独处理 TRUNCATE、外键级联和绕开触发器的导入。嵌套集合使用相关派生表和带顺序的 JSON_ARRAYAGG 窗口函数，需要 MySQL 8.0.14 或更新版本。集成测试版本为 MySQL 8.4.2。

普通 CRUD 只要求访问元数据及业务 SQL 所需权限。触发器迁移由部署人员单独应用。宿主管理连接池生命周期；使用 GORM 时可复用已有连接。

[字段类型](catalog.md) · [变更时钟](change.md) · [三库验证记录](verification.md) · [返回模块目录](../README.md)
