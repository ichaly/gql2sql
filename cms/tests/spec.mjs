import { checked, discover } from './client.mjs'

const schema = await discover('/graphql')
const cases = Object.entries(JSON.parse(process.argv[3]))
for (const [id, [query, variables]] of cases) {
  try {
    checked(schema, query, JSON.parse(variables))
  } catch (cause) {
    throw new Error(id, { cause })
  }
}
console.log(cases.map(([id]) => id).join(' '))
