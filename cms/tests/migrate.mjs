import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { parse, validate } from 'graphql'
import { checked, discover, send, types, execute } from './client.mjs'

const [, , , vendor, target] = process.argv
const schema = await discover('/graphql')
const read = await discover('/read')
const off = await discover('/off')
for (const name of ['SchemaSource', 'SchemaSnapshot', 'SchemaPlan'])
  assert.equal(off.getType(name), undefined)
assert.equal(read.getMutationType(), null)
for (const s of [read, schema]) {
  assert.deepEqual(
    s
      .getType('SchemaSource')
      .getValues()
      .map((x) => x.name),
    ['store'],
  )
  const { schemaSnapshot, schemaDiff } = s.getQueryType().getFields()
  assert.deepEqual(types(schemaSnapshot.args), { source: 'SchemaSource!' })
  assert.deepEqual(types(schemaDiff.args), { source: 'SchemaSource!', version: 'String!' })
  assert.deepEqual(types(s.getType('SchemaSnapshot').getFields()), {
    source: 'String!',
    vendor: 'String!',
    hash: 'String!',
    document: 'String!',
  })
  assert.deepEqual(types(s.getType('SchemaPlan').getFields()), {
    hash: 'String!',
    statements: '[String!]!',
    transactional: 'Boolean!',
    dropsData: 'Boolean!',
  })
}
assert.deepEqual(types(schema.getMutationType().getFields().schemaApply.args), {
  source: 'SchemaSource!',
  version: 'String!',
  hash: 'String!',
})
const snapshot = 'query Snapshot { schemaSnapshot(source: store) { source vendor document hash } }'
const preview =
  'query Preview { schemaDiff(source: store, version: "v2") { hash statements transactional dropsData } }'
const apply =
  'mutation Apply($hash: String!) { schemaApply(source: store, version: "v2", hash: $hash) { hash statements transactional dropsData } }'
for (const doc of [
  '{schemaSnapshot(source:other){hash}}',
  '{schemaDiff(source:store){hash}}',
  'mutation{schemaApply(source:store,version:"v2"){hash}}',
  'mutation{schemaApply(source:store,version:"v2",hash:"x",document:"x"){hash}}',
]) {
  assert.ok(validate(schema, parse(doc)).length)
  assert.ok((await send(doc)).errors?.length)
}
async function checkSnapshot() {
  const { schemaSnapshot: s } = await execute(schema, snapshot)
  assert.equal(s.vendor, vendor)
  assert.equal(s.source, 'store')
  assert.equal(s.hash, createHash('sha256').update(s.document).digest('hex'))
  assert.match(s.document, /authors/)
  assert.doesNotMatch(s.document, /untouched/)
  return s
}
const start = await checkSnapshot()
assert.notEqual(start.hash, target)
const { schemaDiff: plan } = await execute(read, preview, {}, 'B', '/read')
assert.deepEqual(await execute(schema, preview), { schemaDiff: plan })
assert.match(plan.hash, /^[0-9a-f]{64}$/)
assert.equal(plan.dropsData, false)
assert.equal(plan.transactional, vendor !== 'mysql')
assert.ok(plan.statements.length)
assert.match(plan.statements.join(' '), /rating/i)
const vars = { hash: plan.hash }
async function failure(doc, variables, user, key, message) {
  checked(schema, doc, variables)
  const result = await send(doc, variables, user)
  assert.deepEqual(result.data, { [key]: null })
  assert.deepEqual(
    result.errors.map((e) => [e.path, e.message]),
    [[[key], message]],
  )
}
for (const [doc, key] of [
  [snapshot, 'schemaSnapshot'],
  [preview, 'schemaDiff'],
  [apply, 'schemaApply'],
]) {
  await failure(doc, doc === apply ? vars : {}, 'none', key, 'schema operation failed')
}
await failure(apply, vars, 'B', 'schemaApply', 'schema operation failed')
const stale = 'schema preview changed'
await failure(apply, { hash: start.hash }, 'A', 'schemaApply', stale)
const denied = await send(apply, vars, 'A', '/read')
assert.equal(denied.data, null)
assert.deepEqual(
  denied.errors.map((e) => e.message),
  ['Schema is not configured for mutations'],
)
assert.deepEqual(await checkSnapshot(), start)
assert.deepEqual(await execute(schema, apply, vars), { schemaApply: plan })
await failure(apply, vars, 'A', 'schemaApply', stale)
assert.equal((await checkSnapshot()).hash, target)
const { schemaDiff: done } = await execute(schema, preview)
assert.deepEqual(done.statements, [])
assert.equal(done.dropsData, false)
