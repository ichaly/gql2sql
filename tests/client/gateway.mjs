import { guide } from './guide.mjs'
import assert from 'node:assert/strict'
import { parse, validate, printSchema } from 'graphql'
import { send, discover, checked } from './client.mjs'

const schema = await discover('/graphql')
const sales = await discover('/sales')
const fed = await discover('/federated', 'router')
const roots = (s) => Object.keys(s.getFields()).sort()
const signature = (f) => Object.fromEntries(f.args.map((a) => [a.name, [String(a.type), a.defaultValue]]))
assert.deepEqual(roots(schema.getQueryType()), ['customers', 'orders'])
assert.deepEqual(roots(schema.getMutationType()), ['customers', 'orders'])
assert.equal(schema.getSubscriptionType(), null)
assert.deepEqual(roots(sales.getSubscriptionType()), ['orders'])
assert.equal(schema.getType('Node'), undefined)
assert.equal(schema.getDirective('defer'), undefined)
assert.equal(schema.getDirective('columns'), undefined)
assert.doesNotMatch(printSchema(schema), /tenant|phone|_entities|_service/)
assert.equal(printSchema(await discover('/graphql', 'limited')), printSchema(schema))
for (const root of ['getQueryType', 'getMutationType']) {
  const direct = sales[root]().getFields().orders
  const joined = schema[root]().getFields().orders
  assert.equal(String(joined.type), '[Orders!]!')
  assert.deepEqual(signature(joined), signature(direct))
}
const customer = schema.getType('Orders').getFields().customer
const orders = schema.getType('Customers').getFields().orders
assert.equal(String(customer.type), 'Customers')
assert.equal(String(orders.type), '[Orders!]!')
assert.deepEqual(signature(customer), { where: ['CustomersWhere', undefined] })
const { id, ...list } = signature(sales.getQueryType().getFields().orders)
assert.deepEqual(signature(orders), list)
assert.equal(list.limit[1], 13)
assert.equal(sales.getType('Orders').getFields().customer, undefined)
for (const query of [
  '{node(id:"123"){id}}',
  '{orders{... on Orders @defer {id}}}',
  '{orders_by_id(id:1){id}}',
  '{customers{phone}}',
  '{orders{customer(limit:1){name}}}',
  '{customers{orders(id:1){amount}}}',
]) {
  assert.ok(validate(schema, parse(query)).length, query)
  const r = await send(query, {}, 'staff', '/graphql', 400)
  assert.equal(r.data, null)
  assert.equal(r.errors[0].extensions.code, 'GRAPHQL_VALIDATION_FAILED')
}

async function run(query, variables = {}, actor = 'staff', path = '/graphql') {
  checked(path === '/federated' ? fed : schema, query, variables)
  return send(query, variables, actor, path)
}
const account = { id: '10', name: 'Alice' }
const mixed = `query Dashboard($status:${schema.getType('OrdersWhere').getFields().status.type}!,$name:TextComparison!){
 orders(where:{status:$status},orderBy:{id:asc}){id customer(where:{name:$name}){... Label}}
 customers(where:{name:$name}){id}
} fragment Label on Customers{id name}`
const regex = process.argv[3] === 'true'
assert.equal(
  String(schema.getType('OrdersWhere').getFields().status.type),
  process.argv[4] === 'true' ? 'SimilarTextComparison' : regex ? 'RegexTextComparison' : 'TextComparison',
)
const filter = { status: regex ? { regex: '^new$' } : { eq: 'new' }, name: { eq: 'Alice' } }
assert.deepEqual(await run(mixed, filter), {
  data: {
    orders: [
      { id: '1', customer: account },
      { id: '3', customer: null },
    ],
    customers: [{ id: '10' }],
  },
})
const [withCustomer, page, orderPage, salesByCustomer] = guide(schema, 'gateway', 4, (name) =>
  ['OrdersWithCustomer', 'Purchases', 'OrderPage', 'SalesByCustomer'].includes(name),
).map((doc) => doc.loc.source.body)
assert.deepEqual(await run(withCustomer, { filter: { name: { eq: 'Alice' } } }), {
  data: {
    orders: [
      { id: '1', customer: { name: 'Alice' } },
      { id: '2', customer: { name: 'Alice' } },
      { id: '3', customer: null },
    ],
  },
})
assert.deepEqual(await run(salesByCustomer), {
  data: {
    orders: [
      { buyer: { name: 'Alice' }, countRows: '2', sumAmount: '11' },
      { buyer: null, countRows: '1', sumAmount: '8' },
    ],
  },
})
async function boundary(vars, id) {
  const result = await run(orderPage, { id: '10', ...vars })
  const cursor = result.data.customers[0].orders[0].cursor
  assert.ok(cursor)
  assert.deepEqual(result, { data: { customers: [{ orders: [{ id, cursor }] }] } })
  return cursor
}
const start = await boundary({}, '2')
const end = await boundary({ after: start }, '1')
await boundary({ before: end }, '2')
assert.deepEqual(await run(orderPage, { id: '10', after: end }), { data: { customers: [{ orders: [] }] } })
assert.deepEqual(await run(page, { filter: { amount: { gte: 3 } }, size: 1 }), {
  data: {
    customers: [
      { id: '10', latest: [{ id: '2', amount: 7 }], totals: [{ countRows: '2', sumAmount: '11' }] },
      { id: '11', latest: [], totals: [{ countRows: '0', sumAmount: null }] },
    ],
  },
})
assert.deepEqual(
  await run(`{customers(id:10){
 first:orders(before:2,limit:1){id}
 next:orders(after:1,limit:1){id}
 rest:orders(offset:1,orderBy:{id:asc}){id}
 groups:orders(distinct:[amount],orderBy:{amount:asc}){amount countRows}
}}`),
  {
    data: {
      customers: [
        {
          first: [{ id: '1' }],
          next: [{ id: '2' }],
          rest: [{ id: '2' }],
          groups: [
            { amount: 4, countRows: '1' },
            { amount: 7, countRows: '1' },
          ],
        },
      ],
    },
  },
)

const edit = 'customers(id:10,update:{name:"Updated"}){id name}'
const sale = 'orders(id:1,update:{amount:15}){id amount}'
const both = 'mutation{' + edit + ' ' + sale + '}'
for (const [doc, actor, message] of [
  [both, 'held', 'mutation requires approval'],
  [
    'mutation{' + edit + ' ' + sale + ' again:' + edit + '}',
    'staff',
    "keep each service's mutation fields together or split into separate mutations",
  ],
]) {
  const r = await run(doc, {}, actor)
  assert.equal(r.data, null)
  assert.equal(r.errors.length, 1)
  assert.equal(r.errors[0].message, message)
}
const state = '{customers(id:10){id name orders(orderBy:{id:asc}){id amount}}}'
assert.deepEqual(await run(state), {
  data: {
    customers: [
      {
        ...account,
        orders: [
          { id: '1', amount: 4 },
          { id: '2', amount: 7 },
        ],
      },
    ],
  },
})
const partial = await run(both, {}, 'limited')
assert.deepEqual(partial, {
  data: { customers: [{ id: '10', name: 'Updated' }] },
  errors: [
    {
      message: 'access denied',
      path: ['orders'],
      extensions: { completedServices: ['crm'], failedService: 'sales' },
    },
  ],
})
assert.deepEqual(await run(state), {
  data: {
    customers: [
      {
        id: '10',
        name: 'Updated',
        orders: [
          { id: '1', amount: 4 },
          { id: '2', amount: 7 },
        ],
      },
    ],
  },
})
assert.deepEqual(await run(both), {
  data: { customers: [{ id: '10', name: 'Updated' }], orders: [{ id: '1', amount: 15 }] },
})

assert.deepEqual(roots(fed.getQueryType()), ['_entities', '_service', 'orders'])
const router = (query, vars = {}) => run(query, vars, 'router', '/federated')
const service = '{_service{sdl}}'
const sdl = (await router(service)).data._service.sdl
parse(sdl)
assert.match(sdl, /@key\(fields: "id"\)/)
const entities =
  'query Find($refs:[_Any!]!){_entities(representations:$refs){__typename ... on Orders{id amount}}}'
const refs = ['1', '4', '42', '1'].map((id) => ({ __typename: 'Orders', id, amount: 999 }))
const entity = { __typename: 'Orders', id: '1', amount: 15 }
assert.deepEqual(await router(entities, { refs }), { data: { _entities: [entity, null, null, entity] } })
for (const [doc, vars] of [
  [service, {}],
  [entities, { refs }],
]) {
  const r = await run(doc, vars, 'staff', '/federated')
  assert.equal(r.data, null)
  assert.equal(r.errors.length, 1)
  assert.equal(r.errors[0].message, 'operation failed')
  assert.deepEqual(r.errors[0].path, [doc === service ? '_service' : '_entities'])
}
