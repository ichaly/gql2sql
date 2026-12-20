import assert from 'node:assert/strict'
import { validate } from 'graphql'
import { createClient } from 'graphql-sse'
import { discover, execute, send } from './client.mjs'
import { documents, guide } from './guide.mjs'

const schema = await discover('/graphql')
const stats = process.argv[3] === 'true'
const [group, prices, nested, spread, stock, quantities] = documents('stats', 6)
const run = (doc, tenant) => execute(schema, doc.loc.source.body, {}, tenant)
const { products } = await run(group)
assert.equal(products.length, 1)
assert.equal(typeof products[0].avgPrice, 'string')
assert.deepEqual(
  { ...products[0], avgPrice: Number(products[0].avgPrice) },
  { country: 'CN', countId: '2', avgPrice: 15 },
)
assert.deepEqual(await run(prices), { purchases: [{ amount: 50, weighted: 12.5 }] })
assert.deepEqual(await run(nested), { purchases: [{ aggregate: 28 }] })
if (stats) {
  const { purchases } = await run(spread)
  assert.equal(purchases.length, 1)
  assert.ok(Math.abs(purchases[0].spread - Math.sqrt(50)) < 1e-6)
} else {
  assert.ok(validate(schema, spread).length)
  assert.ok((await send(spread.loc.source.body)).errors?.length)
}
assert.deepEqual(await run(stock), { products: [{ countRows: '2', amount: 40 }] })
assert.deepEqual(await run(stock, 'B'), { products: [{ countRows: '1', amount: 792 }] })
assert.deepEqual(await execute(schema, quantities.loc.source.body, { fallback: 1 }), {
  products: [{ amount: 30, known: 2, opposite: -6, odd: 0, converted: 6, named: 2 }],
})
const [labels] = guide(schema, 'extensions', 1, (name) => name === 'products')
assert.deepEqual(await run(labels), {
  products: [
    { name: 'Tea', label: 'Label: Tea' },
    { name: 'Cup', label: 'Label: Cup' },
  ],
})
const [watch] = guide(schema, 'subscriptions', 1)
const client = createClient({
  url: process.argv[2] + '/graphql',
  headers: { 'X-Tenant': 'A' },
  retryAttempts: 0,
})
const stream = client.iterate({ query: watch.loc.source.body })
try {
  assert.deepEqual((await stream.next()).value, {
    data: {
      products: [
        { id: '1', name: 'Tea', stock: 4 },
        { id: '2', name: 'Cup', stock: 2 },
      ],
    },
  })
} finally {
  await stream.return()
  client.dispose()
}
