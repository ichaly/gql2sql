import assert from 'node:assert/strict'
import {
  buildClientSchema,
  getIntrospectionQuery,
  validateSchema,
  parse,
  validate,
  getVariableValues,
} from 'graphql'

const origin = process.argv[2]
export async function send(query, variables = {}, tenant = 'A', path = '/graphql', status = 200) {
  const response = await fetch(origin + path, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', 'X-Tenant': tenant },
    body: JSON.stringify({ query, variables }),
  })
  assert.equal(response.status, status, query)
  return response.json()
}
export async function discover(path, tenant = 'A') {
  const { data, errors } = await send(getIntrospectionQuery(), {}, tenant, path)
  assert.equal(errors, undefined)
  const schema = buildClientSchema(data)
  assert.deepEqual(validateSchema(schema), [])
  return schema
}

export function checked(schema, query, variables = {}) {
  const doc = parse(query)
  assert.deepEqual(validate(schema, doc), [], query)
  assert.equal(
    getVariableValues(schema, doc.definitions[0].variableDefinitions ?? [], variables).errors,
    undefined,
    query,
  )
  return doc
}

export const types = (fields) =>
  Object.fromEntries(Object.values(fields).map((f) => [f.name, String(f.type)]))

export async function execute(schema, query, variables, tenant, path) {
  checked(schema, query, variables)
  const result = await send(query, variables, tenant, path)
  assert.equal(result.errors, undefined, JSON.stringify(result.errors))
  return result.data
}
