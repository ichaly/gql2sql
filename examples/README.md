# 运行示例

从仓库根目录运行，使用 go.mod 指定的 Go 工具链，SQLite 驱动需要 CGO 和本机 C 编译器。三个程序均使用临时内存数据库，不需要 DSN 或后台服务。

## 商品管理

```sh
go run ./examples/catalog
go run ./examples/catalog -tenant B
go run ./examples/catalog -query 'mutation { updateProduct(id:"1",input:{name:"彩色铅笔"}) }'
go run ./examples/catalog -query '{ __type(name:"Product"){fields{name}} }'
```

默认会话 A 返回铅笔、分类“文具”、标签“新品”，统计为 count "1"、sum_price "3"。租户 B 返回钢笔、空标签列表及 sum_price "15"。更新返回 "1"。每条命令重建数据，前一次的写入只在该次运行生效。

阅读代码时可从建表语句开始：分类有物理外键，由引擎自动识别；商品标签的中间表没有外键，只补一条 Many 映射。cost_note 被 Exclude 屏蔽，自省可看到 category、tags，看不到 cost_note 或 tenant_id。命令行的租户参数模拟已经验证的会话，部署时从身份中间件取得租户。

[商品样例源码](catalog/main.go) · [表发现](../docs/discovery.md) · [多对多](../docs/many.md)

运行以下命令可验证价格筛选、名称搜索和标签编辑。每次执行会重建样例数据库。

```sh
go run ./examples/catalog -query '{listProduct(contains:{name:"笔"},min:{price:2},order:DESC_price){name price}}'
go run ./examples/catalog -query 'mutation {setProductTags(id:"1",ids:[])}'
```

## 两个实例的缓存失效

```sh
go run ./examples/cache
```

样例在空库安装 Product 的修订时钟，两个引擎先分别读到 0。随后直接用 SQL 插入商品，再用相同文档查询，两个实例都读到 1。代码对四次读取结果逐一断言。两个引擎共用一个 SQLite 连接池，各自持有结果缓存，演示外部写入如何使先前的版本失效。

[缓存样例源码](cache/main.go) · [缓存](../docs/cache.md) · [时钟迁移](../docs/change.md)

## 两个业务模块的组合与权限

```sh
(cd gateway && go run ./examples/composition)
```

orders 和 crm 各连接一个内存库。订单通过 customer_id 引用客户，组合配置注册 Order.customer。样例给租户 A 下的销售角色分配来源字段和目标字段权限，经组合 HTTP handler 发送一次请求，预期结果如下：

```json
{"data":{"listOrder":[{"customer":{"name":"Alice"}}]}}
```

这里用 httptest 在进程内调用两个本地服务。需要独立部署时，在网关清单中填写服务的 HTTPS 地址，并实现给下游签发或交换凭据的 Token 回调。

[网关样例源码](../gateway/examples/composition/main.go) · [组合配置](../docs/gateway.md) · [Casbin 策略](../docs/auth.md)

## 可运行的集成用例

```sh
go test -v -run '^(TestGormTransaction|TestHTTPActionAndLive|TestHTTPSubscription|TestScopedStats)$' .
(cd gateway && go test -v -run '^TestHundredOrders$' .)
```

[GORM 事务](../gorm_test.go) · [业务动作和 SSE](../transport_test.go) · [跨模块批量查询](../gateway/relation_test.go) · [返回模块目录](../README.md)
