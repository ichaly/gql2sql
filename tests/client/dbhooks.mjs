import assert from 'node:assert/strict'
import { guide } from './guide.mjs'
import { parse, print, validate } from 'graphql'
import { discover, execute } from './client.mjs'

const schema = await discover()
const field = schema.getMutationType().getFields().notes
const args = Object.fromEntries(field.args.map(a => [a.name, a.type.toString()]))
assert.equal(args.expectedVersion, 'Int')
assert.equal(args.changes, '[NotesChange!]')
assert.equal(schema.getType('NotesChange').getFields().expectedVersion.type.toString(), 'Int!')
for (const key of ['restore', 'purge', 'upsert', 'where', 'onConflict', 'expectedCount']) {
  assert.equal(args[key], undefined)
}
for (const bad of [
  'changes:[{id:1,patch:{title:"bad"}}]',
  'insert:{title:"x",createBy:"other"}',
  'id:1,update:{revision:9}',
  'id:1,update:{removedAt:null}',
  'id:1,update:{title:"x"},expectedVersion:"1"',
]) {
  assert.ok(validate(schema, parse(`mutation{notes(${bad}){id}}`)).length)
}
const maintenance = new Set(['RestoreNote', 'ArchiveAgain', 'PurgeNote'])
const examples = guide(schema, 'dbhooks', 5, name => !maintenance.has(name))
for (const [i, doc] of examples.slice(0, 3).entries()) {
  assert.deepEqual(await execute(schema, print(doc)), {
    notes: [{ revision: [1, 2, 2][i], createBy: 'client' }],
  })
}
assert.deepEqual(await execute(schema, '{notes(id:1){title}}'), { notes: [] })

assert.deepEqual(await execute(schema, print(examples[3])), {
  notes: [{ id: 2, revision: 1 }, { id: 3, revision: 1 }],
})
assert.deepEqual(await execute(schema, print(examples[4])), {
  notes: [{ id: 2, title: '甲稿', revision: 2 }, { id: 3, title: '乙稿', revision: 2 }],
})

const path = '/maintenance'
const admin = await discover(path)
const actions = guide(admin, 'dbhooks', 3, name => maintenance.has(name))
const expected = [[{ title: '定稿', revision: 4 }], [{ revision: 4 }], []]
for (const [i, doc] of actions.entries()) {
  assert.deepEqual(await execute(admin, print(doc), {}, 'A', path), { notes: expected[i] })
}
assert.deepEqual(await execute(schema, '{notes(id:1){title}}'), { notes: [] })
