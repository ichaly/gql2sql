# 订阅

[计划与统一数据](README.md) · [自省类型定义](schema.md) · [三库基线](../graphjin-cases.md)

以下为目标规格。每例独立恢复数据，适用 P0 权限和 SQL 预算。来源链接指向原始文档、变量和断言，使用相同能力的样例共用一份目标规格。

## L01 按键快照 {#l01}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
subscription Watch($id: ID!) { products(id: $id) { id price } }
```

- 变量 `{"id":"1"}`
- 预期结果　首帧价格 10，改为 11 后推送 11，删除后推送 []。每帧都是列表。
- 执行检查　每轮一条查询，无变化不发消息，取消后停止。复用 get 权限。
- 原文与断言　[Example_subscription](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L40)

## L02 游标续读 {#l02}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
subscription Tail($last: ID!) { products(after: $last, limit: 1) { id cursor } }
```

- 变量 `{"last":"2"}`
- 预期结果　新增可见 4 后交付 4。断线用收到的 cursor 续读，不重复该行。
- 执行检查　这是快照窗口的续读样例。轮询间写入超过页长时不得承诺逐事件交付。原例增量保证待核对。
- 原文与断言　[Example_subscriptionWithCursor](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L95)

## L03 多客户端隔离 {#l03}

三库 · [主场景已接入规格回归](22-compatibility.md#三库规格入口)，边界见下文

```graphql
subscription Pair($ids: [ID!]!) { products(where: {id: {in: $ids}}) { id } }
```

- 变量 `{"ids":["1","3"]}`
- 预期结果　租户 A 仅得 1，B 仅得 3。一个客户端退出不影响另一个。
- 执行检查　禁止多根订阅，独立维护上下文和取消，不能跨身份共享结果。删除上游重复键和对象指令。
- 原文与断言　[TestSubscription](https://github.com/dosco/deeporg/blob/555f86664021dddbe0a325486127c8ff4c97d71e/tests/subs_test.go#L229)
