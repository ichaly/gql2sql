import assert from 'node:assert/strict'
import {
  getIntrospectionQuery,
  parse,
  validate,
  getVariableValues,
  printSchema,
  TypeInfo,
  visit,
  visitWithTypeInfo,
  getNamedType,
  isInputObjectType,
  isObjectType,
  isEnumType,
  isScalarType,
  isSpecifiedDirective,
} from 'graphql'
import { checked, send, discover } from './client.mjs'
import { createClient } from 'graphql-sse'

const [, , origin, castType, regexFlag, statsFlag, squareSum] = process.argv
const schema = await discover('/graphql')
const read = await discover('/read')
assert.equal(printSchema(await discover('/graphql', 'B')), printSchema(schema))
assert.equal(read.getMutationType(), null)
assert.equal(read.getType('OrderItemsPatch'), undefined)
assert.deepEqual(Object.keys(schema.getMutationType().getFields()), ['orderItems'])
for (const s of [schema, read]) {
  const custom = s.getDirectives().filter((d) => !isSpecifiedDirective(d))
  assert.deepEqual(
    custom.map((d) => [d.name, d.locations]),
    [['columns', ['QUERY']]],
  )
  assert.deepEqual(
    Object.values(s.getTypeMap())
      .filter(isScalarType)
      .map((t) => t.name)
      .sort(),
    ['Boolean', 'Float', 'ID', 'Int', 'String'],
  )
  for (const root of [s.getQueryType(), s.getSubscriptionType()]) {
    assert.deepEqual(Object.keys(root.getFields()), ['categories', 'orderItems'])
    for (const field of Object.values(root.getFields())) {
      assert.equal(String(field.type), '[' + getNamedType(field.type).name + '!]!')
      assert.equal(field.args.find((a) => a.name === 'limit').defaultValue, 12)
    }
  }
  assert.doesNotMatch(printSchema(s), /tenant|internalNote|clientOrderItems|orderItems_by_id/i)
}
const write = schema.getMutationType().getFields().orderItems
assert.equal(String(write.type), '[OrderItems!]!')
assert.equal(String(write.args.find((a) => a.name === 'insert').type), '[OrderItemsInsertRow!]')
assert.equal(String(schema.getType('OrderItemsInsertRow').getFields().unitPrice.type), 'Int!')
assert.equal(String(schema.getType('OrderItemsPatch').getFields().unitPrice.type), 'Int')
assert.equal(write.args.find((a) => a.name === 'returnRows').defaultValue, true)
assert.equal(String(schema.getType('OrderItems').getFields().category.type), 'Categories')
assert.equal(String(schema.getType('OrderItems').getFields().unitPrice.type), 'Int!')

// Require a successful operation for every advertised field, argument and enum value.
const missing = new Set()
for (const type of Object.values(schema.getTypeMap())) {
  if (type.name.startsWith('__')) continue
  if (isObjectType(type) || isInputObjectType(type)) {
    for (const f of Object.values(type.getFields())) {
      const key = type.name + '.' + f.name
      missing.add(key)
      for (const arg of f.args ?? []) missing.add(key + '(' + arg.name + ')')
    }
  }
  if (isEnumType(type)) for (const v of type.getValues()) missing.add(type.name + '.' + v.name)
}
const total = missing.size
const regex = regexFlag === 'true'
const stats = statsFlag === 'true'
const pg = castType === 'PostgresCastType'
const casts = {
  SQLiteCastType: ['integer', 'decimal', 'double', 'text'],
  MySQLCastType: ['integer', 'decimal', 'double', 'real', 'text', 'date', 'timestamp'],
  PostgresCastType: ['integer', 'smallint', 'bigint', 'decimal', 'double', 'real', 'text', 'date', 'timestamp', 'timestamptz', 'char', 'boolean'],
}[castType]
assert.deepEqual(schema.getType(castType).getValues().map((v) => v.name).sort(), [...casts].sort())
assert.equal(total, 250 + casts.length + (regex ? 6 : 0) + (stats ? 12 : 0) + (pg ? 3 : 0))
const count = { query: 0, mutation: 0, subscription: 0 }
function check(query, variables = {}) {
  const doc = checked(schema, query, variables)
  const info = new TypeInfo(schema)
  visit(
    doc,
    visitWithTypeInfo(info, {
      Field(n) {
        missing.delete(info.getParentType().name + '.' + n.name.value)
      },
      Argument(n) {
        if (!info.getDirective())
          missing.delete(info.getParentType().name + '.' + info.getFieldDef().name + '(' + n.name.value + ')')
      },
      ObjectField(n) {
        missing.delete(getNamedType(info.getParentInputType()).name + '.' + n.name.value)
      },
      EnumValue(n) {
        missing.delete(getNamedType(info.getInputType()).name + '.' + n.value)
      },
    }),
  )
  count[doc.definitions[0].operation]++
  return { query, variables }
}
async function expect(q, data, vars = {}, tenant = 'A', path = '/graphql') {
  check(q, vars)
  if (path === '/read') assert.deepEqual(validate(read, parse(q)), [])
  assert.deepEqual(await send(q, vars, tenant, path), { data }, q)
}
function rejected(result) {
  assert.equal(result.data, null)
  assert.ok(result.errors.length > 0)
}
for (const q of [
  '{orderItems_by_id(id:"x"){id}}',
  '{orderItems{internalNote}}',
  '{orderItems(where:{tenant:{eq:"B"}}){id}}',
  '{orderItems(limit:"1"){id}}',
  'mutation{orderItems(id:"x",update:{categoryId:"a"}){id}}',
]) {
  assert.ok(validate(schema, parse(q)).length)
  rejected(await send(q))
}
const one = 'query One($id:ID!){orderItems(id:$id){id unitPrice categoryId category{title}}}'
for (const variables of [{}, { id: null }, { id: ['x'] }]) {
  assert.equal(
    getVariableValues(schema, parse(one).definitions[0].variableDefinitions, variables).errors.length,
    1,
  )
  rejected(await send(one, variables))
}
const x = { id: 'x', unitPrice: 5, categoryId: 'a', category: { title: 'Office' } }
const z = { id: 'z', unitPrice: 3, categoryId: 'b', category: { title: 'Other' } }
for (const [tenant, id, items] of [
  ['A', 'x', [x]],
  ['A', 'z', []],
  ['B', 'z', [z]],
  ['B', 'x', []],
  ['A', 'absent', []],
]) {
  await expect(one, { orderItems: items }, { id }, tenant)
}
const ids = (...values) => values.map((id) => ({ id }))
const list = 'query List { orderItems(orderBy:{id:asc}) { id } }'
for (const path of ['/locked', '/read']) await expect(list, { orderItems: ids('x', 'y') }, {}, 'A', path)
for (const q of [getIntrospectionQuery(), '{orderItems{id}}']) {
  const r = await send(q, {}, 'A', '/locked')
  rejected(r)
  assert.equal(r.errors[0].message, 'unregistered document')
}
const change = 'mutation{orderItems(id:"x",update:{unitPrice:7}){id unitPrice}}'
// validate alone does not reject an operation with no root in graphql-js.
assert.equal(read.getRootType(parse(change).definitions[0].operation), null)
const denied = change.replace('id:"x"', 'id:"z"')
assert.deepEqual(validate(schema, parse(denied)), [])
const blocked = await send(denied, {}, 'B')
rejected(blocked)
assert.equal(blocked.errors[0].message, 'access denied')
rejected(await send(change, {}, 'A', '/read'))
await expect(
  '{categories(id:"a"){id title orderItems(id:"x"){id category(where:{title:{eq:"missing"}}){id}}}}',
  { categories: [{ id: 'a', title: 'Office', orderItems: [{ id: 'x', category: null }] }] },
)
await expect('{orderItems(orderBy:{unitPrice:desc},limit:1,offset:1){id}}', { orderItems: ids('x') })
const columns = check('query @columns{orderItems(id:"x"){id @include(if:true) unitPrice @skip(if:true)}}')
const report = await send(columns.query)
assert.equal(report.errors, undefined)
assert.deepEqual(report.data, { orderItems: ids('x') })
assert.deepEqual(
  report.extensions.columns.map((c) => [c.path, c.role]),
  [['orderItems.id', 'key']],
)
// Derive predicates from the client schema and use fixed, independent row expectations.
const fields = (name) => Object.keys(schema.getType(name).getFields())
const probes = []
function probe(selection, rows) {
  probes.push([selection, rows])
}
for (const [column, value] of [
  ['id', 'a'],
  ['title', 'Office'],
  ['unitPrice', 5],
]) {
  const numeric = column === 'unitPrice'
  const root = numeric ? 'orderItems' : 'categories'
  const type = getNamedType(
    schema.getType(numeric ? 'OrderItemsWhere' : 'CategoriesWhere').getFields()[column].type,
  ).name
  if (column === 'title') assert.equal(type, pg ? 'SimilarTextComparison' : regex ? 'RegexTextComparison' : 'TextComparison')
  const v = JSON.stringify(value)
  const ops = {
    and: '[{eq:' + v + '}]',
    or: '[{eq:' + v + '}]',
    not: '{neq:' + v + '}',
    in: '[' + v + ']',
    notIn: '[' + v + ']',
    isNull: 'false',
    similar: '"O(ff|gg)ice"',
    regex: '"^Off.ce$"',
    iRegex: '"^off.ce$"',
    contains: '"ffi"',
    startsWith: '"Off"',
    endsWith: '"ice"',
    like: '"O%ce"',
    iContains: '"FFI"',
    iStartsWith: '"oFF"',
    iEndsWith: '"ICE"',
    iLike: '"o%CE"',
  }
  for (const op of fields(type)) {
    const arg = ops[op] ?? v
    let match = numeric ? ids('x') : ids('a')
    if (['gt', 'neq', 'notIn', 'distinct'].includes(op)) match = numeric ? ids('y') : []
    if (op === 'lt') match = []
    if (numeric && ['gte', 'isNull'].includes(op)) match = ids('x', 'y')
    probe(`${root}(where:{${column}:{${op}:${arg}}},orderBy:{id:asc}){id}`, match)
  }
}
for (const [root, column, type] of [
  ['categories', 'title', 'CategoriesTextPeer'],
  ['orderItems', 'id', 'OrderItemsTextComparisonFields'],
  ['orderItems', 'unitPrice', 'OrderItemsNumericPeer'],
]) {
  for (const op of fields(type)) {
    if (op === 'via') continue
    const equal = ['eq', 'gte', 'lte', 'like', 'iLike', 'regex', 'iRegex', 'similar'].includes(op)
    probe(
      `${root}(where:{compare:{${column}:{${op}:${column}}}},orderBy:{id:asc}){id}`,
      equal ? (root === 'categories' ? ids('a') : ids('x', 'y')) : [],
    )
  }
}
probe('orderItems(where:{compare:{categoryId:{via:{category:{eq:id}}}}}){id}', ids('x'))
probe(
  'orderItems(where:{and:[{category:{id:{eq:"a"}}}],or:[{compare:{categoryId:{eq:categoryId}}}],not:{unitPrice:{eq:6}}}){id}',
  ids('x'),
)
probe(
  'categories(where:{and:[{orderItems:{id:{eq:"x"}}}],or:[{compare:{id:{eq:id}}}],not:{title:{eq:"Other"}}}){id}',
  ids('a'),
)
probe('orderItems(where:{categoryId:{isNull:true}}){id}', ids('y'))
for (const dir of schema
  .getType('SortDirection')
  .getValues()
  .map((x) => x.name)) {
  const last = dir.endsWith('Last')
  if (dir === 'asc' || dir === 'desc')
    probe('orderItems(orderBy:{id:' + dir + '}){id}', dir === 'asc' ? ids('x', 'y') : ids('y', 'x'))
  else probe('orderItems(orderBy:{categoryId:' + dir + '}){id}', last ? ids('x', 'y') : ids('y', 'x'))
}
for (const [root, key, values] of [
  ['categories', 'id', '"a"'],
  ['categories', 'title', '"Office"'],
  ['orderItems', 'id', '"y","x"'],
  ['orderItems', 'unitPrice', '9,5'],
  ['orderItems', 'categoryId', '"a"'],
]) {
  probe(
    `${root}(orderBy:{${key}List:[${values}]}){id}`,
    root === 'categories' ? ids('a') : key === 'categoryId' ? ids('x', 'y') : ids('y', 'x'),
  )
}
for (const key of fields('CategoriesColumnOrder'))
  probe('orderItems(orderBy:{category:{' + key + ':ascNullsLast}}){id}', ids('x', 'y'))
probe(
  'categories(orderBy:{title:asc},offset:0,limit:1){id orderItems(where:{unitPrice:{gt:0}},orderBy:{id:asc},offset:0,limit:1){id}}',
  [{ id: 'a', orderItems: ids('x') }],
)
for (const [arg, outer, inner] of [
  ['after', '0', 'w'],
  ['before', 'c', 'y'],
]) {
  probe('categories(' + arg + ':"' + outer + '"){orderItems(' + arg + ':"' + inner + '"){id}}', [
    { orderItems: ids('x') },
  ])
  probe('orderItems(' + arg + ':"x"){id}', arg === 'after' ? ids('y') : [])
}
for (const [root, values] of [
  ['categories', { countRows: '1', countTitle: '1', countId: '1' }],
  [
    'orderItems',
    {
      countCategoryId: '1',
      countId: '2',
      countRows: '2',
      countUnitPrice: '2',
      minUnitPrice: '5',
      maxUnitPrice: '9',
      sumUnitPrice: '14',
      aggregate: 14,
    },
  ],
]) {
  for (const [key, value] of Object.entries(values)) {
    const field = key === 'aggregate' ? 'aggregate(expr:{sum:{column:unitPrice}})' : key
    probe(root + '(orderBy:{' + key + ':asc}){' + field + '}', [{ [key]: value }])
  }
}
probe('orderItems(where:{id:{eq:"none"}},orderBy:{avgUnitPrice:asc}){avgUnitPrice}', [{ avgUnitPrice: null }])
const mean = check('{orderItems{avgUnitPrice}}')
const average = await send(mean.query)
assert.equal(average.errors, undefined)
assert.equal(average.data.orderItems.length, 1)
assert.equal(typeof average.data.orderItems[0].avgUnitPrice, 'string')
assert.equal(Number(average.data.orderItems[0].avgUnitPrice), 7)
for (const [fn, n] of [
  ['sum', 14],
  ['avg', 7],
  ['max', 9],
  ['min', 5],
]) {
  probe('orderItems{aggregate(expr:{' + fn + ':{column:unitPrice}})}', [{ aggregate: n }])
}
for (const [fn, n] of [
  ['add', 18],
  ['sub', 10],
  ['mul', 28],
  ['div', 7],
  ['mod', 2],
]) {
  probe('orderItems{aggregate(expr:{sum:{' + fn + ':[{column:unitPrice},{value:2}]}})}', [{ aggregate: n }])
}
probe(
  'orderItems{aggregate(expr:{sum:{case:{arms:[{when:{id:{eq:"x"}},then:{value:2}}],else:{value:1}}}})}',
  [{ aggregate: 3 }],
)
probe('orderItems{aggregate(expr:{sum:{neg:{column:unitPrice}}})}', [{ aggregate: -14 }])
probe('orderItems{aggregate(expr:{count:{coalesce:[{nullIf:[{column:unitPrice},{value:5}]},{value:1}]}})}', [{ aggregate: 2 }])
probe('orderItems{aggregate(expr:{count:{case:{arms:[{when:{unitPrice:{gte:5}},then:{boolean:false}}]}}})}', [{ aggregate: 2 }])
for (const target of casts) {
  const literal = target === 'boolean' ? 'true' : ['timestamp', 'timestamptz', 'date'].includes(target) ? '2026-02-01' : '2'
  const expr = '{cast:{as:' + target + ',expr:{text:"' + literal + '"}}}'
  probe('orderItems{aggregate(expr:{count:{case:{arms:[{when:{unitPrice:{gt:5}},then:' + expr + '}]}}})}', [{ aggregate: 1 }])
}
for (let i = 0; i < probes.length; i += 8) {
  const batch = probes.slice(i, i + 8)
  await expect(
    '{' + batch.map(([q], j) => 'r' + j + ':' + q).join(' ') + '}',
    Object.fromEntries(batch.map(([, rows], j) => ['r' + j, rows])),
  )
}
if (stats) {
  const squares = Number(squareSum)
  for (const [fn, value] of Object.entries({
    varPop: squares / 2,
    varSamp: squares,
    stddevPop: Math.sqrt(squares / 2),
    stddevSamp: Math.sqrt(squares),
  })) {
    const field = fn + 'UnitPrice'
    const { query } = check(
      '{orderItems(orderBy:{' +
        field +
        ':asc}){raw:' +
        field +
        ' aggregate(expr:{' +
        fn +
        ':{column:unitPrice}})}}',
    )
    const { data, errors } = await send(query)
    assert.equal(errors, undefined)
    assert.equal(data.orderItems.length, 1)
    const { raw, aggregate } = data.orderItems[0]
    assert.equal(typeof raw, 'string')
    assert.equal(typeof aggregate, 'number')
    for (const n of [Number(raw), aggregate]) assert.ok(Math.abs(n - value) < 1e-9, query + ' ' + n)
  }
}
for (const [root, expected] of [
  ['categories', ['a']],
  ['orderItems', ['x', 'y']],
]) {
  const q = '{' + root + '(orderBy:{id:asc}){id cursor}}'
  check(q)
  const result = await send(q)
  assert.equal(result.errors, undefined)
  assert.deepEqual(
    result.data[root].map((row) => row.id),
    expected,
  )
  for (const [i, row] of result.data[root].entries()) {
    assert.ok(typeof row.cursor === 'string' && row.cursor.length > 0)
    await expect(
      'query($pos:ID!){' + root + '(after:$pos,orderBy:{id:asc}){id}}',
      { [root]: ids(...expected.slice(i + 1)) },
      { pos: row.cursor },
    )
  }
}

// Check both snapshot updates and follow-mode delivery over real SSE.
const client = createClient({ url: origin + '/graphql', headers: { 'X-Tenant': 'A' }, retryAttempts: 0 })
async function watch(doc, rows, update) {
  const stream = client.iterate(check(doc))
  try {
    for (let i = 0; i < rows.length; i++) {
      if (i) await update()
      const next = await stream.next()
      assert.equal(next.done, false)
      assert.deepEqual(next.value, { data: rows[i] }, doc)
    }
  } finally {
    await stream.return()
  }
}
try {
  for (const [root, id, after, before] of [
    ['categories', 'a', '0', 'c'],
    ['orderItems', 'x', 'w', 'z'],
  ]) {
    for (const args of ['follow:true,after:"' + after + '"', 'before:"' + before + '"', 'offset:0']) {
      await watch(`subscription{${root}(${args},limit:1,orderBy:{id:asc},where:{id:{eq:"${id}"}}){id}}`, [
        { [root]: ids(id) },
      ])
    }
  }
  await watch('subscription{categories(id:"a"){id}}', [{ categories: ids('a') }])
  await watch(
    'subscription{orderItems(id:"x"){id unitPrice}}',
    [5, 7].map((unitPrice) => ({ orderItems: [{ id: 'x', unitPrice }] })),
    () => expect(change, { orderItems: [{ id: 'x', unitPrice: 7 }] }),
  )
} finally {
  await client.dispose()
}
await expect(
  'mutation{orderItems(insert:[{id:"p",unitPrice:2,category:{connect:"a",expected:{title:{eq:"Office"}}}},{id:"q",unitPrice:4}],orderBy:{id:asc}){id}}',
  { orderItems: ids('p', 'q') },
)
await expect('mutation{orderItems(insert:{id:"p",unitPrice:11},onConflict:get){id unitPrice}}', {
  orderItems: [{ id: 'p', unitPrice: 2 }],
})
await expect('mutation{orderItems(upsert:{id:"p",unitPrice:6,category:{connect:"a"}}){id unitPrice}}', {
  orderItems: [{ id: 'p', unitPrice: 6 }],
})
await expect(
  'mutation{orderItems(changes:[{id:"p",expected:{unitPrice:{eq:6}},patch:{unitPrice:8}},{id:"q",patch:{category:{connect:"a",expected:{id:{eq:"a"}}}}}],orderBy:{id:asc}){id categoryId unitPrice}}',
  {
    orderItems: [
      { id: 'p', categoryId: 'a', unitPrice: 8 },
      { id: 'q', categoryId: 'a', unitPrice: 4 },
    ],
  },
)
await expect(
  'mutation{orderItems(insert:{id:"r",unitPrice:2,category:{where:{title:{eq:"Office"}}}}){id categoryId}}',
  { orderItems: [{ id: 'r', categoryId: 'a' }] },
)
await expect('mutation{orderItems(id:"r",update:{category:null}){id categoryId}}', {
  orderItems: [{ id: 'r', categoryId: null }],
})
await expect(
  'mutation{orderItems(id:"r",update:{category:{where:{title:{eq:"Office"}}}}){id categoryId}}',
  { orderItems: [{ id: 'r', categoryId: 'a' }] },
)
await expect('mutation{orderItems(id:"r",delete:true){id categoryId}}', {
  orderItems: [{ id: 'r', categoryId: 'a' }],
})
// A failed relation in the second root must roll back the first update.
const bad =
  'mutation{first:orderItems(id:"x",update:{unitPrice:99}){id} second:orderItems(id:"q",update:{category:{connect:"b"}}){id}}'
assert.deepEqual(validate(schema, parse(bad)), [])
const failure = await send(bad)
rejected(failure)
assert.equal(failure.errors[0].message, 'relation target unavailable')
await expect(
  'mutation{orderItems(where:{id:{in:["p","q"]}},expectedCount:2,delete:true,returnRows:false){id}}',
  { orderItems: [] },
)
await expect(list, { orderItems: ids('x', 'y') })
await expect(one, { orderItems: [{ ...x, unitPrice: 7 }] }, { id: 'x' })
assert.deepEqual([...missing], [])
console.log({ count, probes: probes.length, total })
