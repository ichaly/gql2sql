# Casbin 模块权限

下面让 orders 和 crm 复用一个 Enforcer，分别绑定模块策略。

```go
modelConfig, err := model.NewModelFromString(auth.Model)
if err != nil { return err }
enforcer, err := casbin.NewSyncedEnforcer(modelConfig, policyStore)
if err != nil { return err }
permissions := auth.Config{Enforcer: enforcer, Identify: authenticatedIdentity}
ordersConfig.Policy, err = permissions.Policy("orders")
if err != nil { return err }
crmConfig.Policy, err = permissions.Policy("crm")
if err != nil { return err }
```

## 身份、域与策略更新

`gitee.com/ichaly/gql2sql/auth` 提供共享的 `auth.Config`。宿主从已认证的 context 返回 `auth.Identity{User, Tenant}`，再为每个模块绑定名字。同进程可以共用一个 Casbin SyncedEnforcer；独立部署时，各进程可加载同一策略库。策略存储和多实例变更通知由宿主选择 Casbin Adapter 和 Watcher。引擎每次访问都批量校验操作和所用字段，撤权在本地 Enforcer 加载后生效。

策略对象由模块名和 [资源标识](discovery.md#覆盖规则) 组成。表 `customers` 默认对应 `crm.Customers`。下面使用显式配置 `Resource{Name: "Customer", Table: "customers"}`，与网关示例一致，允许租户 A 的 Alice 列出客户姓名并按主键过滤。

```csv
g, user:alice, role:sales, tenant:A
p, role:sales, tenant:A, crm.Customer, list
p, role:sales, tenant:A, crm.Customer.name, read
p, role:sales, tenant:A, crm.Customer.id, filter
```

跨模块读取客户还需授予目标主键的 `read` 以回填关系，并在来源模块授予列表及关系字段、引用键字段和底层列的 `read`。单租户身份的 Tenant 留空，策略域填写 `single`。同一字段可分别授予 `read`、`filter`、`write`、`aggregate`；按 id 获取、更新、删除及游标分页会检查主键的 `filter`。自定义 mutation 的资源动作使用 `action:<名称>`，参数使用 `write`，业务回调负责落实 Grant 和自定义返回内容的可见性。

资源声明的租户列由引擎根据已验证身份限制。若销售只能看到自己的订单，宿主可设置可选的 `Scope(ctx, identity, module, access)`，对这些订单返回 `map[string]any{"owner_id": identity.User}`。这些等值条件与租户条件同时进入 SQL。现有项目也可继续直接提供 `Config.Policy`。

[双模块 Casbin 授权测试](../extensions/gateway/auth_test.go) · [内置模型](../auth/model.conf)

[返回模块目录](../README.md)
