import assert from 'node:assert/strict'
import { print, validate } from 'graphql'
import { discover, execute } from './client.mjs'
import { documents } from './guide.mjs'

const [feed, content, people] = documents('modules', 3)
const [combined, articles, authors] = await Promise.all(
  ['/graphql', '/content/graphql', '/people/graphql'].map((path) => discover(path)),
)

assert.ok(articles.getSubscriptionType().getFields().articles)
assert.equal(authors.getSubscriptionType(), null)
assert.equal(combined.getSubscriptionType(), null)
for (const schema of [combined, articles, authors]) assert.equal(schema.getMutationType(), null)
assert.equal(articles.getType('Authors'), undefined)
assert.equal(authors.getType('Articles'), undefined)
assert.equal(authors.getQueryType().getFields().cms, undefined)
assert.ok(validate(articles, feed).length)
assert.ok(validate(authors, content).length)
assert.ok(validate(articles, people).length)

assert.deepEqual(await execute(combined, print(feed)), {
  articles: [
    { id: '1', title: '入门指南', author: { name: '小林' } },
    { id: '2', title: '旧版手册', author: null },
  ],
})
assert.deepEqual(await execute(articles, print(content), {}, 'A', '/content/graphql'), {
  articles: [
    { id: '1', title: '入门指南', authorKey: '10' },
    { id: '2', title: '旧版手册', authorKey: '20' },
  ],
  cms: [{ name: 'articles', zh: '文章' }],
})
assert.deepEqual(await execute(authors, print(people), {}, 'A', '/people/graphql'), {
  authors: [{ id: '10', name: '小林' }],
})
