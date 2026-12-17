import { guide } from './guide.mjs'
import assert from 'node:assert/strict'
import { parse, validate } from 'graphql'
import { createClient } from 'graphql-sse'
import { checked, discover, send, execute } from './client.mjs'

const schema = await discover('/graphql')
guide(schema, 'extensions', 1, (name) => name === 'CreateWidget')
const labels = schema.getQueryType().getFields().labels
assert.equal(String(labels.type), '[ApiLabels!]')
assert.equal(String(schema.getType('ApiLabels').getFields().fullName.type), 'String!')
assert.equal(String(schema.getType('ApiLabels').getFields().display.type), 'Boolean')
const widget = schema.getType('ExternalMutationCreateWidget').getFields().data
assert.equal(String(widget.type), 'ExternalMutationCreateWidgetData!')
assert.equal(String(widget.type.ofType.getFields().id.type), 'String!')
const owner = schema.getType('Users').getFields().live.type.getFields().owner.type
assert.equal(String(owner.getFields().badges.type), '[String!]')
assert.equal(String(owner.getFields().userName.type), 'String')
const off = await discover('/off')
const read = await discover('/read')
for (const s of [off, read]) assert.equal(s.getMutationType()?.getFields().createWidget, undefined)
assert.equal(off.getQueryType().getFields().labels, undefined)
assert.equal(off.getType('Users').getFields().live, undefined)
const query = `{users(id:${process.argv[3]}){id live{owner{userName badges} members{userName active}}} magentoVersion{value}}`
checked(read, query)
assert.deepEqual(await send(query, {}, 'A', '/read'), {
  data: {
    users: [
      {
        id: process.argv[3],
        live: {
          owner: { userName: 'Ana', badges: ['author', 'editor'] },
          members: [
            { userName: 'Bo', active: false },
            { userName: 'Ana', active: null },
          ],
        },
      },
    ],
    magentoVersion: { value: 'Magento/2.4 (Community)' },
  },
})
for (const doc of [
  '{labels{fullName}}',
  '{labels(key:"a",maxItems:2){display}}',
  '{labels(key:"a"){ignored}}',
  '{users{live{owner{privateNote}}}}',
  'mutation{createWidget(body:{id:"x",name:"A"}){statusCode}}',
  'mutation{createWidget(body:{}){statusCode}}',
  'mutation{createWidget(body:{name:"A"}){data{hidden}}}',
  'mutation{deleteWidget(id:"a"){data}}',
]) {
  assert.ok(validate(schema, parse(doc)).length)
  assert.ok((await send(doc)).errors?.length)
}
const base = 'key:"a/b",orderBy:{fullName:asc},limit:1'

const first = await execute(schema, `{labels(${base}){fullName display cursor}}`)
const cursor = first.labels[0].cursor
assert.ok(cursor)
assert.deepEqual(first, { labels: [{ fullName: 'A', display: false, cursor }] })
assert.deepEqual(
  await execute(
    schema,
    `query($p:String!){labels(${base},after:$p){fullName display} total:labels(key:"a/b"){countRows countDisplay}}`,
    { p: cursor },
  ),
  { labels: [{ fullName: 'B', display: null }], total: [{ countRows: '2', countDisplay: '1' }] },
)
const streamClient = createClient({
  url: process.argv[2] + '/graphql',
  headers: { 'X-Tenant': 'A' },
  retryAttempts: 0,
})
const [audit, alerts, totals, tail, users] = guide(schema, 'extensions', 5, (name) =>
  ['auditLogs', 'FilterAlerts', 'Totals', 'Tail', 'users'].includes(name),
).map((doc) => doc.loc.source.body)
assert.deepEqual(await execute(read, users, {}, 'A', '/read'), {
  users: [{ id: process.argv[3], live: null }],
})
assert.deepEqual(await execute(schema, audit), { auditLogs: [{ entry: '1', id: '1', what: 'edit' }] })
assert.deepEqual(await execute(schema, alerts, { severity: 'high', minimum: 4 }), {
  alerts: [{ id: 'a', severity: 'high', warningCount: 5 }],
})
assert.deepEqual(await execute(schema, totals), {
  gjManagedItem: [{ countRows: '2', countId: '2', countTitle: '2' }],
})
const firstItem = await execute(schema, '{gjManagedItem(limit:1,orderBy:{rank:asc}){id cursor}}')
const last = firstItem.gjManagedItem[0].cursor
assert.ok(last)
assert.deepEqual(firstItem, { gjManagedItem: [{ id: 'a', cursor: last }] })
checked(schema, tail, { last })
const items = streamClient.iterate({ query: tail, variables: { last } })
try {
  const seen = new Set([last])
  for (const [id, rank] of [
    ['b', 2],
    ['c', 3],
  ]) {
    const { value } = await items.next()
    const cursor = value.data.gjManagedItem[0].cursor
    assert.ok(cursor && !seen.has(cursor))
    seen.add(cursor)
    assert.deepEqual(value, { data: { gjManagedItem: [{ id, rank, cursor }] } })
  }
} finally {
  await items.return()
}
const doc = `subscription{labels(${base},follow:true){fullName}}`
checked(schema, doc)
const stream = streamClient.iterate({ query: doc })
try {
  for (const fullName of ['A', 'B'])
    assert.deepEqual((await stream.next()).value, { data: { labels: [{ fullName }] } })
} finally {
  await stream.return()
  await streamClient.dispose()
}
const remove = 'deleteWidget(id:"a/b"){operationId statusCode requestId}'
for (const [actor, query, field, message = 'operation failed'] of [
  ['blocked', '{labels(key:"a/b"){fullName}}', 'labels'],
  ['held', `mutation{${remove}}`, null, 'mutation requires approval'],
  ['blocked', `mutation{${remove}}`, 'deleteWidget'],
  [
    'A',
    `mutation{a:${remove} b:${remove}}`,
    null,
    'external mutation must execute alone outside SQL transactions',
  ],
  ['A', 'mutation{createWidget(body:{name:""}){statusCode}}', 'createWidget'],
]) {
  checked(schema, query)
  const result = await send(query, {}, actor)
  assert.deepEqual(result.data, field ? { [field]: null } : null)
  assert.deepEqual(
    result.errors.map(({ message, path }) => [message, path]),
    [[message, field ? [field] : undefined]],
  )
}
const ids = new Set()
for (const [operationId, statusCode] of [
  ['createWidget', 201],
  ['replaceWidget', 200],
  ['patchWidget', 202],
  ['deleteWidget', 204],
]) {
  const create = statusCode === 201
  const input = create ? 'dryRun:false,body:$body' : 'id:"a/b",body:{name:"A"}'
  const vars = create
    ? { body: { name: 'A', enabled: false, extraItems: [{ sortKey: 0, noteText: null }, {}] } }
    : {}
  const query =
    statusCode === 204
      ? `mutation{${remove}}`
      : `mutation${create ? '($body:ExternalMutationCreateWidgetInput!)' : ''}{${operationId}(${input}){operationId statusCode requestId data{id name enabled}}}`
  const data = await execute(schema, query, vars)
  const requestId = data[operationId].requestId
  assert.ok(requestId)
  ids.add(requestId)
  const expected = { operationId, statusCode, requestId }
  if (statusCode !== 204) expected.data = { id: 'a/b', name: 'A', enabled: null }
  assert.deepEqual(data, { [operationId]: expected })
}
assert.equal(ids.size, 4)
