import { guide } from './guide.mjs'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { parse, validate } from 'graphql'
import { checked, discover, send, types, execute } from './client.mjs'

const [, , , data, version, mimeType] = process.argv
const schema = await discover('/graphql')
const direct = await discover('/direct')
const off = await discover('/off')
guide(direct, 'extensions', 1, (name) => name === 'policies')
guide(schema, 'extensions', 1, (name) => name === 'PolicyPage')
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
  const policies = s.getQueryType().getFields().policies
  assert.equal(String(policies.type), '[Policies!]')
  assert.deepEqual(
    types(s.getType('Policies').getFields()),
    s === direct ? fields : { ...fields, cursor: 'String' },
  )
  const examples = Array.from(policies.description.matchAll(/`([^`]+)`/g), (m) => m[1])
  assert.equal(examples.length, s === direct ? 1 : 2)
  samples.set(s, examples)
}
for (const name of ['Policies', 'ReportPart', 'FileOrderBy', 'FileDirection'])
  assert.equal(off.getType(name), undefined)
assert.equal(direct.getType('FileOrderBy'), undefined)
assert.deepEqual(types(direct.getQueryType().getFields().policies.args), { key: 'String!' })
const { policies, reportPart } = schema.getQueryType().getFields()
assert.deepEqual(types(policies.args), {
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
  [off, '/off', ['{policies{key}}']],
  [direct, '/direct', ['{policies{key}}', '{policies(key:"A/one"){cursor}}', '{policies(prefix:"A"){key}}']],
  [
    schema,
    '/graphql',
    ['{policies(orderBy:{key:up}){key}}', '{reportPart(id:1,offset:0){data}}', '{policies{body}}'],
  ],
]) {
  for (const doc of queries) {
    assert.ok(validate(s, parse(doc)).length)
    assert.ok((await send(doc, {}, 'A', path)).errors?.length)
  }
}
const run = (doc, vars, tenant, path) =>
  execute(path === '/direct' ? direct : schema, doc, vars, tenant, path)
const [file] = samples.get(direct)
const [list, indexedFile] = samples.get(schema)
const one = { key: 'A/one', text: 'abc', data, contentType: 'application/octet-stream' }
assert.deepEqual(await run(file, { key: one.key }, 'A', '/direct'), { policies: [one] })
assert.deepEqual(await run(list), {
  policies: [
    { key: one.key, size: 3, contentType: one.contentType, modifiedAt: null },
    { key: 'A/two', size: 1, contentType: one.contentType, modifiedAt: null },
  ],
})
assert.deepEqual(await run(indexedFile, { key: 'A/none' }), { policies: [] })
assert.deepEqual(await run('{policies(key:"A/one"){key cursor}}'), {
  policies: [{ key: one.key, cursor: null }],
})
const page =
  'query($after:String){policies(prefix:"A/",orderBy:{key:asc},limit:1,after:$after){key cursor text @skip(if:true)}}'
const first = await run(page)
const after = first.policies[0].cursor
assert.ok(after)
assert.deepEqual(first, { policies: [{ key: 'A/one', cursor: after }] })
const second = await run(page, { after })
const before = second.policies[0].cursor
assert.ok(before)
assert.deepEqual(second, { policies: [{ key: 'A/two', cursor: before }] })
assert.deepEqual(
  await run('query($before:String!){policies(prefix:"A/",before:$before,limit:1){key}}', { before }),
  { policies: [{ key: one.key }] },
)
assert.deepEqual(await run('{policies{key}}', {}, 'B'), { policies: [{ key: 'B/one' }] })
const hash = (v) => createHash('sha256').update(v).digest('hex')
assert.deepEqual(
  await run(
    '{policies(orderBy:{key:desc}){key url modifiedAt ...Content}} fragment Content on Policies{size contentType data text etag}',
  ),
  {
    policies: [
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
for (const [doc, vars, tenant = 'A', path = '/graphql', field = 'policies'] of [
  [page, { after }, 'B'],
  [file, { key: one.key }, 'B'],
  [file, { key: one.key }, 'B', '/direct'],
  ['query($k:String){policies(key:$k){key}}', {}],
  ['{policies(prefix:null){key}}', {}],
  ['{policies(limit:3){key}}', {}],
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
  '{reports(id:2){id rev} denied:policies(key:"A/one"){key} reportPart(id:2,version:"v2",offset:0){data}}'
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
