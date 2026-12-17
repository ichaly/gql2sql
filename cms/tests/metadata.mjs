import assert from 'node:assert/strict'
import { graphqlSync, parse, validate, printSchema, getNamedType, isObjectType } from 'graphql'
import { checked, discover, send } from './client.mjs'

const schema = await discover('/graphql')
const read = await discover('/read')
const off = await discover('/off')
assert.equal(printSchema(await discover('/graphql', 'B')), printSchema(schema))
assert.equal(read.getMutationType(), null)
assert.equal(off.getQueryType().getFields().cms, undefined)
assert.equal(off.getQueryType().getFields().cmsItemPermissions, undefined)
assert.equal(off.getMutationType().getFields().publishPost, undefined)
const { cms, cmsItemPermissions } = schema.getQueryType().getFields()
assert.equal(String(cms.type), '[CmsCollection!]!')
assert.equal(String(cmsItemPermissions.type), 'CmsItemPermissions')
const types = (fields) => Object.fromEntries(Object.values(fields).map((f) => [f.name, String(f.type)]))
assert.deepEqual(types(cmsItemPermissions.args), { collection: 'CmsCollectionName!', id: 'ID!' })
assert.deepEqual(types(cmsItemPermissions.type.getFields()), {
  update: '[String!]!',
  delete: 'Boolean!',
  transitions: '[String!]!',
  memberships: '[String!]!',
})
assert.deepEqual(
  schema
    .getType('CmsCollectionName')
    .getValues()
    .map((v) => v.name),
  ['posts'],
)
const publish = schema.getMutationType().getFields().publishPost
assert.equal(String(publish.type), 'Boolean!')
assert.deepEqual(types(publish.args), { id: 'ID!' })
async function run(doc, vars = {}, tenant = 'A', path = '/graphql') {
  checked(path === '/read' ? read : schema, doc, vars)
  const result = await send(doc, vars, tenant, path)
  assert.equal(result.errors, undefined)
  return result.data
}
// Select every metadata field discovered by the client, including nested descriptors.
function selection(type) {
  return Object.values(type.getFields())
    .map((f) => {
      const child = getNamedType(f.type)
      return isObjectType(child) ? f.name + '{' + selection(child) + '}' : f.name
    })
    .join(' ')
}
const details = '{cms{' + selection(getNamedType(cms.type)) + '}}'
const workflow =
  '{cms{name typeName zh en display stateField editableState publishedValue transitions{name from to zh en} canDelete}}'
const meta = {
  name: 'posts',
  typeName: 'Posts',
  zh: '文章',
  en: 'Posts',
  display: 'postTitle',
  stateField: 'workflowState',
  editableState: 'draft',
  publishedValue: 'live',
  transitions: [],
  canDelete: false,
}
assert.deepEqual(await run(workflow, {}, 'A', '/read'), { cms: [meta] })
assert.deepEqual(await run(workflow, {}, 'B'), { cms: [meta] })
const transition = { name: 'publishPost', from: 'draft', to: 'live', zh: '发布', en: 'Publish' }
assert.deepEqual(await run(workflow), { cms: [{ ...meta, canDelete: true, transitions: [transition] }] })
for (const [tenant, path] of [
  ['A', '/graphql'],
  ['B', '/graphql'],
  ['A', '/read'],
]) {
  const {
    cms: [full],
  } = await run(details, {}, tenant, path)
  const {
    cms: [summary],
  } = await run(workflow, {}, tenant, path)
  for (const key of Object.keys(summary)) assert.deepEqual(full[key], summary[key])
  assert.deepEqual(
    full.fields.filter((f) => f.writable).map((f) => f.name),
    tenant === 'A' && path === '/graphql' ? ['postTitle'] : [],
  )
  assert.deepEqual(full.fields.find((f) => f.name === full.stateField).options, ['draft', 'live'])
}
const rights =
  'query($collection:CmsCollectionName!,$id:ID!){rights:cmsItemPermissions(collection:$collection,id:$id){update delete transitions memberships}}'
const access = async (id, tenant, path) =>
  (await run(rights, { collection: 'posts', id }, tenant, path)).rights
const none = { update: [], delete: false, transitions: [], memberships: [] }
const draft = { ...none, update: ['postTitle'], delete: true, transitions: ['publishPost'] }
assert.deepEqual(await access(1), draft)
assert.deepEqual(await access(1, 'A', '/read'), none)
assert.deepEqual(await access(2), none)
assert.deepEqual(await access(3, 'B'), none)
assert.deepEqual(await access(4), draft)
for (const [id, tenant] of [
  [3, 'A'],
  [1, 'B'],
  [99, 'A'],
])
  assert.equal(await access(id, tenant), null)
const fields = '{cms{fields{name readable writable}}}'
for (const tenant of ['A', 'B', 'A']) {
  const names =
    tenant === 'A'
      ? ['id', 'postTitle', 'workflowState', 'privateNote']
      : ['id', 'postTitle', 'workflowState']
  assert.deepEqual(await run(fields, {}, tenant), {
    cms: [
      {
        fields: names.map((name) => ({
          name,
          readable: true,
          writable: name === 'postTitle' && tenant === 'A',
        })),
      },
    ],
  })
}
const edit = 'mutation($id:ID!){posts(id:$id,update:{postTitle:"edited"}){id postTitle}}'
const step = 'mutation($id:ID!){publishPost(id:$id)}'
const remove = 'mutation($id:ID!){posts(id:$id,delete:true){id}}'
const rollback = 'mutation{first:posts(id:1,update:{postTitle:"rolled"}){id} second:publishPost(id:2)}'
// graphql-js detects a missing operation root during execution.
const unavailable = 'mutation{publishPost(id:1)}'
const unsupported = graphqlSync({ schema: read, source: unavailable })
assert.match(unsupported.errors[0].message, /not configured to execute mutation/i)
const readFailure = await send(unavailable, {}, 'A', '/read')
assert.deepEqual(readFailure, {
  data: null,
  errors: [{ message: 'mutation blocked on read-only data source', locations: [] }],
})
const denied = '{posts(id:3){id privateNote}}'
for (const [s, path, docs] of [
  [off, '/off', [workflow, 'mutation{publishPost(id:1)}']],
  [
    schema,
    '/graphql',
    [
      '{cmsItemPermissions(collection:app_posts,id:1){delete}}',
      '{cmsItemPermissions(collection:posts){update}}',
      'mutation{posts(id:1,update:{workflowState:"live"}){id}}',
      '{posts{id tenant}}',
    ],
  ],
]) {
  for (const doc of docs) {
    assert.ok(validate(s, parse(doc)).length, path + doc)
    assert.ok((await send(doc, {}, 'A', path)).errors?.length)
  }
}
async function rejected(doc, vars, tenant, field, message) {
  checked(schema, doc, vars)
  const result = await send(doc, vars, tenant)
  assert.equal(result.data, null)
  assert.deepEqual(
    result.errors.map(({ message, path }) => [message, path]),
    [[message, [field]]],
  )
}
await rejected(denied, {}, 'B', 'posts', 'access denied')
for (const doc of [edit, step, remove])
  await rejected(doc, { id: 3 }, 'B', doc === step ? 'publishPost' : 'posts', 'access denied')
await rejected(rollback, {}, 'A', 'second', 'operation failed')
const post = '{posts(id:1){id postTitle workflowState}}'
assert.deepEqual(await run(post), { posts: [{ id: '1', postTitle: 'first', workflowState: 'draft' }] })
assert.deepEqual(await run(edit, { id: 1 }), { posts: [{ id: '1', postTitle: 'edited' }] })
assert.deepEqual(await run(step, { id: 1 }), { publishPost: true })
assert.deepEqual(await access(1), none)
await rejected(step, { id: 1 }, 'A', 'publishPost', 'operation failed')
for (const doc of [edit, remove]) {
  for (const id of [1, 3]) assert.deepEqual(await run(doc, { id }), { posts: [] })
}
assert.deepEqual(await run(remove, { id: 4 }), { posts: [{ id: '4' }] })
assert.equal(await access(4), null)
assert.deepEqual(await run(post), { posts: [{ id: '1', postTitle: 'edited', workflowState: 'live' }] })
