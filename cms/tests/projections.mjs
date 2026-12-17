import assert from 'node:assert/strict'
import { print, separateOperations } from 'graphql'
import { discover, execute, send } from './client.mjs'
import { guide } from './guide.mjs'

const schema = await discover('/graphql')
const names = [
  'RankReadings',
  'PeriodReadings',
  'FeedSubjects',
  'CategoryCounts',
  'ReplaceCounts',
  'ProductLabels',
]
const docs = guide(schema, 'operations', names.length, (name) => names.includes(name))
const op = Object.assign({}, ...docs.map(separateOperations))
const run = (doc, vars) => execute(schema, print(doc), vars)
const means = process.argv.slice(3)
assert.deepEqual(means.map(Number), [4, 6, 6, 8])
assert.deepEqual(await run(op.RankReadings), {
  readings: [
    { id: '1', reading: 4, position: '4', movingAvg: means[0] },
    { id: '2', reading: 8, position: '2', movingAvg: means[1] },
    { id: '3', reading: 6, position: '3', movingAvg: means[2] },
    { id: '4', reading: 10, position: '1', movingAvg: means[3] },
  ],
})
assert.deepEqual(await run(op.PeriodReadings), {
  readings: [
    { sensor: 1, stamp: 1, sumReading: '12', periodRank: '1', cumulative: '12' },
    { sensor: 1, stamp: 2, sumReading: '6', periodRank: '3', cumulative: '18' },
    { sensor: 1, stamp: 3, sumReading: '10', periodRank: '2', cumulative: '28' },
  ],
})
assert.deepEqual(await run(op.FeedSubjects), {
  feed: [{ subject: { __typename: 'Products' } }, { subject: { __typename: 'Categories' } }],
})
assert.deepEqual(await run(op.ProductLabels), {
  products: [{ labels: [{ id: '9' }] }],
  labels: [{ products: [{ id: '2' }, { id: '1' }], total: [{ countRows: '2' }] }],
})
const category = { name: 'Books' }
const start = {
  profiles: [
    {
      id: '1',
      categoryCounts: [
        { amount: 3, category },
        { amount: 6, category: null },
      ],
      totals: [{ countRows: '2', sumAmount: '9' }],
    },
  ],
}
assert.deepEqual(await run(op.CategoryCounts), start)
const failed = await send(print(op.ReplaceCounts), {
  rows: [
    { categoryId: 1, amount: 4 },
    { categoryId: 2, amount: 2 },
  ],
})
assert.equal(failed.data, null)
assert.deepEqual(
  failed.errors.map((e) => [e.path, e.message]),
  [[['profiles'], 'relation target unavailable']],
)
assert.deepEqual(await run(op.CategoryCounts), start)
const rows = [
  { categoryId: 1, amount: 4 },
  { categoryId: 1, amount: 2 },
]
assert.deepEqual(await run(op.ReplaceCounts, { rows }), {
  profiles: [
    {
      categoryCounts: [
        { amount: 4, category },
        { amount: 2, category },
      ],
    },
  ],
})
