# 身份、租户与行列权限

自省告诉客户端有哪些字段可以请求。每次请求是否允许读取或修改，由宿主提供的 `Policy` 决定。

1. 从已验证的会话读取用户和租户，核对 `Access.Resource` 和 `Access.Action`。
2. 检查读取、过滤和写入所用的字段。不允许的操作返回错误。
3. 返回 `Grant` 限定当前用户能访问的行。允许查询但没有匹配的行时，客户端收到空列表。

例如，销售只能访问当前商户中自己负责的记录。通过操作和字段检查后，策略返回以下范围。

```go
return gql2sql.Grant{
    Tenant: session.MerchantID,
    Match: map[string]any{"owner_id": session.UserID},
}, nil
```

策略回调收到的 `Access.Resource` 为[宿主资源标识](discovery.md#覆盖规则)，默认取完整物理表名的 PascalCase，`Access.PublicName` 为对应的公开集合名。两者均由引擎从资源模型传入，不受请求别名影响。长期保存的规则若使用公开集合名，调整命名时应同步迁移规则。来自 `Authenticate` 的请求身份可以携带当前角色的限制，避免同一请求逐字段查库。参见[角色限制](cms.md#角色限制)。

## 只写授权

允许新增但不允许读取记录时，使用[写入后不回读](operations.md#写入后不回读)。省略参数会按默认回读规则检查读取权限，失败时事务回滚。省略回读不改变写入字段、筛选、租户、关联和快照来源的权限检查。

## 数据源只读

宿主设置 `gql2sql.Config{ReadOnly: true}` 后，当前引擎保留查询、订阅和原有访问策略。所有身份都无法通过业务突变写入，包括表操作、多对多集合替换、自定义动作及扩展突变。`Execute` 和 `ExecuteOn` 在执行数据 SQL 前拒绝含业务突变的文档。

独立实例自省 `{ __schema { mutationType { name } } }` 返回 `mutationType: null`。启用[配置控制台](console.md#配置与发布)时，管理突变仍可见，执行时仍需管理授权。CMS 扩展同时收起可写字段、状态转换和集合写操作。业务登录若依赖突变，宿主需另行提供已有身份。

此开关只约束当前引擎的 GraphQL 业务突变。宿主查询回调、外部数据源和直接执行的 SQL 需分别限制权限。数据库层要求只读时，请使用只读账号并单独安排配置存储。

## 行条件的值

`Grant.Match` 的键使用物理列名。等值条件传 SQL 标量，包含字节切片或实现 `driver.Valuer` 的类型。原始对象、数组和非字节切片不能直接当条件值。集合、区间与多分支使用下文的类型。授权时校验，见[角色过滤对照](spec/22-compatibility.md#表达式与角色过滤)。

## 按可信分组限制读取

标准的 list、get、count 和 stats 操作可用 `OneOf` 限定文本列。比如管理员只允许读取自己团队的内容，宿主从已验证会话取得团队代码，再返回以下范围。

```go
return gql2sql.Grant{
    Tenant: session.MerchantID,
    Match: map[string]any{"team_code": gql2sql.OneOf(session.TeamCodes)},
}, nil
```

空集合和缺失的团队列表都拒绝全部行。每列最多 200 项，按原始列表长度检查。引擎复制、排序、去重后绑定 SQL 参数，多个列条件与租户范围取交集。组顺序不影响续页，组成员变化后应从第一页重读。禁止直接使用客户端变量提供分组。写操作与自定义动作拒绝这种范围，仍应单独授权。

## 按整数集合限制行

宿主按动作授权后，可以把允许的整数编号放入 `Grant.Match`。例如在查询、更新或删除订单时，限定为当前租户内的指定门店。

```go
return gql2sql.Grant{
    Tenant: session.Tenant,
    Match: map[string]any{"store_id": gql2sql.IDSet(session.StoreIDs)},
}, nil
```

`IDSet` 的底层类型为 `[]int64`，只接受整数列。最多传 200 项，复制、排序和去重后通过参数绑定。声明了集合但没有元素时，任何记录都不匹配，包括空值。改变顺序不影响游标，改变成员后原游标失效。多个列条件和租户条件取交集。标准读取、汇总、更新、删除共用相同的行条件，不允许修改用来限定范围的列。条件更新动作 `CompareAndSwap` 也支持整数集合。创建和自行执行 SQL 的动作不接受集合。若创建时有明确的唯一门店，宿主应传入单个编号作为预设。

## 只读比较

宿主可用 `ReadComparison` 限制标准 list、get、count、stats 读取和订阅快照。下面的规则要求库存小于 20，且名称匹配指定前缀。不同列需要取并集时使用 [MatchAny](#合并多列行条件)。

```go
return gql2sql.Grant{Tenant: tenant, Match: map[string]any{
    "stock": gql2sql.ReadComparison{Operator: "lt", Value: 20},
    "name":  gql2sql.ReadComparison{Operator: "startsWith", Value: prefix},
}}, nil
```

数值列使用 `gt`、`gte`、`lt`、`lte`，参数接受 int、int64 或有限 float64。文本列使用 `contains`、`startsWith`、`endsWith`、`like` 及对应的 i 前缀形式。只有 like 和 iLike 解释模式通配符。操作符取自查询已有定义，值绑定为 SQL 参数。等值直接传标量。比较条件不能作为分区边界或写入预设，禁止用于增删改和自定义动作。

## 合并多列行条件

当同一用户能读取团队内所有记录以及其他团队中自己创建的草稿时，由宿主从已验证身份生成 `Grant.MatchAny`。每组内的条件必须同时满足，组间满足任一组即可。租户和 `Match` 对所有组生效。

```go
return gql2sql.Grant{
    Tenant: session.Tenant,
    Match: map[string]any{"archived_at": nil},
    MatchAny: []map[string]any{
        {"team_code": gql2sql.OneOf(session.TeamCodes)},
        {"owner_id": session.ID, "status": "draft"},
    },
}, nil
```

标准 list、get、count、stats 支持与 `Match` 相同的等值、空值、文本集合、整数集合、整数范围和只读比较。update、delete 和 `CompareAndSwap` 仅支持等值、空值和整数集合。上例的 `OneOf` 只能用于读取。创建和自行执行 SQL 的操作不接受 `MatchAny`。

下面的更新和删除条件只匹配两种组合。区域 1 中的负责人 6 不匹配。

```go
return gql2sql.Grant{
    Tenant: session.Tenant,
    MatchAny: []map[string]any{
        {"zone": 1, "owner_id": 5},
        {"zone": 2, "owner_id": 6},
    },
}, nil
```

任一分支使用的列都不能直接更新，也不能通过派生值修改。

使用物理列名。最多 200 组，单组不能为空，也不能指定租户列。未设置（nil）不附加限制，显式空切片拒绝全部行。按固定顺序传入各组，调整顺序会使已有游标失效。列权限仍应按所有参与角色的交集检查。仅一个文本列有多个候选值时直接使用 `OneOf`。

## 按多对多成员限制读取

宿主验证身份后，可以把关联目标的编号写入主键条件。下面的策略只允许读取当前成员所属的团队。

```go
g.Match = map[string]any{
    "id": gql2sql.MemberOf{Field: "people", ID: actorID},
}
```

`Field` 是已登记的多对多字段，`ID` 由宿主提供。支持标准 list、get、count、stats，也可放入 `MatchAny` 的一个分支。只支持独立中间表。引擎对中间表两端键申请关联读取权限，将租户和行条件放入同一条 SQL 的子查询。主表有租户时，中间表必须有相同租户范围。空编号、未知关系或无权读取中间表会终止查询。

成员资格由中间表决定。引擎不会读取目标账号表，宿主负责确认账号有效性。子表可用 `Inherit` 继承主表范围。仅变更成员也会改变结果，因此这类订阅跳过单表版本探测。建议按租户、成员编号和主记录编号建索引。

## 合并整数范围

宿主从可信身份选择适用的规则。将同一整数列上的闭区间放入一个 `ReadRanges`，引擎取行的并集，再与租户及其他列条件取交集。下例中的两组记录都能读编号和名称，只有第一组允许价格。请求两个范围时，选择、统计、筛选或排序使用价格都会被拒绝。

```go
ranges := gql2sql.ReadRanges{
    {Min: 1, Max: 2, Columns: []string{"id", "name", "price"}},
    {Min: 99, Max: 100, Columns: []string{"id", "name"}},
}
return gql2sql.Grant{Tenant: session.MerchantID, Match: map[string]any{"id": ranges}}, nil
```

`Columns` 使用物理名，nil 表示此规则不额外限制列，空列表不允许使用任何列。无区间时无行。规则最多 200 条，只用于标准读取。先检查每条规则，再合并重叠、相邻和重复区间，因此被包含的窄区间也会限制字段。区间不能用来绕过分区过滤。宿主需要按优先级选择角色时，只传入选中的规则。

### 继承关联表的行权限

交易归属分店时，可以在交易的读取、更新和删除授权中设置 `Inherit`，沿引擎已登记的多对一关联检查分店。下面示例只展示行条件，操作和字段权限由宿主独立判断。直接按主键查询、统计金额、修改或删除交易都会检查所属分店。

```go
g := gql2sql.Grant{Tenant: session.Tenant}
switch a.Resource {
case "Deals":
    g.Inherit = true
case "Branches":
    g.Match = map[string]any{"id": gql2sql.IDSet(session.BranchIDs)}
}
return g, nil
```

引擎以 `Access{Action: "list", Related: true}` 获取父表的行条件，不投影父表字段。父表授权报错时当前操作失败。父表没有任何条件时无需限制子表，租户列也算条件。多个受限父表须全部满足，指向同一父表的多条关联至少一条满足。空外键不能匹配。父表也启用继承时继续向上，同一条路径不重复经过同一张表。单次授权最多沿 16 条边向上检查，累计最多展开 200 条关联。指向同一父表的多个外键会分别复制后续条件，按实际展开条数计入。超出任一限制时在查询数据前拒绝当前操作。没有登记为关联的物理外键不参与。

更新和删除取当前操作条件与父表读取范围的交集。更新不能改写参与继承条件的外键，也不能通过派生值改写这些列。可以只对更新和删除设置继承，让账号看见范围外的记录但不能修改。新增记录没有可供筛选的旧行，须另行配置创建权限并使用关联输入检查目标记录。自定义动作也要独立授权。

授权条件和绑定参数编入同一条数据 SQL。继承条件参与游标校验，并停用只跟踪当前表修订的结果缓存。参考 [TestRelatedScopes](../policy_set_test.go) 和 [仪表盘共享](cms.md#仪表盘共享)。

宿主可返回 `ErrResourceNotFound` 表示该资源对本次操作不可用，包装错误的内部信息不会传给客户端。自省仍使用共享 schema。其他策略错误仍按拒绝访问处理。

扩展使用 `Table.Allowed` 检查标准新增或更新时，传入的 `Access.Inputs` 如果涉及固定列、条件分支列、受限关联键或它们的派生来源，结果为 false。省略这些列时，创建记录会自动写入策略值，更新记录时以策略值限制目标。列的读取仍按读取策略独立判断。

扩展使用当前请求的 runner 调用 `Table.ItemAccess`，通过 `ItemSelection` 指明本次要查询的权限。未选择的操作不求值。不可见或不存在的记录返回 nil。

```go
rights, err := table.ItemAccess(ctx, runner, id, gql2sql.ItemSelection{
    Update: true,
    Delete: true,
    Memberships: []string{"tags"},
    Transitions: []string{"submitReview", "publish"},
})
```

`Memberships` 只列出允许替换的关联名。预览检查来源记录的读取及替换条件、目标主键读取权和中间表增删查授权。成员范围和并发条件仍在突变时验证。

`Transitions` 只列出以 [CompareAndSwap](extensions.md) 注册且当前可执行的动作名。预览与实际执行均检查主键、状态列可见性、原状态、动作授权及关联行条件。动作授权可用 `Inherit` 继承父表的读取范围。预览将各项判断合并在一条数据 SQL 中，不读取原始字段值。提交时在 UPDATE 中重新匹配全部条件，不使用预览结果代替授权。示例见[查看我的权限](cms.md#查看我的权限)。

## 一次请求如何鉴权

1. 宿主验证身份，把会话放入 context。所有用户共享 schema 和自省结果。
2. 引擎对本次资源访问调用 `Policy`。策略根据动作和字段用途决定是否授权；拒绝时返回错误。
3. 引擎把 Grant 中的租户和行条件绑定到查询、统计、更新和删除的 SQL，新增时填入固定值。读取关联目标时会再检查目标资源。

| 策略输入 | 判断内容 |
|---|---|
| `Resource`、`Action`、`Custom` | 哪个资源的哪个动作，是否为自定义 mutation |
| `Reads`、`Filters` | 返回字段及内部依赖、用于筛选或按主键定位的列 |
| `Inputs`、`Measures` | 写入参数、分组或求和的列 |
| `a.PublicField(column)` | 从编译好的映射取物理列或已注册 JSON 路径对应的公开字段名，如 `attrs.weight_grams` 对应 `weightGrams`。不受查询别名影响，未映射返回空字符串 |
| `a.PublicFields(columns)` | 依次返回这组列对应的公开名。传入 `a.Inputs`、`a.Reads`、`a.Filters`、`a.Measures` 或 `a.Fields()`。仅使用类型化 JSON 成员时跳过附带的物理列，整列读取仍包含原列及登记的成员。未映射依赖产生空字符串，白名单需要明确处理 |
| `a.CoversFields(columns, grants...)` | 按公开名检查同一行上适用的字段集合能否共同覆盖全部指定列。集合使用 `map[string]bool`，只接受值为 true 的公开名。未映射依赖一律拒绝。星号不代表所有列 |
| `a.Fields()` | 按需合并四种用途，按名称排序去重。适用于统一字段规则。只检查特定用途时直接读取对应切片 |

例如仅允许修改 `label` 成员，宿主可在更新策略中逐项检查输入。查询条件、返回字段及租户范围分别校验。需要单独控制物理存储列时可直接检查 `a.Inputs`。

```go
if !a.CoversFields(a.Inputs, map[string]bool{"label": true}) {
    return engine.Grant{}, gql2sql.ErrFieldDenied
}
```

不同范围的权限不能直接拼接。假设某个分类允许读取标题，某位作者允许读取正文，只有同时属于该分类和作者的文章能合并这两组授权。先由宿主确定每个范围内适用的集合，再调用 `CoversFields`，最后把通过检查的行条件放入 `Grant.MatchAny`。没有可用条件时须显式拒绝或传非 nil 的空切片。没有字段用途时，仍须至少传一个非空集合。该方法不产生 SQL，也不会自动授予主键或其他字段。参见 [CMS 策略示例](../examples/cms/policies.go)。

单租户表可以省略租户列，通过策略限制用户和行。混合场景下可让商品表含 `tenant_id`，公共分类表无租户列，两张表分别授权。租户身份来自服务端验证后的会话。授予字段读取和允许用该字段筛选是两项独立决策；后者也可间接泄露数据。用户角色变更后，下一次请求重新执行策略。

固定客户端可用 `Config.Documents` 限制可执行文档，需要自省时也要登记其自省文档。已登记的[命名操作](operations.md#按名称执行已登记操作)可只发送操作名与变量，权限仍按当前请求计算。

## 搜索字段权限

[跨字段搜索](operations.md#跨字段搜索)先授权显式请求，再逐个将候选列加入 `Reads` 和 `Filters` 请求授权。策略可以用 `engine.ErrFieldDenied` 表示字段不可用。只有隐式候选列会因此被跳过。普通错误、租户不一致、显式字段被拒绝或全文索引任一来源列被拒绝，都会终止请求。策略会被多次调用，适合复用本次请求已加载的权限数据。

假设名称仅在分类 1 可读，分数仅在分类 2 可读。搜索 `42` 时，分类 1 只用名称匹配，分类 2 只用分数匹配。外层仍应用显式请求的行范围和原筛选。计数也要检查列表权限。权限范围变化后，旧游标不能继续使用。

[Casbin 配置](auth.md) · [缓存的权限分区](cache.md)

[返回模块目录](../README.md)
