import assert from 'node:assert/strict'
import { parse, validate } from 'graphql'
import { createClient } from 'graphql-sse'
import { checked, discover, send } from './client.mjs'

const schema = await discover('/graphql')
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
async function execute(doc, vars = {}) {
  checked(schema, doc, vars)
  const { data, errors } = await send(doc, vars)
  assert.equal(errors, undefined)
  return data
}
const first = await execute(`{labels(${base}){fullName display cursor}}`)
const cursor = first.labels[0].cursor
assert.ok(cursor)
assert.deepEqual(first, { labels: [{ fullName: 'A', display: false, cursor }] })
assert.deepEqual(
  await execute(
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
  const data = await execute(query, vars)
  const requestId = data[operationId].requestId
  assert.ok(requestId)
  ids.add(requestId)
  const expected = { operationId, statusCode, requestId }
  if (statusCode !== 204) expected.data = { id: 'a/b', name: 'A', enabled: null }
  assert.deepEqual(data, { [operationId]: expected })
}
assert.equal(ids.size, 4)
