import assert from 'node:assert/strict'
import { test } from 'node:test'
import { runnerImport } from 'vite'

const {
  module: { searchCondition },
} = await runnerImport('./src/data.ts')
const search = (searchKind, term, type = 'String') =>
  searchCondition([{ name: 'value', type, searchKind }], term)
const none = { value: { in: [] } }
const exact = (eq) => ({ or: [{ value: { eq } }] })

test('按整数位宽检查边界并保留长编号精度', () => {
  for (const bits of [8, 16, 24, 32, 64]) {
    const limit = 1n << BigInt(bits - 1)
    const kind = 'int' + bits
    for (const value of [-limit, limit - 1n])
      assert.deepEqual(search(kind, String(value), 'ID'), exact(String(value)))
    for (const value of [-limit - 1n, limit])
      assert.deepEqual(search(kind, String(value), 'ID'), none)
  }
  assert.deepEqual(search('int32', '-42', 'Int'), exact(-42))
})

test('数字使用规范表示，保留文本和 JSON 成员的字面搜索', () => {
  for (const term of [
    '01',
    '+1',
    '-0',
    '0x10',
    '1e3',
    'NaN',
    'Infinity',
    '1e+40',
    '1.0',
    '1e-999',
  ]) {
    for (const kind of ['int32', 'decimal', 'float64'])
      assert.deepEqual(search(kind, term), none, term)
  }
  const large = '1' + '0'.repeat(40)
  assert.deepEqual(search('float32', large, 'Float'), none)
  assert.deepEqual(search('float64', large, 'Float'), exact(1e40))
  assert.deepEqual(search('decimal', '1.25'), exact('1.25'))
  assert.deepEqual(
    searchCondition(
      [
        { name: 'rank', type: 'Int', searchKind: 'int32' },
        { name: 'code', jsonColumn: 'details', type: 'String', searchKind: 'text' },
      ],
      '01',
    ),
    { or: [{ details: { code: { iContains: '01' } } }] },
  )
})

test('原生 UUID 跳过不完整编号，字符串 ID 保留原样', () => {
  const id = '00000000-0000-4000-8000-000000000001'
  assert.deepEqual(search('uuid', id), exact(id))
  assert.deepEqual(search('uuid', '0000'), none)
  assert.deepEqual(search('exact', '0000'), exact('0000'))
})
