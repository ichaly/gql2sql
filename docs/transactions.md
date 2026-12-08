# GORM 与事务

一个独立 mutation 操作中的根字段共用事务；任一字段失败则回滚。调用方已经开启事务时使用 `ExecuteOn`。GORM 事务可直接传 `tx.Statement.ConnPool`。在 GORM transaction 回调里检查 GraphQL 错误并返回 error，让 GORM 执行回滚。查询要求多条 SQL 共享快照时，也可传入隔离级别合适的事务。引擎生成的 SQL 直接走数据库驱动；GORM 的业务钩子、软删除等语义须通过策略或业务动作明确实现。

```go
err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
    result := engine.ExecuteOn(ctx, tx.Statement.ConnPool, document, "", variables)
    if len(result.Errors) > 0 {
        return errors.New(result.Errors[0].Message)
    }
    return nil
})
```

在回调中执行其他 GORM 写入时也要使用 `tx`。普通 `Execute` 取引擎自己的连接，不能看到其他连接尚未提交的数据。事务内查询绕过结果缓存。跨服务 mutation 涉及多个事务，原子性限于各服务。

[完整示例与回滚断言](../gorm_test.go)

[返回模块目录](../README.md)
