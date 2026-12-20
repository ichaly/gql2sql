# 接入 Go 项目

宿主负责数据库连接和身份验证，gql2sql 负责生成 Schema、校验 GraphQL 文档并执行 SQL。下面先在本地运行一个只读程序，再把它接到已有服务。

## 准备本地项目

先按[快速开始](../../index.md#准备环境)下载代码。下面从 `gql2sql` 仓库根目录出发，在旁边新建一个独立的 `catalog` 项目。Go 1.27.4 或更高版本会通过 `go.work` 加载本地引擎源码。

```sh
cd ..
mkdir catalog
cd catalog
go mod init example.com/catalog
go work init . ../gql2sql
```

这里的 `go.work` 只用于本地开发。已有项目可以复用现有工作区，用 `go work use` 加入引擎目录。部署时要确保构建环境也能取得对应版本的模块源码。

## 运行只读查询

在 `catalog` 目录中，将下面的代码保存为 `main.go`。程序只公开 `products` 的两个字段，只允许按主键读取。示例通过 `modernc.org/sqlite` 打开内存数据库，可以关闭 CGO。

```go
package main

import (
    "context"
    "database/sql"
    "encoding/json"
    "errors"
    "log"
    "os"

    "gitee.com/ichaly/gql2sql"
    "gitee.com/ichaly/gql2sql/dialect/sqlite"
    _ "modernc.org/sqlite"
)

func main() {
    ctx := context.Background()
    db, err := sql.Open("sqlite", ":memory:")
    if err != nil {
        log.Fatal(err)
    }
    defer db.Close()
    db.SetMaxOpenConns(1)

    _, err = db.ExecContext(ctx, `
        CREATE TABLE products (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
        INSERT INTO products VALUES (1, '铅笔');`)
    if err != nil {
        log.Fatal(err)
    }

    engine, err := gql2sql.New(ctx, db, sqlite.Dialect{}, gql2sql.Config{
        ReadOnly: true,
        Resources: []gql2sql.Resource{{
            Table: "products", Fields: []string{"id", "name"},
            Operations: []string{"get"},
        }},
        Policy: func(_ context.Context, a gql2sql.Access) (gql2sql.Grant, error) {
            if a.PublicName == "products" && a.Action == "get" {
                return gql2sql.Grant{}, nil
            }
            return gql2sql.Grant{}, errors.New("没有读取权限")
        },
    })
    if err != nil {
        log.Fatal(err)
    }

    result := engine.Execute(ctx, `{ products(id: 1) { id name } }`, "", nil)
    if err := json.NewEncoder(os.Stdout).Encode(result); err != nil {
        log.Fatal(err)
    }
}
```

执行 `go run .`，结果里应当有一条商品记录。如果响应包含 `errors`，先检查字段名、参数和策略。

```json
{ "data": { "products": [{ "id": "1", "name": "铅笔" }] } }
```

## 换成已有数据库

1. **复用连接池**。删除内存库的建表和插入代码，传入应用的 `*sql.DB`。[GORM](../transactions.md) 项目用 `db.DB()` 取得连接池。单连接限制只为本例的内存库设置。
2. **选择方言**。使用对应的 [PostgreSQL](../postgres.md)、[MySQL](../mysql.md) 或 [SQLite](../sqlite.md) 驱动和 `Dialect`。先完成结构迁移，再在应用启动时构建一次引擎。
3. **限定可见范围**。把 `Resources` 改为实际表和列的白名单。表很多时可以改用[自动发现](../discovery.md)，两种配置互斥。按[身份与权限](../policy.md)从请求上下文取得用户和租户，逐次授权。

## 挂载 HTTP 接口

`Engine` 实现了 `http.Handler`。已有 `http.ServeMux` 和身份中间件 `authenticate` 时，在应用启动时挂载一次即可。

```go
mux.Handle("/graphql", authenticate(engine))
```

中间件负责核验身份并写入请求上下文。上面的本地策略没有验证用户，接入服务前需要替换它。接下来可以用 [HTTP 请求](../http.md)查询，或在 GraphiQL 查看[当前接口的自省结果](../operations.md#graphiql-自省)。

如果文章和作者分属不同数据库，可以分别构建引擎，再挂载统一查询入口。见[多实例与模块组合](../modules.md)。
