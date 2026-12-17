import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { parse, Source, validate } from 'graphql'

// Use the host's actual introspection and keep file/line information on errors.
export function documents(name, count, select = () => true) {
  const file = name + '.md'
  const text = readFileSync(new URL('../../docs/' + file, import.meta.url), 'utf8')
  const docs = []
  for (const block of text.matchAll(/^```graphql\n([\s\S]*?)^```/gm)) {
    const line = text.slice(0, block.index).split('\n').length + 1
    const doc = parse(new Source(block[1], file, { line, column: 1 }))
    const first = doc.definitions[0]
    if (!select(first.name?.value ?? first.selectionSet.selections[0].name.value)) continue
    docs.push(doc)
  }
  assert.equal(docs.length, count, file)
  return docs
}

export function guide(schema, ...args) {
  const docs = documents(...args)
  for (const doc of docs) assert.deepEqual(validate(schema, doc).map(String), [])
  return docs
}
