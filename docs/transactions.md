# GORM 与事务

在 GORM 的事务回调中，把当前连接传给引擎：

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    result := engine.ExecuteOn(ctx, tx.Statement.ConnPool, document, "", variables)
    if len(result.Errors) > 0 {
        return errors.New(result.Errors[0].Message)
    }
    return nil
})
```

## 提交与回滚

1. 调用方用 GORM 开启事务。回调中的 GORM 写入使用 `tx`，GraphQL 使用 `ExecuteOn` 和同一个 `tx.Statement.ConnPool`。
2. 读取 GraphQL 结果中的 errors。有错误时从回调返回 error，GORM 会回滚之前的写入；成功返回 nil 时由 GORM 提交。
3. 需要多条查询共享快照时，由调用方选择事务隔离级别。事务内查询绕过结果缓存。

独立调用 `Execute` 时，引擎自管事务，同一个 mutation 的多个根字段一起提交或回滚。跨服务 mutation 由各服务分别提交。引擎通过数据库驱动执行 SQL，GORM 钩子和软删除语义需在策略或业务动作中明确实现。

[完整示例与回滚断言](../gorm_test.go)

[返回模块目录](../README.md)
