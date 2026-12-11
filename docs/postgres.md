# PostgreSQL 方言

宿主导入驱动 `github.com/jackc/pgx/v5/stdlib` 并取得连接池，再用 `gitee.com/ichaly/gql2sql/dialect/postgres` 构建引擎。以下片段中的 dsn 由宿主提供，authorize 是项目自己的策略。

```go
db, err := sql.Open("pgx", dsn)
if err != nil { return err }
engine, err := gql2sql.New(ctx, db, postgres.Dialect{}, gql2sql.Config{Policy: authorize})
if err != nil { return err }
mux.Handle("/graphql", authenticate(engine))
```

## 发现范围与时钟

默认发现范围是 `current_schema()`，部署时让连接池的 search_path 保持一致。普通表和分区根表可参与发现，分区子表不会被重复公开。使用编号参数绑定。可选修订时钟覆盖 INSERT、UPDATE、DELETE 和 TRUNCATE；安装时需要建表、函数和触发器的权限。仓库集成测试覆盖 PostgreSQL 18。

## 跨 schema 查询

```go
dialect, err := postgres.WithSchemas(ctx, db, "sales", "production")
if err != nil { return err }
engine, err := gql2sql.New(ctx, db, dialect, gql2sql.Config{
    Policy: authorize,
    Discovery: &gql2sql.Discovery{CompositeReads: true, TableRelationNames: true},
})
if err != nil { return err }
```

`WithSchemas` 只发现列出的 schema，生成 SQL 时分别引用 schema 名和表名。配置中有不存在的 schema，或多个 schema 存在同名表时，构建返回错误。新增表后重新构建方言和引擎。复合外键按约束中完整的列对生成正反向关联，任一连接列被排除时隐藏该关系。

PostgreSQL domain 按底层标量类型生成字段和输入，支持多层 domain。`money` 转为十进制数参与读取、比较和聚合，默认返回十进制字符串，启用 `NumericScalars` 后返回 JSON 数字。[业务查询与关系配置](adventureworks.md)

普通 CRUD 只要求访问元数据及业务 SQL 所需权限。触发器迁移由部署人员单独应用。宿主管理连接池生命周期；使用 GORM 时可复用已有连接。

[字段类型](catalog.md) · [变更时钟](change.md) · [三库验证记录](verification.md) · [返回模块目录](../README.md)
