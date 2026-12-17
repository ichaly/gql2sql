import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { parse, validate } from 'graphql'
import { checked, discover, send } from './client.mjs'

const [, , , data, version, mimeType] = process.argv
const schema = await discover('/graphql')
const direct = await discover('/direct')
const off = await discover('/off')
const types = (fields) => Object.fromEntries(Object.values(fields).map((f) => [f.name, String(f.type)]))
const fields = {
  key: 'String!',
  size: 'Int!',
  contentType: 'String!',
  modifiedAt: 'String',
  url: 'String',
  text: 'String',
  data: 'String',
  etag: 'String',
}
const samples = new Map()
for (const s of [direct, schema]) {
  const docs = s.getQueryType().getFields().docs
  assert.equal(String(docs.type), '[Docs!]')
  assert.deepEqual(
    types(s.getType('Docs').getFields()),
    s === direct ? fields : { ...fields, cursor: 'String' },
  )
  const examples = Array.from(docs.description.matchAll(/`([^`]+)`/g), (m) => m[1])
  assert.equal(examples.length, s === direct ? 1 : 2)
  samples.set(s, examples)
}
for (const name of ['Docs', 'ReportPart', 'FileOrderBy', 'FileDirection'])
  assert.equal(off.getType(name), undefined)
assert.equal(direct.getType('FileOrderBy'), undefined)
assert.deepEqual(types(direct.getQueryType().getFields().docs.args), { key: 'String!' })
const { docs, reportPart } = schema.getQueryType().getFields()
assert.deepEqual(types(docs.args), {
  key: 'String',
  prefix: 'String',
  orderBy: 'FileOrderBy',
  limit: 'Int',
  after: 'String',
  before: 'String',
})
assert.deepEqual(types(schema.getType('FileOrderBy').getFields()), { key: 'FileDirection!' })
assert.deepEqual(
  schema
    .getType('FileDirection')
    .getValues()
    .map((v) => v.name)
    .sort(),
  ['asc', 'desc'],
)
assert.equal(String(reportPart.type), 'ReportPart')
assert.deepEqual(types(reportPart.args), { id: 'ID!', version: 'String!', offset: 'Int!' })
assert.deepEqual(types(reportPart.type.getFields()), {
  data: 'String!',
  size: 'Int!',
  mimeType: 'String!',
  nextOffset: 'Int!',
})
for (const [s, path, queries] of [
  [off, '/off', ['{docs{key}}']],
  [direct, '/direct', ['{docs{key}}', '{docs(key:"A/one"){cursor}}', '{docs(prefix:"A"){key}}']],
  [
    schema,
    '/graphql',
    ['{docs(orderBy:{key:up}){key}}', '{reportPart(id:1,offset:0){data}}', '{docs{body}}'],
  ],
]) {
  for (const doc of queries) {
    assert.ok(validate(s, parse(doc)).length)
    assert.ok((await send(doc, {}, 'A', path)).errors?.length)
  }
}
async function run(query, vars = {}, tenant = 'A', path = '/graphql') {
  checked(path === '/direct' ? direct : schema, query, vars)
  const result = await send(query, vars, tenant, path)
  assert.equal(result.errors, undefined)
  return result.data
}
const [file] = samples.get(direct)
const [list, indexedFile] = samples.get(schema)
const one = { key: 'A/one', text: 'abc', data, contentType: 'application/octet-stream' }
assert.deepEqual(await run(file, { key: one.key }, 'A', '/direct'), { docs: [one] })
assert.deepEqual(await run(list), {
  docs: [
    { key: one.key, size: 3, contentType: one.contentType, modifiedAt: null },
    { key: 'A/two', size: 1, contentType: one.contentType, modifiedAt: null },
  ],
})
assert.deepEqual(await run(indexedFile, { key: 'A/none' }), { docs: [] })
assert.deepEqual(await run('{docs(key:"A/one"){key cursor}}'), { docs: [{ key: one.key, cursor: null }] })
const page =
  'query($after:String){docs(prefix:"A/",orderBy:{key:asc},limit:1,after:$after){key cursor text @skip(if:true)}}'
const first = await run(page)
const after = first.docs[0].cursor
assert.ok(after)
assert.deepEqual(first, { docs: [{ key: 'A/one', cursor: after }] })
const second = await run(page, { after })
const before = second.docs[0].cursor
assert.ok(before)
assert.deepEqual(second, { docs: [{ key: 'A/two', cursor: before }] })
assert.deepEqual(
  await run('query($before:String!){docs(prefix:"A/",before:$before,limit:1){key}}', { before }),
  { docs: [{ key: one.key }] },
)
assert.deepEqual(await run('{docs{key}}', {}, 'B'), { docs: [{ key: 'B/one' }] })
const hash = (v) => createHash('sha256').update(v).digest('hex')
assert.deepEqual(
  await run(
    '{docs(orderBy:{key:desc}){key url modifiedAt ...Content}} fragment Content on Docs{size contentType data text etag}',
  ),
  {
    docs: [
      {
        ...one,
        key: 'A/two',
        url: '/A/two',
        modifiedAt: null,
        size: 1,
        data: '/w==',
        text: null,
        etag: hash(Buffer.from([255])),
      },
      { ...one, url: '/A/one', modifiedAt: null, size: 3, etag: hash('abc') },
    ],
  },
)
const range =
  'query($version:String!,$offset:Int!){reportPart(id:1,version:$version,offset:$offset){data size mimeType nextOffset}}'
assert.deepEqual(await run(range, { version, offset: 0 }), {
  reportPart: { data, size: 3, mimeType, nextOffset: 3 },
})
for (const [tenant, rev] of [
  ['A', 'V1'],
  ['A', 'v2'],
  ['B', version],
])
  assert.deepEqual(await run(range, { version: rev, offset: 0 }, tenant), { reportPart: null })
for (const [doc, vars, tenant = 'A', path = '/graphql', field = 'docs'] of [
  [page, { after }, 'B'],
  [file, { key: one.key }, 'B'],
  [file, { key: one.key }, 'B', '/direct'],
  ['query($k:String){docs(key:$k){key}}', {}],
  ['{docs(prefix:null){key}}', {}],
  ['{docs(limit:3){key}}', {}],
  [range, { version, offset: 1 }, 'A', '/graphql', 'reportPart'],
]) {
  checked(path === '/direct' ? direct : schema, doc, vars)
  const result = await send(doc, vars, tenant, path)
  assert.deepEqual(result.data, { [field]: null })
  assert.deepEqual(
    result.errors.map(({ message, path }) => [message, path]),
    [['operation failed', [field]]],
  )
}

const mixed =
  '{reports(id:2){id rev} denied:docs(key:"A/one"){key} reportPart(id:2,version:"v2",offset:0){data}}'
checked(schema, mixed)
const result = await send(mixed, {}, 'B')
assert.deepEqual(result.data, {
  reports: [{ id: '2', rev: 'v2' }],
  denied: null,
  reportPart: { data: 'eHl6' },
})
assert.deepEqual(
  result.errors.map(({ message, path }) => [message, path]),
  [['operation failed', ['denied']]],
)
