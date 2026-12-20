# 命名与返回类型

[开发计划](README.md) · [查询](02-query.md) · [写入](14-mutation.md) · [订阅](16-subscription.md)

## 统一公开命名

枚举值不能以 `__` 开头，也不能是 `true`、`false`、`null`。后面三个词仍可作为普通字段名。自动生成列比较选项时跳过保留值，显式配置分组或宿主扩展引入非法枚举时，构建直接报错。参见[验证记录](v1.md#client-migrate)。

授权回调中的 `Access.Resource` 使用显式 `Resource.Name` 或完整物理表名的 PascalCase，保留单复数和表前缀。中间表遵循同一规则。`user` 和 `users` 分别生成 `User` 和 `Users`，显式同名时构建失败。`Access.PublicName` 是构建时确定的 GraphQL 集合名，包含去前缀和显式命名的结果。响应别名不能影响这两个值。[TestPublicContract](../../naming_test.go) 覆盖同一资源去前缀后名为 orderItems、配置公开名后名为 shopLines 的读写检查。

启用管理模块时只在根操作保留管理字段名。业务列可以叫 `engineConfig`，业务类型可以用 `EngineAdmin` 开头。完整类型名仍须唯一。

数据库保留原名。GraphQL 只公布转换后的名称，不自动转换单复数，不生成下划线别名或 `_by_id` 入口。客户端仍可使用 GraphQL 标准响应别名。

| 对象 | 规则 | 示例 |
|---|---|---|
| 根字段、列、关系、业务动作 | camelCase | `order_items → orderItems`、`user_id → userId`、`avatar_url → avatarUrl` |
| 参数、运算符、指令、聚合 | camelCase | `orderBy`、`isNull`、`notIn`、`@include`、`sumAmount` |
| 以字段名为值的枚举 | 沿用公开字段名 | `distinct: [categoryId]` |
| 对象、输入、枚举等类型 | PascalCase | `OrderItems`、`OrderItemsWhere`、`OrderItemsOrderBy` |
| 标准保留名称 | 遵循 GraphQL 规范 | `__schema`、`__typename`、`ID` |

按下划线及已有大小写词界分词，缩写按普通词处理。例如 `USER_ID` 和 `userID` 都得到 `userId`，`userId` 再次转换仍为 `userId`。推导聚合与关系字段时使用已解析的公开名称。JSON 标量内的业务键和用户数据保持原样。

[Apollo 子图](../gateway.md#apollo-子图)仅在注册协议扩展的实例公开 `_service` 与 `_entities`。协议名不作为业务表别名，也不参与表前缀处理。

## 去掉表前缀

配置为每个引擎实例一个 `stripTablePrefixes` 字符串列表（Go 字段 `Config.StripTablePrefixes`）。自动发现和显式资源共用此规则。以下是示例。

```json
{
  "stripTablePrefixes": ["sys_", "biz_", "biz_shop_"]
}
```

1. 使用原始库、schema、表名和列名完成发现、排除、资源匹配及外键识别。显式指定的公开资源名直接使用，必须符合 camelCase，跳过去前缀步骤。
2. 未指定公开名时，仅在未限定的物理表名或视图名开头做区分大小写的字面匹配。缺省或空列表保留表名，列表中的空字符串报错。分隔符属于前缀，不支持正则或通配符。
3. 多项命中只移除最长的一项一次，与配置顺序无关。不处理 schema、列名、函数名和显式关系名。去前缀后为空时构建失败。
4. 将剩余名称转换为 camelCase，得到三个根操作共用的字段名。由该公开名派生 PascalCase 类型名。构建时保存物理名与公开名映射，查询编译、权限、CMS 和自省共用它。运行时不逆推表名，不重复做字符串转换。

| 数据库对象 | 处理方式 | 根字段 | 查询返回类型 |
|---|---|---|---|
| `news` | 未命中 | `news` | `[News!]!` |
| `sys_user_roles` | 去掉 `sys_` | `userRoles` | `[UserRoles!]!` |
| `sales.biz_shop_order_items` | 去掉 `biz_shop_` | `orderItems` | `[OrderItems!]!` |
| `sys_sys_logs` | 只去一次 | `sysLogs` | `[SysLogs!]!` |
| `system_logs` | 未命中 `sys_` | `systemLogs` | `[SystemLogs!]!` |
| `sys_people` | 显式公开名 `staffMembers` | `staffMembers` | `[StaffMembers!]!` |

## 冲突处理

`Where` 输入中的 `and`、`or`、`not` 和 `compare` 保留给布尔条件和[列间比较](../operations.md#列间比较)。构建前检查同名列、关联和多态关系。

在各自命名空间检查最终根字段、列、关系、合成字段、参数和类型名。名称非法、使用保留前缀或发生冲突时中止构建，指出冲突的物理来源和目标名称。例如 `sys_users` 与 `biz_users` 都得到 `users`，应将其中一张显式命名为 `staffUsers`。禁止按发现顺序覆盖或追加序号。更改前缀配置后重新构建并校验，失败时不得发布部分 schema。

## 基数与权限

| 条件 | 目标结果 |
|---|---|
| 表操作成功 | 固定 `[T!]!`，单条命中为一项，零匹配为 `[]` |
| 单列主键 | `id` 指向真实主键，使用该键的输入类型。查详情无需 limit。不得把主键和另一组筛选、排序、分页或聚合混用 |
| 复合主键 | 开启集合读取且全部键列符合[复合主键查询](02-query.md#q04)要求时，id 接收完整键对象。部分键筛选使用 where |
| 无主键 | 不公布 id 快捷参数。无稳定键时不承诺游标或按键写入 |
| 只允许 get | 只公布必填 `id`，关闭列表参数。只有 list 时不公布 id 快捷参数。两者同时允许时按是否提供 id 选择权限 |
| 显式 null 主键 | 拒绝请求，不得降级成查全表。必填输入由 GraphQL 校验，其他组合在编译前检查 |
| 单值关系 | `T`，没有可见目标时为 null。父行保留 |
| 集合关系 | `[T!]!`，没有可见目标时为 `[]` |
| 自定义动作 | 返回其声明的业务类型。不得用通用表写入绕开业务校验 |

### MySQL 布尔列

MySQL 将 BOOL、BOOLEAN 和有符号 TINYINT(1) 报告为同一种列。目录统一映射为 GraphQL Boolean，普通 TINYINT 和无符号 TINYINT(1) 仍是 Int。需要数字语义的列应使用普通 TINYINT。映射复用原有元数据查询，不增加请求 SQL。

## 列表返回值

[表操作](../operations.md)统一返回列表。主键命中时取列表首项，未命中时返回 `[]`。GraphQL 响应别名只能修改键名。关联基数由实际外键与显式关系配置决定。
