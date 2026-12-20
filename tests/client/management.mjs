import { guide } from './guide.mjs'
import assert from 'node:assert/strict'
import { parse, validate } from 'graphql'
import { createClient } from 'graphql-sse'
import { checked, discover, send, execute } from './client.mjs'

const path = '/graphql'
let schema = await discover(path)
const module = 'shop'
const relation = '{items(id:1){label{id}}}'
const document = {
  cacheStore: 'shared',
  revisionSource: 'db',
  cacheTables: ['items'],
  resources: [{ table: 'items', cacheSeconds: 60, joins: [{ name: 'label', column: 'label_id', table: 'labels' }] }],
}
const catalog =
  '{engineNamespace(module:"shop"){module tableCount} engineCatalog(module:"shop",search:"items"){name columns{name} foreignKeys{column table target}}}'
const state = '{engineConfig(module:"shop"){revision loadedRevision publishedRevision}}'
const preview =
  'query($input:EngineAdminPreviewInput!){previewEngineConfig(input:$input){previewId added removed}}'
const save =
  'mutation($input:EngineAdminDraftInput!){saveEngineConfigDraft(input:$input){revision kind actor}}'
const run = (...args) => execute(schema, ...args)
const draft = { input: { module, expectedRevision: '0', document } }
async function revisions(revision, loadedRevision = revision) {
  assert.deepEqual(await run(state), {
    engineConfig: { revision, loadedRevision, publishedRevision: loadedRevision },
  })
}
assert.deepEqual(await run(catalog), {
  engineNamespace: { module, tableCount: 2 },
  engineCatalog: [
    {
      name: 'items',
      columns: [{ name: 'id' }, { name: 'label_id' }, { name: 'secondary_id' }],
      foreignKeys: [{ column: 'secondary_id', table: 'labels', target: 'id' }],
    },
  ],
})
await revisions('0')
const bindings = '{engineConfig(module:"shop"){bindings{cacheStores revisionSources cacheTables}}}'
assert.deepEqual(await run(bindings), {
  engineConfig: { bindings: { cacheStores: ['shared'], revisionSources: ['db'], cacheTables: ['items'] } },
})
for (const override of [
  { tables: ['items'], exclude: ['labels'] },
  { cacheStore: 'unregistered' },
  { revisionSource: 'unregistered' },
  { cacheTables: ['labels'] },
  { resources: [{ table: 'items', cacheSeconds: -1 }] },
]) {
  const args = { input: { module, document: override } }
  checked(schema, preview, args)
  const { data, errors } = await send(preview, args)
  assert.deepEqual(data, { previewEngineConfig: null })
  assert.deepEqual(errors.map((e) => e.path), [['previewEngineConfig']])
}
for (const [doc, vars, fields] of [
  [catalog, {}, ['engineCatalog', 'engineNamespace']],
  [save, draft, ['saveEngineConfigDraft']],
  [state, {}, ['engineConfig']],
  [bindings, {}, ['engineConfig']],
]) {
  checked(schema, doc, vars)
  const { data, errors } = await send(doc, vars, 'B')
  assert.deepEqual(data, Object.fromEntries(fields.map((f) => [f, null])))
  assert.deepEqual(errors.map((e) => e.path[0]).sort(), fields)
  assert.ok(errors.every((e) => e.message === 'configuration access denied'))
}
for (const doc of [
  relation,
  'mutation{saveEngineConfigDraft(input:{module:"shop",document:{}}){revision}}',
  'mutation{saveEngineConfigDraft(input:{module:"shop",expectedRevision:"0",document:{many:[{}]}}){revision}}',
]) {
  assert.ok(validate(schema, parse(doc)).length, doc)
  assert.ok((await send(doc)).errors?.length)
}
const conflict = { module, document: { tables: ['items'], exclude: ['items'] } }
const rejected = await send(save, { input: { ...conflict, expectedRevision: '0' } })
assert.deepEqual(rejected.data, { saveEngineConfigDraft: null })
assert.deepEqual(rejected.errors.map((e) => e.path), [['saveEngineConfigDraft']])
await revisions('0')
const scoped = await run(preview, {
  input: { module, document: { tables: ['items', 'labels'], exclude: ['items.secondary_id'] } },
})
assert.ok(scoped.previewEngineConfig.removed.includes('Items.secondaryId'))
const invalid = {
  input: {
    module,
    document: {
      resources: [{ table: 'items', joins: [{ name: 'label', column: 'missing', table: 'labels' }] }],
    },
  },
}
checked(schema, preview, invalid)
const bad = await send(preview, invalid)
assert.deepEqual(bad.data, { previewEngineConfig: null })
assert.deepEqual(
  bad.errors.map((e) => e.path),
  [['previewEngineConfig']],
)
const client = createClient({ url: process.argv[2] + path, headers: { 'X-Tenant': 'A' }, retryAttempts: 0 })
function stream(doc) {
  checked(schema, doc)
  return client.iterate({ query: doc })
}
const loaded = stream('subscription{engineConfig(module:"shop"){loadedRevision}}')
const events = stream(
  'subscription{engineConfigEvents(module:"shop",first:1){operation revision errorCount}}',
)
async function frame(stream, data) {
  assert.deepEqual((await stream.next()).value, { data })
}
async function apply(doc, expectedRevision, sourceRevision, revision, operation = 'publishEngineConfig') {
  const {
    previewEngineConfig: { previewId, added, removed },
  } = await run(preview, { input: { module, document: doc } })
  assert.ok(previewId)
  assert.ok((doc.resources ? added : removed).includes('Items.label'))
  const query =
    'mutation($input:EngineAdminPublishInput!){' +
    operation +
    '(input:$input){revision sourceRevision kind actor}}'
  assert.deepEqual(await run(query, { input: { module, expectedRevision, sourceRevision, previewId } }), {
    [operation]: { revision, sourceRevision, kind: 'publish', actor: 'editor' },
  })
  schema = await discover(path)
  await revisions(revision)
}
try {
  await frame(loaded, { engineConfig: { loadedRevision: '0' } })
  await frame(events, {
    engineConfigEvents: [{ operation: 'previewEngineConfig', revision: null, errorCount: 1 }],
  })
  assert.deepEqual(await run(save, draft), {
    saveEngineConfigDraft: { actor: 'editor', kind: 'draft', revision: '1' },
  })
  await frame(events, {
    engineConfigEvents: [{ operation: 'saveEngineConfigDraft', revision: '1', errorCount: 0 }],
  })
  await revisions('1', '0')
  const conflict = await send(save, draft)
  assert.deepEqual(conflict.data, { saveEngineConfigDraft: null })
  assert.deepEqual(
    conflict.errors.map(({ message, path, extensions }) => ({ message, path, extensions })),
    [
      {
        message: 'configuration changed',
        path: ['saveEngineConfigDraft'],
        extensions: { code: 'CONFIG_CONFLICT', latestRevision: '1' },
      },
    ],
  )
  await apply(document, '1', '1', '2')
  guide(schema, 'admin', 3)
  guide(schema, 'console', 6)
  await frame(loaded, { engineConfig: { loadedRevision: '2' } })
} finally {
  await loaded.return()
  await events.return()
  await client.dispose()
}
const linked = { items: [{ label: { id: '5' } }] }
assert.deepEqual(await run(relation, {}, 'B'), linked)
assert.deepEqual(await run(save, { input: { module, expectedRevision: '2', document: {} } }), {
  saveEngineConfigDraft: { actor: 'editor', kind: 'draft', revision: '3' },
})
await apply({}, '3', '3', '4')
assert.ok(validate(schema, parse(relation)).length)
assert.ok((await send(relation)).errors?.length)
await apply(document, '4', '2', '5', 'restoreEngineConfig')
assert.deepEqual(await run(relation), linked)
const history =
  '{engineConfigHistory(module:"shop"){revision sourceRevision kind} engineConfigEvents(module:"shop",first:1){operation revision errorCount}}'
assert.deepEqual(await run(history), {
  engineConfigHistory: ['2', '3', null, '1', null].map((sourceRevision, i) => ({
    revision: String(5 - i),
    sourceRevision,
    kind: sourceRevision ? 'publish' : 'draft',
  })),
  engineConfigEvents: [{ operation: 'restoreEngineConfig', revision: '5', errorCount: 0 }],
})
