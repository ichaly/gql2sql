import assert from 'node:assert/strict'
import { print, separateOperations, validate } from 'graphql'
import { checked, discover, execute, send } from './client.mjs'
import { documents, guide } from './guide.mjs'

const schema = await discover('/graphql')
const [roles, first, batch, priority] = guide(schema, 'many', 4)
const names = [
  'Show',
  'LiteralPrefix',
  'Match',
  'CompareOffers',
  'TaggedProducts',
  'Variant',
  'PinnedVisits',
  'TeamVisits',
  'PriceVariation',
  'DistinctPrices',
  'Indicators',
  'VisitReport',
  'Tree',
  'ByDescendant',
  'Submit',
  'Rename',
  'Reprice',
  'AddProducts',
  'AdjustStock',
  'GetProduct',
  'AddContact',
  'MoveProduct',
  'Create',
  'Docs',
  'Recover',
]
const operations = documents('operations', names.length, (name) => names.includes(name))
const op = Object.assign({}, ...operations.map(separateOperations))
const run = (doc, vars, tenant) => execute(schema, print(doc), vars, tenant)
const [product] = guide(schema, 'cache', 1)
for (const [id, name] of [['1', 'tea'], ['2', 'tea_one']]) {
  assert.deepEqual(await run(product, { id }), { products: [{ id, name }] })
  assert.deepEqual(await run(product, { id }, 'B'), { products: [] })
}
const stats = process.argv[3] === 'true',
  regex = process.argv[4] === 'true'
for (const doc of operations) {
  const name = doc.definitions[0].name.value
  if ((name === 'Match' && !regex) || (name === 'PriceVariation' && !stats)) {
    assert.ok(validate(schema, doc).length)
    assert.ok((await send(print(doc), { pattern: '^tea' })).errors?.length)
  } else assert.deepEqual(validate(schema, doc).map(String), [])
}
assert.deepEqual(await run(op.Show, { test: { unitPrice: { lt: 15 } } }), {
  offers: [
    { id: '1', low: 10, high: null },
    { id: '2', low: null, high: 20 },
  ],
})
assert.deepEqual(await run(op.LiteralPrefix), { products: [{ id: '2', name: 'tea_one' }] })
if (regex)
  assert.deepEqual(await run(op.Match, { pattern: '^TEA_' }), { products: [{ id: '2' }, { id: '3' }] })
assert.deepEqual(await run(op.CompareOffers, { field: 'id' }), {
  local: [{ id: '2' }],
  belowFloor: [{ id: '1' }],
})
for (const variantId of [2, 3, 4]) {
  const result = await run(op.Variant, { key: { productId: 1, variantId } })
  assert.deepEqual(result, { productVariants: variantId === 2 ? [{ variantName: 'blue', sku: 'B2' }] : [] })
}
assert.deepEqual(await run(op.PinnedVisits), { visits: [{ id: '3' }, { id: '2' }, { id: '1' }] })
for (const q of [op.TeamVisits, op.VisitReport])
  assert.deepEqual(await run(q, { end: '2026-01-01' }), {
    visits: [
      { teamId: 'a', countRows: '2' },
      { teamId: 'b', countRows: '1' },
    ],
  })
if (stats) {
  const { products } = await run(op.PriceVariation)
  assert.deepEqual(
    products.map((r) => r.categoryId),
    [null, '8'],
  )
  for (const [i, v] of [2.25, 0.25].entries()) {
    for (const [metric, n] of Object.entries({
      varPopPrice: v,
      varSampPrice: v * 2,
      stddevPopPrice: Math.sqrt(v),
      stddevSampPrice: Math.sqrt(2 * v),
    }))
      assert.ok(Math.abs(Number(products[i][metric]) - n) < 1e-6, JSON.stringify({ metric, n, products }))
  }
}
const distinct = await run(op.DistinctPrices)
assert.deepEqual(
  distinct.products.map((row) => ({ ...row, avgDistinctPrice: Number(row.avgDistinctPrice) })),
  [
    {
      countRows: '4',
      countCategoryId: '2',
      countDistinctCategoryId: '1',
      sumDistinctPrice: '32',
      avgDistinctPrice: 8,
    },
  ],
)
assert.deepEqual(await run(op.Indicators), {
  posts: [{ id: '1', title: 'article' }],
  inventory: [{ value: '59' }],
})
const tree = await run(op.Tree, { id: '7', depth: 2 })
const cursor = tree.categories[0].children[0].cursor
assert.ok(typeof cursor === 'string' && cursor.length)
assert.deepEqual(tree, {
  categories: [{ parents: [], children: [{ id: '8', cursor, products: [{ countRows: '2' }] }] }],
})
assert.deepEqual(await run(op.Tree, { id: '7', depth: 2, after: cursor }), {
  categories: [{ parents: [], children: [] }],
})
assert.deepEqual(
  await run(op.ByDescendant, { path: { direction: 'children', depth: 2, where: { name: { eq: '茶具' } } } }),
  { categories: [{ id: '7', name: '器物' }] },
)
assert.deepEqual(await run(op.TaggedProducts), { products: [{ id: '1', name: 'tea' }] })
assert.deepEqual(await run(roles), { users: [{ id: '1', roles: [{ id: '3', name: 'editor' }] }] })
assert.deepEqual(await run(roles, {}, 'B'), { users: [{ id: '2', roles: [{ id: '4', name: 'other' }] }] })
assert.deepEqual(await run(first), { setProductTags: 2 })
assert.deepEqual(await run(batch), { setProductTags: 3 })
const outdated = await send(print(batch))
assert.equal(outdated.data, null)
assert.deepEqual(
  outdated.errors.map((e) => [e.path, e.message]),
  [[['setProductTags'], 'membership changed']],
)
assert.deepEqual(await run(op.TaggedProducts), { products: [] })
assert.deepEqual(await run(priority), {
  bindings: [
    { ruleId: '17', priority: 1 },
    { ruleId: '21', priority: 2 },
  ],
})
assert.deepEqual(await run(op.MoveProduct), { products: [{ id: '8', sortOrder: 3 }] })
assert.deepEqual(await run(op.GetProduct), { products: [{ name: 'tea' }] })
assert.deepEqual(await run(op.Rename, { id: '1', name: 'new' }), { products: [{ id: '1', name: 'new' }] })
assert.deepEqual(await run(op.Rename, { id: '5', name: 'hidden' }), { products: [] })
assert.deepEqual(await run(op.Reprice), {
  products: [
    { id: '1', price: 38 },
    { id: '2', price: 38 },
  ],
})
assert.deepEqual(await run(op.AdjustStock), { products: [{ id: '1', stock: 41 }] })
// The stale second root must also roll back the successful rename.
const atomic =
  'mutation { first: products(id:1,update:{name:"temporary"}){id} second: products(changes:[{id:1,expected:{stock:{eq:42}},patch:{stock:0}}]){id} }'
for (const [query, field] of [
  [print(op.AdjustStock), 'products'],
  [atomic, 'second'],
]) {
  checked(schema, query)
  const conflict = await send(query)
  assert.equal(conflict.data, null)
  assert.deepEqual(
    conflict.errors.map((e) => [e.path, e.message]),
    [[[field], 'change target unavailable']],
  )
}
assert.deepEqual(await run(op.Submit), { products: [] })
assert.deepEqual(await run(op.AddProducts), {
  products: [
    { id: '11', name: '茶壶', price: 38 },
    { id: '10', name: '茶杯', price: 12 },
  ],
})
for (const name of ['Ada', 'ignored'])
  assert.deepEqual(await run(op.AddContact, { email: 'a@example.invalid', name }), {
    contacts: [{ id: '1', name: 'Ada' }],
  })
assert.deepEqual(await run(op.Create), { products: [{ id: '4', category: { name: '粮食' } }] })
assert.deepEqual(await run(op.Reassign), { products: [{ id: '1', category: { name: '茶具' } }] })
const intro = await run(op.Docs)
assert.deepEqual(
  intro.__type.fields.map((f) => f.name).sort(),
  Object.keys(schema.getType('Products').getFields()).sort(),
)
const v = { id: '1', revision: '1', expected: { title: { eq: 'now' } } }
assert.deepEqual(await run(op.Recover, { v }), {
  books: [{ id: '1', title: 'old', note: null, shelfId: '1' }],
})

for (const [revision, message] of [
  ['1', 'change target unavailable'],
  ['2', 'snapshot unavailable'],
]) {
  const vars = { v: { ...v, revision } }
  checked(schema, print(op.Recover), vars)
  const result = await send(print(op.Recover), vars)
  assert.equal(result.data, null)
  assert.deepEqual(
    result.errors.map((e) => [e.path, e.message]),
    [[['books'], message]],
  )
}
