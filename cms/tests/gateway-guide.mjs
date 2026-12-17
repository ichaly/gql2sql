import assert from 'node:assert/strict'
import { print, separateOperations } from 'graphql'
import { guide } from './guide.mjs'
import { discover, execute } from './client.mjs'

const name = process.argv[3]
const schema = await discover('/graphql')
const [doc] = guide(schema, 'gateway', 1, (op) => op === name)
const run = (variables, op = name) => execute(schema, print(separateOperations(doc)[op]), variables)
switch (name) {
  case 'Discover': {
    const {
      _service: { sdl },
    } = await run()
    for (const type of ['Users', 'Products']) assert.ok(sdl.includes('type ' + type + ' @key(fields: "id")'))
    const user = { __typename: 'Users', id: '1' }
    const product = { __typename: 'Products', id: '3' }
    assert.deepEqual(
      await run({ refs: [user, product, { ...user, id: '2' }, user, { ...product, id: '9' }] }, 'Entities'),
      {
        _entities: [
          { ...user, name: 'users-A' },
          { ...product, name: 'products-C' },
          null,
          { ...user, name: 'users-A' },
          null,
        ],
      },
    )
    break
  }
  case 'Find':
    assert.deepEqual(await run({ term: 'orchard' }), {
      orders: [{ customer: { id: '10' } }, { customer: { id: '10' } }, { customer: null }],
    })
    break
  case 'Dashboard':
    assert.deepEqual(await run({ pattern: { regex: '^User 1$' }, literal: { eq: 'CREATE' } }), {
      users: [{ id: '1' }],
      auditLogs: [{ id: '1' }],
    })
    break
  case 'PeakMonth':
    assert.deepEqual(await run(), {
      customers: [
        { id: '10', peak: [{ month: '2024-03', sumAmount: '7', countRows: '1' }] },
        { id: '11', peak: [{ month: '2024-03', sumAmount: '9', countRows: '2' }] },
        { id: '12', peak: [] },
      ],
    })
    break
  case 'ResolveAndNote':
    assert.deepEqual(await run(), { tickets: [{ id: '1', status: 'resolved' }], notes: [{ id: '2' }] })
    break
  default:
    assert.fail(name)
}
