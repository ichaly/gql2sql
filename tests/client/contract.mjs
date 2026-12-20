import assert from 'node:assert/strict'
import { execFileSync, spawnSync } from 'node:child_process'
import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import test from 'node:test'
import { guide } from './guide.mjs'
import {
  buildClientSchema,
  getIntrospectionQuery,
  getNamedType,
  parse,
  validate,
  validateSchema,
} from 'graphql'

// The CLI fixture has exactly one visible row per table for each tenant.
// This tests which operations can be expressed, not multi-row sort stability.
test('从真实自省构造商品示例的比较和排序，并核对完整返回值', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'gql2sql-'))
  t.after(() => rmSync(dir, { recursive: true, force: true }))
  const bin = join(dir, 'catalog')
  execFileSync('go', ['build', '-o', bin, './examples'], {
    cwd: new URL('../../', import.meta.url),
  })
  function run(doc, tenant = 'A', valid = true) {
    const { stdout, status } = spawnSync(bin, ['-tenant', tenant, '-query', doc], {
      encoding: 'utf8',
    })
    assert.equal(status, valid ? 0 : 1, doc)
    return JSON.parse(stdout)
  }
  const schema = buildClientSchema(run(getIntrospectionQuery()).data)
  assert.deepEqual(validateSchema(schema), [])
  for (const doc of [
    '{products(id:1){costNote}}',
    '{products_by_id(id:1){id}}',
    '{products(where:{costPrice:{eq:1}}){id}}',
  ]) {
    assert.ok(validate(schema, parse(doc)).length)
    assert.ok(run(doc, 'A', false).errors.length)
  }
  const [catalog] = guide(schema, 'operations', 1, (name) => name === 'Catalog')
  guide(schema, 'many', 2, (name) => name === 'setProductTags')
  for (const tenant of ['A', 'B']) {
    const fixture = {
      categories: { id: '1', name: '文具' },
      tags: { id: '1', name: '新品' },
      products: {
        categoryId: '1',
        stock: '0',
        ...(tenant === 'A' ? { id: '1', name: '铅笔', price: 3 } : { id: '2', name: '钢笔', price: 15 }),
      },
    }
    const page = run(catalog.loc.source.body, tenant)
    const cursor = page.data.products[0].cursor
    assert.equal(typeof cursor, 'string')
    assert.ok(cursor.length)
    const { id, name: productName } = fixture.products
    assert.deepEqual(page, {
      data: {
        products: [
          {
            id,
            cursor,
            name: productName,
            category: { name: '文具' },
            tags: tenant === 'A' ? [{ name: '新品' }] : [],
          },
        ],
        total: [{ countRows: '1' }],
      },
    })
    const cases = []
    for (const [name, root] of Object.entries(schema.getQueryType().getFields())) {
      const row = fixture[name]
      const inputs = (arg) =>
        Object.entries(getNamedType(root.args.find((a) => a.name === arg).type).getFields())
      assert.equal(String(root.type), `[${getNamedType(root.type).name}!]!`)
      for (const [key, field] of inputs('where')) {
        if (!String(field.type).endsWith('Comparison')) continue
        assert.ok(Object.hasOwn(row, key), key)
        for (const op of Object.keys(field.type.getFields())) {
          const operand =
            op === 'isNull'
              ? 'false'
              : ['and', 'or', 'not'].includes(op)
                ? '{isNull:false}'
                : JSON.stringify(row[key])
          const matches = !['lt', 'gt', 'neq', 'distinct', 'notIn', 'not'].includes(op)
          cases.push([`${name}(where:{${key}:{${op}:${operand}}}){id}`, matches ? [{ id: row.id }] : []])
        }
      }
      for (const [key, field] of inputs('orderBy')) {
        if (key.endsWith('List')) {
          const fieldName = key.slice(0, -4)
          const values = JSON.stringify([row[fieldName]])
          cases.push([`${name}(orderBy:{${key}:${values}}){id}`, [{ id: row.id }]])
          continue
        }
        if (key === 'category') {
          for (const column of Object.values(field.type.getFields()))
            for (const { name: dir } of column.type.getValues())
              cases.push([`${name}(orderBy:{category:{${column.name}:${dir}}}){id}`, [{ id: row.id }]])
          continue
        }
        assert.equal(String(field.type), 'SortDirection')
        const formula = name === 'products' ? 'sum:{column:price}' : 'count:{attribute:name}'
        const selection = key === 'aggregate' ? 'aggregate(expr:{' + formula + '})' : key
        let value = row[key]
        if (key === 'aggregate') value = name === 'products' ? row.price : 1
        else if (key.startsWith('count')) value = '1'
        else if (value === undefined) {
          const column = key
            .replace(/^(avg|max|min|sum)(Distinct)?/, '')
            .replace(/^./, (c) => c.toLowerCase())
          assert.ok(Object.hasOwn(row, column), key)
          value = String(row[column]) + (key.startsWith('avg') ? '.0' : '')
        }
        for (const { name: dir } of field.type.getValues())
          cases.push([`${name}(orderBy:{${key}:${dir}}){${selection}}`, [{ [key]: value }]])
      }
    }
    assert.equal(cases.length, 468)
    for (let i = 0; i < cases.length; i += 10) {
      const batch = cases.slice(i, i + 10)
      const doc = '{' + batch.map(([q], j) => `q${j}:${q}`).join(' ') + '}'
      assert.deepEqual(validate(schema, parse(doc)), [])
      assert.deepEqual(
        run(doc, tenant),
        { data: Object.fromEntries(batch.map(([, expected], j) => ['q' + j, expected])) },
        doc,
      )
    }
  }
})
