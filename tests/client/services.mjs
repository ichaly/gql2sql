import { guide } from './guide.mjs'
import assert from 'node:assert/strict'
import { parse, validate } from 'graphql'
import { createClient } from 'graphql-sse'
import { checked, discover, send, types, execute } from './client.mjs'

const schema = await discover('/graphql')
guide(schema, 'extensions', 1, (name) => name === 'ping')
const read = await discover('/read')
const off = await discover('/off')
const { taskEvents, pending } = schema.getQueryType().getFields()
const live = schema.getSubscriptionType().getFields().taskEvents
for (const field of [taskEvents, live]) {
  assert.equal(String(field.type), '[TaskEventsItem!]')
  assert.equal(field.args.find((a) => a.name === 'limit').defaultValue, 1)
}
assert.equal(read.getSubscriptionType(), null)
assert.equal(read.getMutationType(), null)
for (const key of ['ping', 'serverHealth', 'serverInfo', 'taskEvents', 'pending', 'tasks'])
  assert.equal(off.getQueryType().getFields()[key], undefined)
const args = { runId: 'ID!', after: 'String', limit: 'Int' }
assert.deepEqual(types(taskEvents.args), args)
assert.deepEqual(types(live.args), { ...args, follow: 'Boolean' })
assert.deepEqual(types(pending.args), { after: 'ID', limit: 'Int' })
assert.equal(String(pending.type), '[PendingItem!]!')
assert.deepEqual(types(schema.getMutationType().getFields().review.args), {
  runId: 'ID!',
  cursor: 'String!',
  allow: 'Boolean!',
})
assert.deepEqual(
  schema
    .getType('HealthStatus')
    .getValues()
    .map((v) => v.name)
    .sort(),
  ['error', 'ok', 'warn'],
)
for (const doc of [
  '{taskEvents{kind}}',
  '{taskEvents(runId:"r3",follow:true){body}}',
  '{pending{owner}}',
  '{serverHealth{checks{error}}}',
  'mutation{review(runId:"r1",allow:true){runId}}',
  '{tasks{id}}',
]) {
  assert.ok(validate(schema, parse(doc)).length, doc)
  assert.ok((await send(doc)).errors?.length)
}
const run = (doc, vars, tenant, path) => execute(path === '/read' ? read : schema, doc, vars, tenant, path)
const info = '{ping serverInfo{version readOnly queryLimit{default max}}}'
const config = { version: 'v1', readOnly: false, queryLimit: { default: 1, max: 4 } }
assert.deepEqual(await run(info), { ping: 'pong', serverInfo: config })
assert.deepEqual(await run(info, {}, 'A', '/read'), {
  ping: 'pong',
  serverInfo: { ...config, readOnly: true },
})
assert.deepEqual(await run(info, {}, 'B'), { ping: 'pong', serverInfo: null })
const probe =
  '{serverHealth{status serviceId releaseId checks{name componentType status responseTimeMs thresholdMs}}}'
assert.deepEqual(await run(probe), {
  serverHealth: { status: 'error', serviceId: null, releaseId: null, checks: null },
})
const { serverHealth } = await run(probe, {}, 'B')
for (const check of serverHealth.checks) {
  assert.ok(Number.isFinite(check.responseTimeMs) && check.responseTimeMs >= 0)
  delete check.responseTimeMs
}
assert.deepEqual(serverHealth, {
  status: 'error',
  serviceId: 'sample',
  releaseId: 'v1',
  checks: [
    { name: 'db', componentType: 'database', status: 'ok', thresholdMs: null },
    { name: 'files', componentType: 'storage', status: 'error', thresholdMs: null },
  ],
})
assert.deepEqual(await run('{serverHealth{checks{name}}}'), { serverHealth: { checks: null } })
const page = 'query($id:ID!,$after:String){taskEvents(runId:$id,after:$after){kind body cursor}}'
const first = await run(page, { id: 'r3' })
const after = first.taskEvents[0].cursor
assert.ok(after)
assert.deepEqual(first, { taskEvents: [{ kind: 'run', body: 'start', cursor: after }] })
assert.deepEqual(await run(page, { id: 'r3' }, 'B'), { taskEvents: [] })
const follow = 'subscription($after:String!){taskEvents(runId:"r3",follow:true,after:$after){kind body}}'
const client = createClient({
  url: process.argv[2] + '/graphql',
  headers: { 'X-Tenant': 'A' },
  retryAttempts: 0,
})
async function replay(after, pages) {
  checked(schema, follow, { after })
  const stream = client.iterate({ query: follow, variables: { after } })
  try {
    for (const taskEvents of pages) assert.deepEqual((await stream.next()).value, { data: { taskEvents } })
    assert.equal((await stream.next()).done, true)
  } finally {
    await stream.return()
  }
}
const action = { kind: 'action', body: 'same' }
const result = { kind: 'result', body: 'done' }
try {
  await replay(after, [[action], [action], [result]])
  const all = await run('{taskEvents(runId:"r3",limit:4){kind body cursor}}')
  const cursors = all.taskEvents.map((e) => e.cursor)
  assert.equal(new Set(cursors).size, 4)
  assert.deepEqual(
    all.taskEvents.map(({ kind, body }) => ({ kind, body })),
    [{ kind: 'run', body: 'start' }, action, action, result],
  )
  await replay(cursors.at(-1), [[]])
} finally {
  await client.dispose()
}
const list = '{pending{runId threadId origin{kind id eventId revision} body cursor}}'
const decide =
  'mutation($id:ID!,$cursor:String!,$allow:Boolean!){review(runId:$id,cursor:$cursor,allow:$allow){runId}}'
async function rejected(doc, vars, tenant, field) {
  checked(schema, doc, vars)
  assert.deepEqual(
    await send(doc, vars, tenant).then(({ data, errors }) => [
      data,
      errors.map(({ message, path }) => [message, path]),
    ]),
    [{ [field]: null }, [['operation failed', [field]]]],
  )
}
await rejected(page, { id: 'r3', after }, 'B', 'taskEvents')
await rejected(page, { id: 'r1', after }, 'A', 'taskEvents')
for (const [tenant, id, allow, label, body, threadId, origin] of [
  ['A', 'r1', true, 'change', 'confirm', 'thread', { kind: 'watch', id: 'w', eventId: 'e', revision: '7' }],
  ['B', 'r2', false, 'other', 'cancel', null, null],
]) {
  const { pending } = await run(list, {}, tenant)
  const cursor = pending[0].cursor
  assert.ok(cursor)
  assert.deepEqual(pending, [{ runId: id, body, threadId, origin, cursor }])
  const events = 'query($id:ID!){taskEvents(runId:$id,limit:4){kind body}}'
  const initial = [
    { kind: 'run', body: label },
    { kind: 'asking', body },
  ]
  const vars = { id, cursor, allow }
  await rejected(decide, vars, tenant === 'A' ? 'B' : 'A', 'review')
  assert.deepEqual(await run(events, { id }, tenant), { taskEvents: initial })
  assert.deepEqual(await run(decide, vars, tenant), { review: { runId: id } })
  await rejected(decide, { ...vars, allow: !allow }, tenant, 'review')
  assert.deepEqual(await run(list, {}, tenant), { pending: [] })
  assert.deepEqual(await run(events, { id }, tenant), {
    taskEvents: [...initial, { kind: allow ? 'approved' : 'denied', body: '' }],
  })
}
