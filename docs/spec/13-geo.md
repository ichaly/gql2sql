# 地理空间

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## G01 区域包含 {#g01}

[SQLite 扩展回归](../../sqlite_point_test.go)在两个连接上验证函数注册。用赤道一度的弧长校验 111319.490 和 111319.491 米两个边界，并验证零距离、矩形边界、非法点、租户及筛选授权。JSON 整数坐标显式转为 REAL 以符合驱动回调签名。用法见[空间筛选](../operations.md#wgs84-矩形与半径筛选)。

[上游三库对照](../../tests/graphjin/point_test.go)保留五座城市的编号、名称与坐标，将 SQLite 的 MakePoint 输入转为 GeoJSON Point。原始上游库在缺少 SpatiaLite 时直接打印结果，项目验收实际执行两次查询。每次一条数据 SQL，核对完整有序列表、上游 Output 及 PostGIS 的 ST_Within 或 ST_Distance 独立结果。

MySQL 8 · `sh scripts/test.sh`。PostgreSQL + PostGIS · [独立临时库回归](../../scripts/test-postgis.sh)，运行 `sh scripts/test-postgis.sh`

```graphql
{ products(where: {inside: {west: 0, south: 0, east: 2, north: 2}}) { id } }
```

- 变量 `{}`
- 预期结果　点 (1,1) 的 1 命中，点 (3,3) 的 2 不命中。边界点按严格包含排除。
- 执行检查　PostGIS 只接受 geometry(Point,4326)，MySQL 要求 POINT SRID 4326。核对倒置、越界、零面积、边界点、关联过滤、筛选列权限和租户隔离。使用 ST_X、ST_Y 独立对照，PostGIS 另检查 GiST 索引可用性。
- 原文与断言　[Example_queryWithGeoContains](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/geo_test.go#L46) · [Example_queryWithGeoFilter](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/geo_test.go#L10)

### 半径筛选

同一配置会公开 `where: {near: {longitude: 1.05, latitude: 1, meters: 10000}}`。PostGIS 使用 geography，MySQL 使用 SRID 4326 的 ST_Distance 计算椭球距离，中心和半径由绑定参数传入。非负半径包含等距边界。G01 另测零半径、坐标越界、负半径、筛选授权、单条 SQL，使用 ST_Distance 独立比较结果，PostGIS 另检查 geography 表达式 GiST 索引可用性。MySQL 用旧金山坐标核对不同轴序，验证 180 和 -180 为同一中心点。

### 多边形拓扑

[可执行查询和变量](../operations.md#多边形筛选)使用单独配置的区域列。点在孔中时严格包含和覆盖都为假，在孔边上仅接触和覆盖为真。两个区域完全重合时相交和被覆盖为真，部分重叠为假。三库以五个区域对照独立 PostGIS，详见[空间操作对照](22-compatibility.md#空间操作对照)。

### 点与区域的双向筛选

[点输入](../../tests/graphjin/point_test.go)增加带凹口和孔的多边形。上游的 ST_Within 原先只翻译矩形。现在三库对照独立 PostGIS，在六个点中严格命中 1 个、边界 2 个、含边界 3 个。点与区域相交等价于点被覆盖，只注册一个含边界的条件。[区域输入](../../tests/graphjin/polygon_test.go)核对包含、覆盖、接触和位于内部。两个有效非空多边形之间，同方向的包含和覆盖共用一个入口。原来的 25 个编译器位置不重复计数。新增 8 个对照在三库均验证顺序和一条 SQL。[SQLite](../../sqlite_point_test.go)另测标准客户端自省、跨租户、无效几何在否定下仍被排除和越权零 SQL。
