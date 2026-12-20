# 分组与聚合

只选择聚合字段会得到一条汇总记录。例如在[商品示例](../index.md)中，下面的查询统计当前租户可见的商品数量和价格之和。

```sh
go run ./examples -query '{ products { countRows sumPrice } }'
```

```json
{ "data": { "products": [{ "countRows": "1", "sumPrice": "3" }] } }
```

## 按字段分组

需要分组时，加上分组字段。下面的报表假设商品表另有 `countryCode` 字段，可以在对应服务的 GraphiQL 中执行。

```graphql
query {
  products(
    distinct: [countryCode]
    where: {id: {lte: 100}}
    orderBy: {countId: desc}
  ) {
    country: countryCode
    countId
    avgPrice
  }
}
```

先按行权限和 id 过滤，再按国家分组。每行返回非空 id 的数量和非空价格的平均值。按数量降序排列，数量相同时按分组键排序。销量排名等报表可对已注册的聚合字段排序，即使结果中省略该字段，仍会检查其聚合权限。

`countRows` 表示 COUNT(*)，`countId` 统计 id 列非空值。允许的数值度量会生成 `sumPrice`、`avgPrice`、`minPrice` 和 `maxPrice` 等字段。具体名称、类型、可用于排序的指标都来自同一份 schema。默认把计数和度量作为字符串传输。启用 `Config.NumericScalars` 后，数值主键、精确数值和聚合可通过自省中的 `DatabaseNumber` 输出 JSON 数字。BIGINT 和 DECIMAL 等精确数值列的输入支持数字和十进制数字字符串。大整数和高精度小数需要客户端使用精确数字解析器。默认配置下，空集合的计数为 "0"，其他没有非空输入的聚合为 null。

`distinct` 接受一个或多个已公开分组列，例如 `[countryCode, categoryId]`。如果查询和排序都没有聚合，每组按 `orderBy` 选择一条完整可见记录，再对这些记录排序和分页。排序冲突时取主键升序的第一条。仅选择聚合字段且省略分组时，返回一行全局统计。分组查询中的普通返回列和普通排序列皆须属于分组键，关联读取要求其来源键也已分组。每页限制作用于组。可用 `Resource.Groups` 和 `Resource.Sums` 限定分组和数值度量，宿主 Policy 再检查本次操作。[编译器回归测试](../table_compiler_test.go)

## 多列聚合

每张允许统计并公开数值度量的表都提供 `aggregate(expr: …)`。在支持数量和单价的采购表上，可以同时计算采购额和按数量加权的平均单价。

```graphql
query {
  purchases {
    amount: aggregate(expr: { sum: { mul: [{column: quantity}, {related: {product: {column: price}}}] } })
    weighted: aggregate(expr: {
      div: [
        {sum: {mul: [{column: quantity}, {related: {product: {column: price}}}]}}
        {sum: {column: quantity}}
      ]
    })
  }
}
```

示例的分母包括所有可见采购数量。若部分商品不可见或价格为空，这些行只参与分母。单值关联使用左连接，关联目标同时受读取和统计策略限制。多个操作数引用同一关联时共用连接。禁止通过列表关联展开行数。

每次 `related` 后选择一个关联，再用 `column` 取值或继续选择关联。原先的 `related: {product: price}` 统一改为 `related: {product: {column: price}}`。最多经过三层，公共路径只连接一次。以下示例要求客户与用户都公开数值度量。仅有主键和外键时，自动发现不会把主键列为度量。请在 `Discovery.Overrides` 中为 `customers` 和 `users` 分别配置 `Sums: []string{"id"}`。

```graphql
{
  purchases {
    aggregate(expr: {sum: {mul: [
      {column: quantity}
      {related: {customer: {related: {user: {column: id}}}}}
    ]}})
  }
}
```

PostgreSQL、MySQL 和扩展 SQLite 还提供总体标准差 `stddevPop`、样本标准差 `stddevSamp`、总体方差 `varPop` 和样本方差 `varSamp`。例如，计算每笔采购金额的样本标准差时，先逐行乘单价和数量，再聚合。只有一笔有效金额时，样本统计返回 null，总体统计返回 0。

```graphql
query {
  purchases {
    spread: aggregate(expr: {
      stddevSamp: {mul: [{column: quantity}, {related: {product: {column: price}}}]}
    })
  }
}
```

### 条件聚合

用 `case` 在同一组数据中分别计算不同条件下的指标。例如，同时查询全部商品数和库存至少四件的商品总库存金额。

```graphql
query Inventory {
  products {
    countRows
    amount: aggregate(expr: {
      sum: {
        case: {
          arms: [
            {
              when: {stock: {gte: 4}}
              then: {mul: [{column: stock}, {column: price}]}
            }
          ]
          else: {value: 0}
        }
      }
    })
  }
}
```

`when` 使用该表的 `where` 输入。至少提供一个分支，每行按顺序采用首个命中的 `then`。省略 `else` 时，未命中的行产生 null，求平均时不计入分母。填写 `else: {value: 0}` 时这些行参与平均。没有任何可见行时，示例中的 `sum` 仍返回 null。条件不改变同一查询的 `countRows`。条件列需要筛选权限，各分支中的度量列都需要统计权限。

### 数值和空值运算

```graphql
query Quantities($fallback: Float!) {
  products {
    amount: aggregate(expr: {sum: {coalesce: [{column: price}, {value: $fallback}]}})
    known: aggregate(expr: {count: {nullIf: [{column: price}, {value: 0}]}})
    opposite: aggregate(expr: {neg: {sum: {column: stock}}})
    odd: aggregate(expr: {sum: {mod: [{column: stock}, {value: 2}]}})
    converted: aggregate(expr: {sum: {cast: {expr: {column: stock}, as: integer}}})
    named: aggregate(expr: {count: {nullIf: [{attribute: name}, {text: ""}]}})
  }
}
```

示例使用商品表的 `price` 和 `stock` 度量以及允许分组的 `name`。`coalesce` 返回首个非空值，至少给一项。`nullIf` 要求正好两项，相等时返回 null，否则返回第一项。`count` 统计非空值，空集返回 0。即使首项非空，后续分支也需要通过权限检查。

`cast.as` 用自省中的 `PostgresCastType`、`MySQLCastType` 或 `SQLiteCastType` 枚举声明转换类型。三库都提供 `integer`、`decimal`、`double`。PostgreSQL 另有 `smallint`、`bigint`、`real`，MySQL 还有 `real`。取整和溢出按数据库规则处理。MySQL 的 decimal 使用 DECIMAL(65,30)，SQLite 使用 NUMERIC 亲和性。

`attribute` 只列出分组白名单中的非数值列，可沿 `related` 取值。`text` 和 `boolean` 分别绑定文本和布尔常量。它们都可以用于 `count` 或显式转换，不能直接用作算术操作数。最终的 `aggregate` 结果仍是数值。三库都支持转换到 `text`。PostgreSQL 还支持 `char`、`boolean`、`date`、`timestamp`、`timestamptz`，MySQL 支持 `date` 和 `timestamp`（DATETIME）。非数值转换结果需要计数或再次转换。

### 公式限制

- 自省中的 `PurchasesExpression` 每层只选一项，最多 12 层、64 个节点。本表和关联表的 `column` 来自各表允许求和的枚举，必须出现在聚合函数内。三库都提供 `sum`、`avg`、`min`、`max` 和 `count`。聚合不能嵌套。
- `value` 接受数值常量。`add`、`sub`、`mul`、`div`、`mod` 按列表顺序计算，至少两项。`neg` 对单项取负。可以先逐行运算再聚合，也可以组合多个聚合结果。除法和取余的除数为零时返回 null。取余建议使用整数，SQLite 按整数取余。除计数外，没有非空输入的聚合返回 null。
- 表达式以双精度浮点数运算并返回 GraphQL Float。需要精确小数的结算请使用精确数值列及相应的单列聚合。
- 分组时可用 `orderBy: {aggregate: desc}`，此时只允许选择一个表达式。查询与订阅共用同一表达式和授权检查。
