import assert from 'node:assert/strict'
import { print, separateOperations } from 'graphql'
import { createClient } from 'graphql-sse'
import { checked, discover, execute } from './client.mjs'
import { guide } from './guide.mjs'

const [, , origin, name, expected] = process.argv
const schema = await discover('/graphql')
const [doc, latest] = guide(
  schema,
  'extensions',
  name === 'Watch' ? 2 : 1,
  (op) => op === name || (name === 'Watch' && op === 'LatestWatchEvents'),
)
const operations = separateOperations(doc)
const run = (variables) => execute(schema, print(operations[name]), variables)
if (name === 'Review') {
  assert.deepEqual(await run({ id: 'orders', decision: 'approve', hash: expected }), {
    reviewWatchAction: [{ id: 'orders', actionHash: expected, approvedHash: expected, rejectedHash: null }],
  })
} else if (name === 'ReviewFlow') {
  assert.deepEqual(await run({ id: 'orders', decision: 'approve', hash: 'flow1' }), {
    reviewFlow: [
      {
        id: 'orders',
        approvedFlowHash: 'flow1',
        rejectedFlowHash: null,
        approvedHash: null,
        flowPreview: expected,
      },
    ],
  })
} else {
  const client = createClient({ url: origin + '/graphql', headers: { 'X-Tenant': 'A' }, retryAttempts: 0 })
  async function subscribe(operation, variables, check) {
    const query = print(operations[operation])
    checked(schema, query, variables)
    const stream = client.iterate({ query, variables })
    try {
      return await check(async () => (await stream.next()).value)
    } finally {
      await stream.return()
    }
  }
  try {
    if (name === 'Watch') {
      assert.deepEqual(await execute(schema, latest.loc.source.body, { since: '200' }), {
        watchEvents: [
          { id: 'evt_209', watchId: 'orders' },
          { id: 'boundary', watchId: 'news' },
        ],
      })
      let pos
      for (const [id, createdAt] of [
        ['expired', '199'],
        ['boundary', '200'],
      ]) {
        pos = await subscribe('Watch', { watch: 'news', pos }, async (next) => {
          const result = await next()
          const cursor = result.data.watchEvents[0].cursor
          assert.ok(cursor && cursor !== pos)
          assert.deepEqual(result, { data: { watchEvents: [{ id, watchId: 'news', createdAt, cursor }] } })
          return cursor
        })
      }
    } else {
      assert.equal(name, 'Snooze')
      await subscribe('Badge', {}, async (next) => {
        const badge = async (countRows) =>
          assert.deepEqual(await next(), { data: { watchEvents: [{ countRows }] } })
        await badge('1')
        for (const until of [String(Date.now() + 60000), null]) {
          assert.deepEqual(await run({ id: 'visible', until }), {
            watchEvents: [{ id: 'visible', seen: false, snoozedUntil: until }],
          })
          await badge(until ? '0' : '1')
        }
      })
    }
  } finally {
    await client.dispose()
  }
}
