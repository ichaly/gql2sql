import assert from 'node:assert/strict'
import { parse, print, separateOperations, validate } from 'graphql'
import { checked, discover, execute, send } from './client.mjs'
import { guide } from './guide.mjs'

const schema = await discover('/graphql')
const tree = await discover('/tree')
const tx = Object.assign(
  {},
  ...guide(schema, 'transactions', 5, (name) => name !== 'Move').map(separateOperations),
)
const [moveTree] = guide(tree, 'transactions', 1, (name) => name === 'Move')
const links = ['AddFolders', 'FileEntries', 'MoveEntries', 'MoveAndReturnNodes']
const { AddFolders, FileEntries, MoveEntries, MoveAndReturnNodes } = Object.assign(
  {},
  ...guide(schema, 'operations', 4, (name) => links.includes(name)).map(separateOperations),
)
const run = (doc, variables) => execute(schema, print(doc), variables)
const rename = await run(tx.RenameFolder)
assert.deepEqual(rename, { entries: [{ title: 'ok', folder: { name: 'done' } }] })
assert.deepEqual(await run(tx.RenameEntries), {
  folders: [{ name: 'work', entries: [{ title: 'ok' }, { title: 'new' }] }],
})
assert.deepEqual(await run(tx.EditVariant), { orders: [{ note: 'first', variants: { title: 'new' } }] })
assert.deepEqual(await run(tx.EditOrders), {
  variants: [{ title: 'last', orders: [{ note: 'first' }, { note: 'done' }] }],
})
assert.deepEqual(await run(tx.RenameChildren), {
  nodes: [
    {
      id: '1',
      name: 'root',
      nodes: [
        { id: '2', name: 'two' },
        { id: '3', name: 'three' },
      ],
    },
  ],
})
assert.deepEqual(await execute(schema, 'mutation{nodes(id:1,update:{name:"original"}){name}}'), {
  nodes: [{ name: 'original' }],
})
assert.deepEqual(await execute(schema, 'mutation{nodes(id:3,update:{name:"old"}){name}}'), {
  nodes: [{ name: 'old' }],
})
const stale = await send(print(tx.RenameChildren))
assert.equal(stale.data, null)
assert.equal(stale.errors.length, 1)
assert.deepEqual(stale.errors[0].extensions.inputPath, ['related', 'nodes', 'changes', 1, 'expected'])
assert.deepEqual(await execute(schema, '{nodes(id:1){name nodes{id name}}}'), {
  nodes: [
    {
      name: 'original',
      nodes: [
        { id: '2', name: 'two' },
        { id: '3', name: 'old' },
      ],
    },
  ],
})
assert.deepEqual(await run(tx.EditBranches), {
  nodes: [
    {
      id: '1',
      name: 'root',
      nodes: [
        { id: '2', name: 'middle', nodes: [{ id: '4', name: 'leaf' }] },
        { id: '3', name: 'middle', nodes: [] },
      ],
    },
  ],
})
assert.deepEqual(await run(tx.EditTree), {
  nodes: [{ name: 'M', parent: { name: 'R' }, nodes: [{ name: 'L' }] }],
})
assert.match(schema.getMutationType().getFields().nodes.description, /parentId 的上级链不能成环/)
const cycle = 'mutation{nodes(id:1,update:{parentId:4,name:"cycle"}){id}}'
checked(schema, cycle)
const rejected = await send(cycle)
assert.equal(rejected.data, null)
assert.deepEqual(rejected.errors.map((e) => e.message), ['invalid ancestor path'])
const direct = 'mutation{nodes(id:4,update:{parentId:1}){id}}'
assert.deepEqual(validate(schema, parse(direct)), [])
assert.ok(validate(tree, parse(direct)).length)
assert.ok((await send(direct, {}, 'A', '/tree')).errors?.length)
const move = print(moveTree)
const vars = { items: [{ id: '4', previous: '2' }], parent: '1' }
assert.deepEqual(await execute(tree, move, vars, 'A', '/tree'), { moveNodes: true })
const retry = await send(move, vars, 'A', '/tree')
assert.equal(retry.data, null)
assert.deepEqual(
  retry.errors.map((e) => [e.path, e.message]),
  [[['moveNodes'], 'operation failed']],
)
assert.deepEqual(await run(MoveAndReturnNodes, { rows: { id: { in: [3, 6] } } }), {
  nodes: [
    { id: '6', parentId: null },
    { id: '3', parentId: '6' },
  ],
})
assert.deepEqual(await run(AddFolders), {
  folders: [
    {
      name: '工作',
      entries: [
        { name: '材料', notes: [{ name: '校对' }, { name: '归档' }] },
        { name: '参考', notes: [] },
      ],
    },
  ],
})
assert.deepEqual(await run(FileEntries), {
  folders: [
    {
      id: '3',
      entries: [
        { id: '10', folderId: '3' },
        { id: '11', folderId: '3' },
      ],
    },
  ],
})
const conflict = { add: ['13'], remove: ['2'] }
checked(schema, print(MoveEntries), conflict)
const denied = await send(print(MoveEntries), conflict)
assert.equal(denied.data, null)
assert.deepEqual(
  denied.errors.map((e) => [e.path, e.message]),
  [[['folders'], 'attachment target unavailable']],
)
assert.deepEqual(await execute(schema, '{folders(id:1){name entries{id}}}'), {
  folders: [{ name: 'work', entries: [{ id: '1' }, { id: '2' }] }],
})
assert.deepEqual(await run(MoveEntries, { add: ['12'], remove: ['2'] }), {
  folders: [
    {
      name: 'done',
      entries: [
        { id: '1', folderId: '1' },
        { id: '12', folderId: '1' },
      ],
    },
  ],
})
