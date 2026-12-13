// 只解析本地索引。可选传入和该批样例匹配的标准自省响应。
const fs = require('node:fs')
const gql = require('graphql')
const [, , input, introspection] = process.argv
const response = introspection && JSON.parse(fs.readFileSync(introspection, 'utf8'))
const schema = response
  ? gql.buildClientSchema(response.data ?? response)
  : gql.buildSchema('type Query { dummy: String }')
gql.assertValidSchema(schema)
const rules = response ? gql.specifiedRules : [
  gql.NoUndefinedVariablesRule,
  gql.UniqueInputFieldNamesRule,
  gql.UniqueArgumentNamesRule,
  gql.LoneAnonymousOperationRule,
  gql.NoUnusedVariablesRule
]
const counts = { parsed: 0, syntax: 0, invalid: 0, skipped: 0 }
for (const line of fs.readFileSync(input, 'utf8').split('\n')) {
  if (!line) continue
  const { Scope, Source, Function: name, Document } = JSON.parse(line)
  if (Scope !== 'sql') continue
  if (!Document) {
    counts.skipped++
    continue
  }
  let doc
  try {
    doc = gql.parse(Document)
  } catch (err) {
    if (!(err instanceof gql.GraphQLError)) throw err
    counts.syntax++
    console.log(JSON.stringify({ Source, name, syntax: err.message }))
    continue
  }
  counts.parsed++
  const errors = gql.validate(schema, doc, rules)
  if (errors.length) {
    counts.invalid++
    console.log(JSON.stringify({ Source, name, errors: errors.map(e => e.message) }))
  }
}
console.error({ graphql: gql.version, mode: response ? 'schema' : 'document', ...counts })
