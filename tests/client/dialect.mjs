import assert from 'node:assert/strict'
import { discover, execute } from './client.mjs'
import { guide } from './guide.mjs'

const [, , , group, ...args] = process.argv
const names = {
  functions: ['SaleLookup', 'Report', 'SalePayload'],
  levels: ['Levels'],
  zones: ['Zones', 'Overlap'],
  search: ['SearchPage'],
}[group]
const schema = await discover('/graphql')
const docs = guide(schema, 'operations', names.length, (name) => names.includes(name))
const queries = Object.fromEntries(docs.map((doc) => [doc.definitions[0].name.value, doc.loc.source.body]))
const run = (name, vars) => execute(schema, queries[name], vars)
switch (group) {
  case 'functions':
    for (const key of ['2', '3', '99']) {
      const visible = key === '2'
      assert.deepEqual(await run('SaleLookup', { key }), {
        saleById: visible ? [{ id: key, amount: 20 }] : [],
        saleRecord: visible ? [{ id: key, total: 20 }] : [],
        total: [{ countRows: visible ? '1' : '0' }],
      })
    }
    const tag = "a'b"
    assert.deepEqual(await run('Report', { tag }), {
      salesReport: [
        { id: '2', tagName: tag, total: 40 },
        { id: '1', tagName: tag, total: 20 },
      ],
    })
    assert.deepEqual(await run('SalePayload'), { rows: [{ netTotal: 40 }], totals: [{ sumNetTotal: '60' }] })
    break
  case 'levels':
    assert.deepEqual(await run('Levels', { min: 10 }), {
      scoreLevels: [{ pointValue: 20 }, { pointValue: 10 }],
      totals: [{ sumPointValue: '60', countRows: '3' }],
    })
    break
  case 'zones':
    assert.deepEqual(await run('Zones', { p: { longitude: 1, latitude: 1 } }), { zones: [{ id: 1 }] })
    for (const side of [2, 7]) {
      const ring = [
        [0, 0],
        [side, 0],
        [side, side],
        [0, 0],
      ].map(([longitude, latitude]) => ({ longitude, latitude }))
      assert.deepEqual(await run('Overlap', { shape: { rings: [ring] } }), {
        zones: side === 2 ? [] : [{ id: 1 }, { id: 2 }],
      })
    }
    break
  case 'search':
    const q = 'green tea'
    const { products } = await run('SearchPage', { q })
    assert.equal(products.length * 2, args.length)
    for (const [i, row] of products.entries()) {
      assert.equal(row.id, args[i * 2])
      assert.equal(Math.fround(row.searchRank), Math.fround(Number(args[i * 2 + 1])))
      assert.ok(typeof row.cursor === 'string' && row.cursor.length)
    }
    assert.deepEqual(await run('SearchPage', { q, after: products.at(-1).cursor }), { products: [] })
    break
}
