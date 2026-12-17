import { guide } from './guide.mjs'
import { createClient } from 'graphql-sse'
import { createServer } from 'node:http'
import { once } from 'node:events'
import { mkdirSync, mkdtempSync, readFileSync, rmSync, truncateSync, writeFileSync } from 'node:fs'
import { gzipSync } from 'node:zlib'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { createHash } from 'node:crypto'
import { SMTPServer } from 'smtp-server'
import { TOTP } from 'otpauth'
import { test, expect, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import {
  buildClientSchema,
  getIntrospectionQuery,
  isInputObjectType,
  isObjectType,
  parse,
  validate,
  getVariableValues,
  type GraphQLSchema,
  type OperationDefinitionNode,
} from 'graphql'
const chunkSize = 192 * 1024,
  fileLimit = 50 * 1024 * 1024
const env = process.env
let schema: GraphQLSchema
test.beforeAll(async ({ request }) => {
  const res = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: { query: getIntrospectionQuery() },
  })
  const { data, errors } = await res.json()
  expect(errors).toBeFalsy()
  schema = buildClientSchema(data)
})
const failures: string[] = []
test.beforeEach(async ({ page }) => {
  failures.length = 0
  page.on('pageerror', (e) => failures.push(e.message))
  page.on('request', (req) => {
    if (req.resourceType() !== 'fetch') return
    if (new URL(req.url()).pathname !== '/graphql') {
      failures.push('Unexpected endpoint')
      return
    }
    const { query, variables } = req.postDataJSON()
    const doc = parse(query)
    const op = doc.definitions[0] as OperationDefinitionNode
    const errors = [
      ...validate(schema, doc),
      ...(getVariableValues(schema, op.variableDefinitions || [], variables || {}).errors || []),
    ]
    failures.push(...errors.map((e) => e.message))
  })
})
test.afterEach(async ({ page }, info) => {
  if (page && (info.status !== info.expectedStatus || failures.length) && !page.isClosed())
    await page.screenshot({
      path: info.outputPath('failure.png'),
      mask: [page.locator('input[readonly],input[type=password],dialog img')],
    })
  expect(failures).toEqual([])
})
function storedFile(url: string) {
  if (!env.CMS_S3_ENDPOINT) return url
  const hash = (s: string) => createHash('sha256').update(s).digest('hex')
  const key = hash(url)
  if (env.CMS_TEST_BUCKET_DIR) {
    const ns = sql('SELECT namespace FROM app_store')
    const bytes = readFileSync(join(env.CMS_TEST_BUCKET_DIR, 'gql2sql', ns, hash('A'), key))
    expect(bytes.equals(Buffer.from(url.split(',')[1], 'base64'))).toBe(true)
  }
  return key
}
function sql(query: string) {
  const opts = { encoding: 'utf8' } as const
  if (env.CMS_TEST_DRIVER === 'pgx')
    return execFileSync(
      'docker',
      ['exec', env.CMS_CONTAINER!, 'psql', '-U', 'postgres', '-d', 'cms_e2e', '-Atc', query],
      opts,
    ).trim()
  if (env.CMS_TEST_DRIVER === 'mysql')
    return execFileSync(
      'docker',
      [
        'exec',
        env.CMS_CONTAINER!,
        'mysql',
        '--default-character-set=utf8mb4',
        '-N',
        '-B',
        '-uroot',
        'cms_e2e',
        '-e',
        query,
      ],
      opts,
    )
      .trim()
      .replaceAll('\t', '|')
  // A separate CLI connection can overlap a browser write. Bound its lock wait and enforce foreign keys.
  return execFileSync(
    'sqlite3',
    ['-cmd', '.timeout 5000', '-cmd', 'PRAGMA foreign_keys=ON', env.CMS_TEST_DB!, query],
    opts,
  ).trim()
}
async function login(p: Page, token = env.CMS_EDITOR_TOKEN!) {
  await p.goto('/')
  await p.getByPlaceholder('访问令牌').fill(token)
  await p.getByRole('button', { name: '进入工作台' }).click()
  await expect(p.getByText('实时同步')).toBeVisible()
}
const button = (p: Page, name: string) => p.getByRole('button', { name, exact: true })
test('手动发送通知只投递到本租户的活跃接收人，失败整批回滚', async ({ page: p }) => {
  const send = (ids: string[], token = env.CMS_EDITOR_TOKEN!) =>
    graphql(p, token, {
      query: 'mutation Send($ids:[ID!]!){sendNotification(requestId:"invalid",recipients:$ids,subject:"通知验收")}',
      variables: { ids },
    })
  const filter = " FROM app_notifications WHERE subject='通知验收'"
  const rows = () =>
    sql(
      'SELECT tenant_id,recipient,sender,subject,message,status,state' +
        filter +
        ' ORDER BY recipient',
    )
  expect(rows()).toBe('')
  sql(
    "INSERT INTO app_accounts(id,tenant_id,name,role,status) VALUES('paused_notify','A','停用通知测试','reader','suspended')",
  )
  try {
    for (const ids of [
      [],
      ['editor', 'other'],
      ['reader', 'reader'],
      ['reader', 'missing'],
      ['editor', 'paused_notify'],
    ]) {
      const result = await send(ids)
      expect(result.errors?.map((e: Error) => e.message)).toEqual(['operation failed'])
      expect(rows()).toBe('')
    }
  } finally {
    sql("DELETE FROM app_accounts WHERE id='paused_notify'")
  }
  expect(
    (await send(['editor'], env.CMS_READER_TOKEN!)).errors?.map((e: Error) => e.message),
  ).toEqual(['access denied'])
  expect(rows()).toBe('')
  await login(p)
  await p.goto('/#/notifications')
  await button(p, '发送通知').click()
  const dialog = p.getByRole('dialog')
  await expect(dialog.getByText('另一工作区编辑')).toHaveCount(0)
  await dialog.getByLabel('内容发布者').check()
  await dialog.getByLabel('内容读者').check()
  await dialog.getByLabel('主题').fill('通知验收')
  await dialog.getByLabel('正文').fill('  核对内容 <b>草稿</b>  ')
  // Drop the first response only after the server has committed.
  const keys: string[] = []
  await p.route('**/graphql', async route => {
    const req = route.request()
    if (!req.postData()?.includes('mutation Send(')) return route.continue()
    keys.push(req.postDataJSON().variables.requestId)
    const response = await route.fetch()
    expect((await response.json()).data).toEqual({ sendNotification: true })
    if (keys.length === 1) return route.abort('failed')
    await route.fulfill({ response })
  })
  const submit = dialog.getByRole('button', { name: '发送', exact: true })
  await submit.click()
  await expect(dialog.getByRole('alert')).toBeVisible()
  expect(sql('SELECT count(*)' + filter)).toBe('2')
  await submit.click()
  await expect(dialog).toHaveCount(0)
  expect(keys[0]).toBeTruthy()
  expect(keys).toEqual([keys[0], keys[0]])
  await button(p, 'English').click()
  await button(p, 'Send notification').click()
  await expect(dialog.getByLabel('Subject')).toHaveValue('')
  await expect(dialog.getByLabel('Message')).toHaveValue('')
  await dialog.getByRole('button', { name: 'Cancel' }).click()
  expect(rows()).toBe(
    ['publisher', 'reader']
      .map((id) => 'A|' + id + '|editor|通知验收|核对内容 <b>草稿</b>|inbox|unread')
      .join('\n'),
  )
  const read = (token: string) =>
    graphql(
      p,
      token,
      '{notifications(where:{subject:{eq:"通知验收"}}){id sender message articleId}}',
    )
  expect((await read(env.CMS_EDITOR_TOKEN!)).data.notifications).toEqual([])
  for (const token of [env.CMS_PUBLISHER_TOKEN!, env.CMS_READER_TOKEN!]) {
    const notes = (await read(token)).data.notifications
    expect(notes).toEqual([
      { id: expect.anything(), sender: 'editor', message: '核对内容 <b>草稿</b>', articleId: null },
    ])
  }
  const replay = (ids: string[], subject = '通知验收') =>
    graphql(p, env.CMS_EDITOR_TOKEN!, {
      query: 'mutation Retry($key:ID!,$ids:[ID!]!,$subject:String!){sendNotification(requestId:$key,recipients:$ids,subject:$subject,message:"核对内容 <b>草稿</b>")}',
      variables: { key: keys[0], ids, subject },
    })
  const id = sql('SELECT id' + filter + " AND recipient='publisher'")
  const seen = await graphql(p, env.CMS_PUBLISHER_TOKEN!,
    'mutation{notifications(id:' + id + ',update:{state:"read"}){state}}')
  expect(seen.data.notifications).toEqual([{ state: 'read' }])
  expect((await replay(['reader', 'publisher'])).data).toEqual({ sendNotification: true })
  expect((await replay(['editor', 'reader'], '改写')).errors?.map((e: Error) => e.message))
    .toEqual(['operation failed'])
  expect(sql("SELECT count(*) FROM app_notifications WHERE subject='改写'")).toBe('0')
  expect(sql('SELECT recipient,state' + filter + ' ORDER BY recipient')).toBe('publisher|read\nreader|unread')
  sql('DELETE' + filter + " AND sender='editor' AND tenant_id='A'")
  expect((await replay(['publisher', 'reader'])).data).toEqual({ sendNotification: true })
  expect(rows()).toBe('')
})
test('通知归档批量移动和恢复保留已读状态，仅收件人可操作', async ({ page: p }) => {
  const editor = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const publisher = (doc: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, doc)
  const created = await editor('mutation{articles(insert:[{title:"通知归档甲"},{title:"通知归档乙"}]){id}}')
  expect(created.errors).toBeFalsy()
  const ids = created.data.articles.map((row: { id: string }) => row.id)
  expect(ids).toHaveLength(2)
  const filter = 'article_id IN (' + ids.join(',') + ')'
  const inbox = " FROM app_notifications WHERE recipient='publisher' AND tenant_id='A' AND " + filter
  try {
    for (const id of ids) expect((await editor(`mutation{submitReview(id:${id})}`)).errors).toBeFalsy()
    const notes = sql('SELECT id' + inbox + ' ORDER BY id').split('\n')
    expect(notes).toHaveLength(2)
    const states = () => sql('SELECT status,state' + inbox + ' ORDER BY id')
    expect(states()).toBe('inbox|unread\ninbox|unread')
    const read = await publisher(`mutation{notifications(id:${notes[0]},update:{state:"read"}){state}}`)
    expect(read.data.notifications).toEqual([{ state: 'read' }])
    const move = `mutation{notifications(where:{id:{in:[${notes}]}},expectedCount:2,update:{status:"archived"}){id}}`
    for (const token of [env.CMS_EDITOR_TOKEN!, env.CMS_OTHER_TOKEN!])
      expect((await graphql(p, token, move)).errors).toHaveLength(1)
    expect(states()).toBe('inbox|read\ninbox|unread')
    const stale = move.replace(notes.join(','), notes[0] + ',99999999')
    expect((await publisher(stale)).errors).toHaveLength(1)
    expect(states()).toBe('inbox|read\ninbox|unread')
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.goto('/#/notifications')
    const boxes = p.locator('tbody input[type=checkbox]')
    const select = async () => {
      await expect(boxes).toHaveCount(2)
      for (const box of await boxes.all()) await box.check()
    }
    await expect(button(p, '收件箱')).toHaveAttribute('aria-pressed', 'true')
    const title = sql('SELECT title FROM app_articles WHERE id=' + ids[0])
    const source = p.getByRole('link', { name: title, exact: true })
    await expect(source).toHaveAttribute('href', '#/articles/' + ids[0])
    await source.click()
    await expect(p).toHaveURL(new RegExp('#/articles/' + ids[0] + '$'))
    await expect(p.getByText(title, { exact: true }).first()).toBeVisible()
    await p.goBack()
    await expect(button(p, '收件箱')).toHaveAttribute('aria-pressed', 'true')
    expect(states()).toBe('inbox|read\ninbox|unread')
    await select()
    await button(p, '归档').click()
    await expect.poll(states).toBe('archived|read\narchived|unread')
    await expect(boxes).toHaveCount(0)
    await button(p, '已归档').click()
    await select()
    await button(p, 'English').click()
    await expect(button(p, 'Archived')).toHaveAttribute('aria-pressed', 'true')
    await button(p, 'Move to inbox').click()
    await expect.poll(states).toBe('inbox|read\ninbox|unread')
    await expect(boxes).toHaveCount(0)
    await button(p, 'Inbox').click()
    await expect(boxes).toHaveCount(2)
    await p.goto('/#/notifications/' + notes[0])
    const detail = p.getByRole('dialog').getByRole('link', { name: title, exact: true })
    await expect(detail).toHaveAttribute('href', '#/articles/' + ids[0])
    expect(states()).toBe('inbox|read\ninbox|unread')
  } finally {
    for (const id of ids) {
      expect((await publisher(`mutation{rejectReview(id:${id})}`)).errors).toBeFalsy()
      expect((await editor(`mutation{articles(id:${id},delete:true){id}}`)).errors).toBeFalsy()
    }
    expect(sql('SELECT count(*) FROM app_notifications WHERE ' + filter)).toBe('0')
    sql("DELETE FROM app_runs WHERE tenant_id='A' AND collection='articles' AND item_id IN (" + ids + ")")
  }
})

test('自省示例全部通过客户端校验，商品关联与统计对照独立 SQL', async ({ page }) => {
  const mutations = schema.getMutationType()!.getFields()
  for (const name of ['aiObject', 'aiChat', 'aiFileUpload']) expect(mutations[name]).toBeUndefined()
  guide(schema, 'cms', 66, (name?: string) => name !== 'Generate' && name !== 'AttachPDF')
  const examples = new Map<string, string[]>()
  for (const type of Object.values(schema.getTypeMap())) {
    if (!isObjectType(type) || type.name.startsWith('__')) continue
    for (const field of Object.values(type.getFields())) {
      const path = type.name + '.' + field.name
      for (const [, doc] of (field.description ?? '').matchAll(/`(\{ .*? \})`/g)) {
        expect(validate(schema, parse(doc)), path + ' ' + doc).toEqual([])
        const list = examples.get(path) ?? []
        list.push(doc)
        examples.set(path, list)
      }
    }
  }
  for (const doc of [
    '{loginProjects{name tagline publicNote defaultAppearance lightPrimary darkPrimary lightBackground darkBackground projectColor projectLogo publicForeground publicBackground publicFavicon}}',
    'query FindFlows($text:String!){flows(search:$text,orderBy:{id:asc},limit:5){id name description}}',
    '{manualFlowsOnArticles{id name description tags location optional confirmation}}',
    '{flows(where:{tags:{containsAll:["integration"]}}){tags}}',
    '{serverInfo{version readOnly queryLimit{default max}}}',
  ]) expect(validate(schema, parse(doc)), doc).toEqual([])
  const products = examples.get('Query.products')!
  const category = examples.get('Products.category')!
  expect(products).toEqual([
    '{ products(limit: 10) { id name price category { name } } }',
    '{ products { countId sumPrice } }',
  ])
  expect(category).toEqual(['{ products(limit: 10) { id category { name } } }'])
  const rows = sql(
    "SELECT p.id,p.name,p.price,coalesce(c.name,'') FROM app_products p LEFT JOIN app_categories c ON c.id=p.category_id AND c.tenant_id=p.tenant_id WHERE p.tenant_id='A' ORDER BY p.id LIMIT 10",
  ).split('\n').map((line) => {
    const [id, name, price, label] = line.split('|')
    return { id, name, price: Number(price), category: label ? { name: label } : null }
  })
  const [countId, sumPrice] = sql("SELECT count(id),sum(price) FROM app_products WHERE tenant_id='A'").split('|')
  const expected = [rows, [{ countId, sumPrice }], rows.map(({ id, category }) => ({ id, category }))]
  for (const [index, doc] of [...products, ...category].entries()) {
    const result = await graphql(page, env.CMS_ADMIN_TOKEN!, doc)
    expect(result.errors).toBeFalsy()
    expect(result.data).toEqual({ products: expected[index] })
  }
})

test('中文、英文、排序、分页、筛选和移动端', async ({ page: p }) => {
  const network: string[] = []
  p.on('request', (r) => {
    if (r.resourceType() === 'fetch') network.push(new URL(r.url()).pathname)
  })
  await login(p)
  await expect(p.locator('tbody tr')).toHaveCount(10)
  await button(p, '下一页').click()
  await expect(p.locator('tbody tr')).toHaveCount(2)
  await button(p, '发布日期').click()
  await expect(p.locator('tbody tr').first()).toContainText('一张海报')
  await p.getByPlaceholder('搜索 文章').fill('海报')
  await expect(p.locator('tbody tr')).toHaveCount(1)
  await button(p, '重置').click()
  await button(p, '筛选').click()
  await button(p, '添加条件').click()
  await p.locator('.rule select').first().selectOption('status')
  await p.locator('.rule select').last().selectOption('draft')
  await button(p, '完成').click()
  await expect(p.locator('tbody tr')).toHaveCount(5)
  await button(p, 'English').click()
  await p.reload()
  await expect(p.getByRole('heading', { name: 'Articles', exact: true })).toBeVisible()
  await p.setViewportSize({ width: 390, height: 844 })
  await button(p, 'Menu').click()
  await p.getByRole('link', { name: 'Products' }).click()
  await expect(p.locator('tbody tr')).toHaveCount(2)
  expect(await p.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  expect(new Set(network)).toEqual(new Set(['/graphql']))
})
test('嵌套条件组、集合和空值判断保存后按原括号执行', async ({ page: p }) => {
  await login(p)
  let choices = 0
  p.on('request', (r) => {
    if (r.resourceType() === 'fetch' && r.postDataJSON()?.query?.startsWith('query Choices'))
      choices++
  })
  await button(p, '筛选').click()
  await button(p, '添加条件').click()
  const status = p.locator('.rule').first().locator('select')
  await status.first().selectOption('status')
  await status.nth(1).selectOption('in')
  await status.last().selectOption(['published', 'draft'])
  await button(p, '添加条件组').click()
  const group = p.locator('.filter-group').first()
  await expect(group.getByLabel('匹配方式')).toHaveValue('or')
  await group.getByRole('checkbox', { name: '排除此组' }).click()
  const category = group.locator('.rule').first()
  await category.locator('select').first().selectOption('categoryId')
  await category.locator('select').nth(1).selectOption('in')
  await category.getByRole('checkbox', { name: '旅行' }).check()
  await group.getByRole('button', { name: '添加条件组' }).click()
  const sub = group.locator('.filter-group')
  await expect(sub.getByLabel('匹配方式')).toHaveValue('and')
  const title = sub.locator('.rule').first()
  await title.locator('select').nth(1).selectOption('iStartsWith')
  await title.locator('input').fill('一张海报')
  await sub.getByRole('button', { name: '添加条件', exact: true }).click()
  const author = sub.locator('.rule').last().locator('select')
  await author.first().selectOption('authorId')
  await author.nth(1).selectOption('isNull')
  await author.last().selectOption('false')
  expect(choices).toBe(1)
  await button(p, '完成').click()
  const expected = sql(
    "select title from app_articles where tenant_id='A' and status in ('published','draft') and not(category_id in (2) or (title like '一张海报%' and author_id is not null)) order by id",
  ).split('\n')
  const check = async () => {
    await expect(p.locator('tbody tr')).toHaveCount(expected.length)
    for (const name of expected) await expect(p.locator('tbody')).toContainText(name)
  }
  await check()
  await openViews(p)
  await p.getByPlaceholder('视图名称').fill('多层条件')
  await button(p, '保存当前视图').click()
  await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
  const saved = JSON.parse(sql("select settings from app_bookmarks where name='多层条件'"))
  expect(saved.filters[1].negate).toBe(true)
  expect(saved.filters[1].filters[1].filters[1].value).toBe(false)
  await p.reload()
  await openViews(p)
  await button(p, '多层条件').click()
  await check()
  await button(p, '筛选 2').click()
  await expect(sub.getByLabel('匹配方式')).toHaveValue('and')
  await expect(author.last()).toHaveValue('false')
  await p.setViewportSize({ width: 390, height: 844 })
  const dialog = p.getByRole('dialog')
  expect(await dialog.evaluate((el) => el.scrollWidth - el.clientWidth)).toBeLessThanOrEqual(1)
  await button(p, '移除条件组').first().click()
  await expect(group).toHaveCount(0)
  await status.nth(1).selectOption('notIn')
  await status.last().selectOption(['published'])
  await button(p, '完成').click()
  await expect(p.locator('tbody tr')).toHaveCount(
    Number(
      sql("select count(*) from app_articles where tenant_id='A' and status not in ('published')"),
    ),
  )
  await p.setViewportSize({ width: 1200, height: 850 })
  await openViews(p)
  await button(p, '删除视图 多层条件').click()
  await expect(button(p, '多层条件')).toHaveCount(0)
})
test('闭区间包含两端，空文本包括空字符串与空值', async ({ page: p }) => {
  await login(p)
  const rule = p.locator('.rule select')
  const range = async (key: string, lo: string, hi: string) => {
    await button(p, '筛选').click()
    await button(p, '添加条件').click()
    await rule.first().selectOption(key)
    await rule.nth(1).selectOption('between')
    await p.getByLabel('下限', { exact: true }).fill(lo)
    await p.getByLabel('上限', { exact: true }).fill(hi)
    await button(p, '完成').click()
  }
  await range('date', '2026-03-02', '2026-03-12')
  const dates = sql(
    "select title from app_articles where tenant_id='A' and date between '2026-03-02' and '2026-03-12'",
  ).split('\n')
  await expect(p.locator('tbody tr')).toHaveCount(dates.length)
  for (const title of dates) await expect(p.locator('tbody')).toContainText(title)
  await p.getByRole('link', { name: '商品', exact: true }).click()
  await range('price', '68', '68')
  await expect(p.locator('tbody tr')).toHaveCount(1)
  await expect(p.locator('tbody')).toContainText('手工茶杯')
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const ids = (
    await editor(
      'mutation{authors(insert:[{name:"介绍留空",bio:""},{name:"未填写介绍",bio:null}]){id}}',
    )
  ).data.authors.map((r: { id: string }) => r.id)
  try {
    await p.getByRole('link', { name: '作者', exact: true }).click()
    await button(p, '筛选').click()
    await button(p, '添加条件').click()
    await rule.first().selectOption('bio')
    await rule.nth(1).selectOption('isEmpty')
    await button(p, '完成').click()
    const count = (cond: string) =>
      Number(sql("select count(*) from app_authors where tenant_id='A' and (" + cond + ')'))
    await expect(p.locator('tbody tr')).toHaveCount(count("bio is null or bio=''"))
    await expect(p.locator('tbody')).toContainText('介绍留空')
    await expect(p.locator('tbody')).toContainText('未填写介绍')
    await button(p, '筛选 1').click()
    await rule.last().selectOption('false')
    await button(p, '完成').click()
    await expect(p.locator('tbody tr')).toHaveCount(count("bio is not null and bio<>''"))
    await button(p, '筛选 1').click()
    await rule.nth(1).selectOption('isNull')
    await button(p, '完成').click()
    await expect(p.locator('tbody tr')).toHaveCount(count('bio is null'))
    await expect(p.locator('tbody')).not.toContainText('介绍留空')
  } finally {
    expect(
      (await editor(`mutation{authors(where:{id:{in:[${ids.join(',')}]}},delete:true){id}}`))
        .errors,
    ).toBeUndefined()
  }
})
test('关联条件逐层查询，保存视图复核权限，独立标签组可命中不同记录', async ({ page: p }) => {
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const product = (await editor('mutation{products(insert:{name:"关联条件样品",price:9}){id}}'))
    .data.products[0].id
  let deny: string | undefined
  try {
    expect(
      (await editor(`mutation{setProductTags(changes:[{id:${product},expectedIds:[],ids:[1,2]}])}`))
        .data.setProductTags,
    ).toBe(2)
    await login(p)
    const products = () => p.getByRole('link', { name: '商品', exact: true }).click()
    await products()
    const root = p.getByLabel('添加关联条件', { exact: true }).last()
    const groups = p.locator('fieldset.filter-group')
    const rows = p.locator('tbody tr')
    await button(p, '筛选').click()
    await root.selectOption('category')
    const category = groups.first()
    await category.locator('.rule input').fill('旅行')
    await category.getByLabel('添加关联条件').selectOption('articles')
    const article = groups.nth(1).locator('.rule')
    await article.locator('select').nth(1).selectOption('startsWith')
    await article.locator('input').fill('在京都')
    await button(p, '完成').click()
    const matched = sql(
      "select p.name from app_products p join app_categories c on p.category_id=c.id and c.tenant_id=p.tenant_id where p.tenant_id='A' and c.name='旅行' and exists(select 1 from app_articles a where a.category_id=c.id and a.tenant_id=c.tenant_id and a.title like '在京都%')",
    )
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText(matched)
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('跨两级关联')
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    await p.reload()
    await openViews(p)
    await button(p, '跨两级关联').click()
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText(matched)
    deny = (
      await admin(
        'mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"access",fieldName:"title"}){id}}',
      )
    ).data.restrictions[0].id
    expect(
      (await editor('{products(where:{category:{articles:{title:{startsWith:"在京都"}}}}){id}}'))
        .errors,
    ).toBeTruthy()
    await p.reload()
    await openViews(p)
    await button(p, '跨两级关联').click()
    await expect(p.getByText('视图与当前字段不匹配。')).toBeVisible()
    await button(p, '删除视图 跨两级关联').click()
    await expect(button(p, '跨两级关联')).toHaveCount(0)
    await p.reload()
    await button(p, '筛选').click()
    await root.selectOption('tags')
    const first = groups.first()
    await first.locator('.rule input').fill('手作')
    await first.getByRole('button', { name: '添加条件', exact: true }).click()
    await first.locator('.rule input').last().fill('精选')
    await button(p, '完成').click()
    await expect(rows).toHaveCount(0)
    await button(p, '筛选 1').click()
    await first.getByRole('button', { name: '移除条件', exact: true }).last().click()
    await root.selectOption('tags')
    await groups.nth(1).locator('.rule input').fill('精选')
    await button(p, '完成').click()
    const tagged = sql(
      "select p.name from app_products p join app_product_tags m on p.id=m.product_id and p.tenant_id=m.tenant_id join app_tags t on m.tag_id=t.id and t.tenant_id=m.tenant_id where p.tenant_id='A' and t.name in ('手作','精选') group by p.id,p.name having count(distinct t.name)=2",
    )
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText(tagged)
    await button(p, '筛选 2').click()
    await button(p, '移除条件组').last().click()
    await first.getByRole('checkbox', { name: '没有匹配的关联记录' }).click()
    await button(p, '完成').click()
    await expect(rows).toHaveCount(
      Number(
        sql(
          "select count(*) from app_products p where p.tenant_id='A' and not exists(select 1 from app_product_tags m join app_tags t on t.id=m.tag_id and t.tenant_id=m.tenant_id where m.tenant_id=p.tenant_id and m.product_id=p.id and t.name='手作')",
        ),
      ),
    )
    await expect(p.locator('tbody')).not.toContainText(tagged)
  } finally {
    if (deny) await admin(`mutation{restrictions(id:${deny},delete:true){id}}`)
    expect(
      (await editor(`mutation{products(id:${product},delete:true){id}}`)).errors,
    ).toBeUndefined()
  }
})
test('关联新增、编辑、发布、审计和删除', async ({ page: p, request }) => {
  await login(p)
  await button(p, '新增').click()
  await p.getByLabel('文章标题').fill('夏日编辑手记')
  await p.getByRole('combobox', { name: '分类', exact: true }).selectOption({ label: '旅行' })
  await p.getByRole('combobox', { name: '作者', exact: true }).selectOption({ label: '周禾' })
  await button(p, '保存').click()
  await expect(p.getByText('夏日编辑手记')).toBeVisible()
  expect(
    sql("select category_id, author_id, tenant_id from app_articles where title='夏日编辑手记'"),
  ).toBe('2|2|A')
  await p.getByText('夏日编辑手记').click()
  await p.getByLabel('文章标题').fill('夏日手记')
  await button(p, '保存').click()
  await p.getByText('夏日手记', { exact: true }).click()
  await expect(p.getByLabel('文章标题')).toBeVisible()
  await expect(button(p, '发布')).toHaveCount(0)
  const id = sql("select id from app_articles where title='夏日手记'")
  const denied = async (token: string, query: string) => {
    const res = await request.post('/graphql', {
      headers: { Authorization: 'Bearer ' + token },
      data: { query },
    })
    expect((await res.json()).errors?.length).toBeGreaterThan(0)
  }
  const publish = 'mutation{publish(id:' + id + ')}'
  await denied(env.CMS_EDITOR_TOKEN!, publish)
  await denied(
    env.CMS_EDITOR_TOKEN!,
    'mutation{articles(id:' + id + ',update:{status:"published"}){id}}',
  )
  expect(sql('select status from app_articles where id=' + id)).toBe('draft')
  await denied(env.CMS_PUBLISHER_TOKEN!, publish)
  await button(p, '提交审核').click()
  await expect(p.locator('tr').filter({ hasText: '夏日手记' })).toContainText('待审核')
  await button(p, '切换账号').click()
  await login(p, env.CMS_PUBLISHER_TOKEN)
  await p.getByText('夏日手记', { exact: true }).click()
  await button(p, '发布').click()
  await expect(p.locator('tr').filter({ hasText: '夏日手记' })).toContainText('已发布')
  expect(sql("select status from app_articles where title='夏日手记'")).toBe('published')
  await denied(env.CMS_PUBLISHER_TOKEN!, publish)
  await p.getByRole('checkbox', { name: '夏日手记' }).check()
  await button(p, '删除').click()
  await button(p, '确认删除').click()
  await expect(p.getByText('夏日手记')).toHaveCount(0)
  expect(sql("select count(*) from app_articles where title='夏日手记'")).toBe('0')
  expect(
    sql("select event from app_activity where title='夏日手记' order by id desc limit 1"),
  ).toBe('DELETE')
})
test('另一个会话实时刷新，拒绝越权修改和跨租户读写', async ({ page: p, request }) => {
  await login(p, env.CMS_READER_TOKEN)
  await p.getByRole('link', { name: '商品' }).click()
  await expect(button(p, '新增')).toHaveCount(0)
  await expect(p.getByText('手工茶杯')).toBeVisible()
  const query = async (token: string, query: string) =>
    (
      await request.post('/graphql', {
        headers: { Authorization: 'Bearer ' + token },
        data: { query },
      })
    ).json()
  const change = String.raw`mutation{products(id:1,update:{name:"实时测试\uD83D\uDE00"}){id}}`
  expect(validate(schema, parse(change))).toEqual([])
  expect((await query(env.CMS_READER_TOKEN!, change)).errors).toBeTruthy()
  expect((await query(env.CMS_OTHER_TOKEN!, change)).data.products).toEqual([])
  expect((await query(env.CMS_OTHER_TOKEN!, '{products{id}}')).data.products).toEqual([{ id: '3' }])
  expect(
    (
      await query(
        env.CMS_EDITOR_TOKEN!,
        `mutation{products(id:1,update:{category:{connect:"4"}}){id}}`,
      )
    ).errors,
  ).toBeTruthy()
  expect(sql('select category_id from app_products where id=1')).toBe('3')
  expect((await query(env.CMS_EDITOR_TOKEN!, change)).data.products).toEqual([{ id: '1' }])
  expect(sql('select name from app_products where id=1')).toBe('实时测试😀')
  await expect(p.getByText('实时测试😀', { exact: true })).toBeVisible()
  expect(
    (
      await query(
        env.CMS_EDITOR_TOKEN!,
        'mutation{a:products(id:1,update:{price:99}){id} b:products(id:2,update:{stock:-1}){id}}',
      )
    ).errors,
  ).toBeTruthy()
  const batch = `mutation {
    products(where:{stock:{gte:40}},changes:[
      {id:2,patch:{stock:99}},{id:1,patch:{stock:41}}
    ]){id stock}
  }`
  expect((await query(env.CMS_READER_TOKEN!, batch)).errors).toBeTruthy()
  expect((await query(env.CMS_EDITOR_TOKEN!, batch)).data.products).toEqual([
    { id: '1', stock: 41 },
  ])
  expect(sql('select stock from app_products where id=2')).toBe('16')
  expect(sql('select stock from app_products where id=1')).toBe('41')
  expect(
    (await query(env.CMS_EDITOR_TOKEN!, 'mutation{products(id:1,update:{stock:42}){id}}')).errors,
  ).toBeUndefined()
  expect(sql('select price from app_products where id=1')).toBe('68')
})
test('CSV 导入、批量设置库存、导出、批量删除', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '商品' }).click()
  await p.locator('input[accept=".csv"]').setInputFiles({
    name: 'items.csv',
    mimeType: 'text/csv',
    buffer: Buffer.from('id,name,price,stock\n801,新商品甲,30,5\n802,新商品乙,60,7'),
  })
  await expect(p.getByText('新商品甲')).toBeVisible()
  await p.getByRole('checkbox', { name: /新商品甲/ }).check()
  await p.getByRole('checkbox', { name: /新商品乙/ }).check()
  await button(p, '批量编辑').click()
  await p.locator('form select').first().selectOption('stock')
  await p.getByLabel('库存').fill('55')
  await button(p, '保存').click()
  await expect(p.locator('tbody tr').filter({ hasText: '新商品甲' })).toContainText('55')
  expect(sql('select sum(stock) from app_products where id in (801,802)')).toBe('110')
  for (const name of ['新商品甲', '新商品乙']) await p.getByRole('checkbox', { name }).check()
  await button(p, '更多操作').click()
  const download = p.waitForEvent('download')
  await p.getByText('导出所选或本页 CSV').click()
  const { readFileSync } = await import('node:fs')
  const csv = readFileSync(await (await download).path(), 'utf8')
  expect(csv.split('\n')).toHaveLength(3)
  expect(csv).toContain('新商品乙')
  await button(p, '删除').click()
  await button(p, '确认删除').click()
  await expect(p.getByText('新商品甲')).toHaveCount(0)
  expect(sql('select count(*) from app_products where id in (801,802)')).toBe('0')
})
function uploadDoc(
  buffer: Buffer,
  offset = 0,
  size = buffer.length,
  hash = createHash('sha256').update(buffer).digest('hex'),
) {
  const data = buffer.subarray(offset, offset + chunkSize).toString('base64')
  return {
    query:
      'mutation Chunk($sha256:String!,$size:Int!,$offset:Int!,$data:String!){uploadChunk(sha256:$sha256,size:$size,offset:$offset,data:$data)}',
    variables: { sha256: hash, size, offset, data },
  }
}
async function addAsset(p: Page, token: string, name: string, buffer: Buffer) {
  const hash = createHash('sha256').update(buffer).digest('hex')
  for (let offset = 0; offset < buffer.length; offset += chunkSize)
    expect(
      (await graphql(p, token, uploadDoc(buffer, offset, buffer.length, hash))).data.uploadChunk,
    ).toBe(Math.min(offset + chunkSize, buffer.length))
  return (
    await graphql(p, token, `mutation{assets(insert:{name:"${name}",fileData:"${hash}"}){id}}`)
  ).data.assets[0].id
}
test('图片经 GraphQL 上传并回读', async ({ page: p, request }) => {
  const result = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: {
      query:
        'mutation{assets(insert:{name:"无效媒体",fileData:"https://example.invalid/image.png"}){id}}',
    },
  })
  expect((await result.json()).errors?.length).toBeGreaterThan(0)
  expect(sql("select count(*) from app_assets where name='无效媒体'")).toBe('0')
  await login(p)
  await p.getByRole('link', { name: '文件夹' }).click()
  await button(p, '新增').click()
  await p.getByLabel('文件夹名称').fill('产品图片')
  await button(p, '保存').click()
  await expect(p.locator('tbody')).toContainText('产品图片')
  const loads: string[] = []
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch' && req.postDataJSON().query.includes('rows:assets('))
      loads.push(req.postDataJSON().query)
  })
  await p.getByRole('link', { name: '媒体库' }).click()
  const buffer = await p.locator('.brand').screenshot()
  await button(p, '新增').click()
  await p.getByLabel('名称').fill('工作台')
  await p.getByRole('combobox', { name: '文件夹' }).selectOption({ label: '产品图片' })
  await p
    .locator('input[data-asset]')
    .setInputFiles({ name: 'brand.png', mimeType: 'image/png', buffer })
  await expect(p.locator('form img.preview')).toBeVisible()
  await expect(p.locator('form img.preview')).toHaveAttribute('src', /^blob:/)
  await expect(p.getByLabel('下载文件名')).toHaveValue('brand.png')
  await p.getByLabel('描述').fill('媒体详情')
  await p.getByLabel('地点').fill('杭州')
  await button(p, '保存').click()
  await expect(p.locator('article img')).toBeVisible()
  expect(loads[0]).toContain('preview')
  expect(loads[0]).not.toMatch(/\bfileData\b/)
  expect(
    sql('select count(*) from app_assets where folder_id is not null and preview is not null'),
  ).toBe('1')
  const stored = JSON.parse(
    sql(
      "select change_data from app_events where collection='assets' and label='工作台' and event='INSERT'",
    ),
  )
  expect(stored.after.description).toBe('媒体详情')
  for (const key of ['fileData', 'fileVersion', 'uploadId', 'preview'])
    expect(stored.after).not.toHaveProperty(key)
  await p.locator('article img').click()
  const download = p.waitForEvent('download')
  await p.getByRole('link', { name: '下载原图' }).click()
  const { readFileSync } = await import('node:fs')
  const downloaded = await download
  expect(loads.some((q) => q.includes('query Detail('))).toBe(true)
  expect(loads.every((q) => !/\bfileData\b/.test(q))).toBe(true)
  expect(downloaded.suggestedFilename()).toBe('brand.png')
  expect(readFileSync(await downloaded.path())).toEqual(buffer)
  await expect(p.getByLabel('描述')).toHaveValue('媒体详情')
  const width = buffer.readUInt32BE(16),
    height = buffer.readUInt32BE(20)
  await expect(p.locator('form')).toContainText('image/png')
  await expect(p.locator('form')).toContainText(String(buffer.length))
  const where = `where:{name:{eq:"工作台"},fileSize:{eq:${buffer.length}},width:{eq:${width}},height:{eq:${height}}}`
  const details = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    `{assets(${where}){id fileSize width height mimeType}}`,
  )
  expect(details.data.assets).toEqual([
    {
      id: expect.any(String),
      fileSize: buffer.length,
      width,
      height,
      mimeType: 'image/png',
    },
  ])
  const assetId = details.data.assets[0].id
  expect(
    (
      await graphql(
        p,
        env.CMS_OTHER_TOKEN!,
        `{assets(id:${assetId}){fileSize width height mimeType}}`,
      )
    ).data.assets,
  ).toEqual([])
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{assets(id:${assetId},update:{fileSize:1}){id}}`,
      )
    ).errors,
  ).toBeTruthy()
  expect(
    sql(
      `select count(*) from app_assets where id=${assetId} and width=${width} and height=${height} and file_size=${buffer.length} and mime_type='image/png'`,
    ),
  ).toBe('1')
  await expect(p.getByLabel('地点')).toHaveValue('杭州')
  expect(sql("select uploaded_by from app_assets where name='工作台'")).toBe('editor')
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        'mutation{assets(id:1,update:{uploadedBy:"forged"}){id}}',
      )
    ).errors,
  ).toBeTruthy()
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        'mutation{assets(changes:[{id:1,patch:{fileData:"data:image/png;base64,iVBORw0KGgo="}}]){id}}',
      )
    ).errors,
  ).toBeTruthy()
  expect(sql("select file_data from app_assets where name='工作台'")).toBe(
    storedFile('data:image/png;base64,' + buffer.toString('base64')),
  )
})
test('编辑期间的变更提醒与重新加载', async ({ page: p, request }) => {
  await login(p)
  await p.getByRole('link', { name: '商品' }).click()
  await p.getByText('帆布旅行袋').click()
  await p.getByLabel('库存').fill('888')
  const res = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: { query: 'mutation{products(id:2,update:{stock:77}){id}}' },
  })
  expect((await res.json()).errors).toBeUndefined()
  await expect(button(p, '保存')).toBeDisabled()
  await expect(p.getByLabel('库存')).toHaveValue('888')
  await button(p, '重新加载').click()
  await expect(p.getByLabel('库存')).toHaveValue('77')
})
test('按分类筛选、替换标签、跨租户拒绝、删除级联', async ({ page: p, request }) => {
  await login(p)
  await p.getByRole('link', { name: '商品' }).click()
  await button(p, '筛选').click()
  await button(p, '添加条件').click()
  await p.locator('.rule select').first().selectOption('categoryId')
  await p.locator('.rule').getByRole('combobox', { name: '分类' }).selectOption({ label: '旅行' })
  await button(p, '完成').click()
  await expect(p.locator('tbody tr')).toHaveCount(1)
  const select = () => p.getByRole('checkbox', { name: '帆布旅行袋' }).check()
  await select()
  await button(p, '标签').click()
  await p.getByLabel('手作').check()
  await p.getByLabel('精选').check()
  await button(p, '保存').click()
  await expect(p.locator('dialog')).toBeHidden()
  const count = () => sql('select count(*) from app_product_tags where product_id=2')
  expect(count()).toBe('2')
  const res = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: { query: 'mutation{setProductTags(changes:[{id:2,ids:[3]}])}' },
  })
  expect((await res.json()).errors).toBeTruthy()
  expect(count()).toBe('2')
  await select()
  await button(p, '标签').click()
  await expect(p.getByLabel('精选')).toBeChecked()
  await p.getByLabel('手作').uncheck()
  const concurrent = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: { query: 'mutation{setProductTags(changes:[{id:2,expectedIds:[2,1],ids:[1]}])}' },
  })
  expect((await concurrent.json()).data.setProductTags).toBe(1)
  await button(p, '保存').click()
  await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
  expect(sql('select tag_id from app_product_tags where product_id=2')).toBe('1')
  await p.locator('dialog').getByRole('button', { name: '取消' }).click()
  const ids = Array.from({ length: 51 }, (_, i) => 500 + i)
  const tags = ids.map((id) => `{id:${id},name:"候选${id}"}`).join(',')
  const edit = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  expect((await edit(`mutation{tags(insert:[${tags}]){id}}`)).data.tags).toHaveLength(ids.length)
  expect(
    (await edit('mutation{setProductTags(changes:[{id:2,expectedIds:[1],ids:[1,550]}])}')).data
      .setProductTags,
  ).toBe(2)
  await select()
  await button(p, '标签').click()
  await expect(p.getByLabel('手作')).toBeChecked()
  await expect(p.getByLabel('精选')).not.toBeChecked()
  const last = p.getByLabel('候选550')
  await expect(last).toBeChecked()
  await last.uncheck()
  await expect(last).toBeVisible()
  await last.check()
  await p.locator('dialog').getByRole('button', { name: '取消' }).click()
  await button(p, '删除').click()
  await button(p, '确认删除').click()
  await expect(p.locator('tbody tr')).toHaveCount(0)
  expect(count()).toBe('0')
  const cleanup = await edit(`mutation{tags(where:{id:{in:[${ids}]}},delete:true){id}}`)
  expect(cleanup.data.tags).toHaveLength(ids.length)
})
test('历史版本对比、载入与显式保存', async ({ page: p }) => {
  await login(p)
  const title = '山野之间的独立建筑'
  await p.getByText(title).click()
  await p.getByLabel('文章标题').fill('建筑修订稿')
  await button(p, '保存').click()
  await p.getByText('建筑修订稿').click()
  await button(p, '历史版本').click()
  await p.locator('summary').filter({ hasText: title }).click()
  await button(p, '载入此版本').click()
  await expect(p.getByLabel('文章标题')).toHaveValue(title)
  const read = () => sql('select title from app_articles where id=12')
  expect(read()).toBe('建筑修订稿')
  await button(p, '保存').click()
  await expect(p.locator('tbody')).toContainText(title)
  expect(read()).toBe(title)
  expect(sql("select count(*) from app_activity where article_id=12 and event='UPDATE'")).toBe('2')
})
test('指定版本恢复可跨页，保存时重查版本、权限和未改字段', async ({ page: p }) => {
  const editor = (q: Operation) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const added = await editor(
    'mutation{articles(insert:{title:"历史起点",body:"正文",category:{connect:1}}){id}}',
  )
  const id = added.data.articles[0].id
  const revision = sql(`select min(id) from app_activity where article_id=${id}`)
  const count = () => sql(`select count(*) from app_activity where article_id=${id}`)
  const read = () => sql(`select title from app_articles where id=${id}`)
  const open = async () => {
    await p.goto('/#/articles/' + id)
    await button(p, '历史版本').click()
    const first = p.getByText('#' + revision + ' · 历史起点', { exact: true })
    await expect(button(p, '加载更早版本')).toBeVisible()
    await expect(first).toHaveCount(0)
    await button(p, '加载更早版本').click()
    await first.click()
    await button(p, '载入此版本').click()
    await expect(p.getByLabel('文章标题')).toHaveValue('历史起点')
    await expect(p.getByText('正在预览版本', { exact: false })).toBeVisible()
  }
  let rule = ''
  try {
    for (let i = 1; i <= 21; i++) {
      const result = await editor(
        `mutation{articles(id:${id},update:{title:"历史稿${i}",category:{connect:2}}){id}}`,
      )
      expect(result.errors).toBeUndefined()
    }
    const q =
      'mutation Replay($input:ArticlesRestore!){articles(restore:$input){id title categoryId}}'
    expect(validate(schema, parse(q))).toEqual([])
    const restore = {
      query: q,
      variables: {
        input: { id, revision, expected: { title: { eq: '历史稿21' } } },
      },
    }
    expect((await graphql(p, env.CMS_OTHER_TOKEN!, restore)).errors).toBeTruthy()
    await login(p)
    await open()
    expect(read()).toBe('历史稿21')
    const deny = await admin(
      'mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"update",fieldName:"body"}){id}}',
    )
    rule = deny.data.restrictions[0].id
    expect((await editor(restore)).errors).toBeTruthy()
    expect(count()).toBe('22')
    expect(
      (await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)).errors,
    ).toBeUndefined()
    rule = ''
    let intercepted = false
    await p.route('**/graphql', async (route) => {
      const body = route.request().postDataJSON()
      if (!intercepted && body?.query?.startsWith('mutation Restore(')) {
        intercepted = true
        expect(body.variables.input.revision).toBe(revision)
        expect(body.variables.input.expected.body).toEqual({ eq: '正文' })
        expect(
          (await editor(`mutation{articles(id:${id},update:{body:"并发修改"}){id}}`)).errors,
        ).toBeUndefined()
      }
      await route.continue()
    })
    await button(p, '保存').click()
    await expect(p.getByText('记录已变更或不可用，请取消并刷新后重试。')).toBeVisible()
    expect(intercepted).toBe(true)
    expect(read()).toBe('历史稿21')
    expect(count()).toBe('23')
    await button(p, '取消').click()
    await open()
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('历史起点')
    expect(count()).toBe('24')
    expect(
      sql(
        `select count(*) from app_articles where id=${id} and title='历史起点' and body='正文' and category_id=1 and status='draft'`,
      ),
    ).toBe('1')
    expect((await editor(`mutation{submitReview(id:${id})}`)).errors).toBeUndefined()
    expect(
      (
        await editor(
          `mutation{articles(restore:{id:${id},revision:${revision},expected:{title:{eq:"历史起点"}}}){id}}`,
        )
      ).errors,
    ).toBeTruthy()
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{articles(id:${id},delete:true){id}}`)
  }
})

test('首次订阅断线自动重连，短页不再重复读列表和计数', async ({ page: p }) => {
  let attempts = 0,
    reads = 0
  await p.route('**/graphql', async (route) => {
    const q = route.request().postDataJSON().query as string
    if (q.includes('rows:products(') && q.startsWith('subscription') && ++attempts === 1)
      return route.abort('connectionreset')
    if (q.startsWith('query') && q.includes(':products(')) reads++
    await route.continue()
  })
  await login(p)
  await p.getByRole('link', { name: '商品' }).click()
  await expect(p.getByRole('heading', { name: '商品', exact: true })).toBeVisible()
  await expect(p.getByText('实时同步')).toBeVisible({ timeout: 12000 })
  expect(attempts).toBe(2)
  expect(reads).toBe(0)
})
test('跨页关联选择、搜索和回显', async ({ page: p, request }) => {
  const rows = Array.from({ length: 60 }, (_, i) => '{id:' + (i + 200) + ',name:"作者' + i + '"}')
  const r = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: { query: 'mutation{authors(insert:[' + rows.join(',') + ']){id}}' },
  })
  expect((await r.json()).data.authors).toHaveLength(60)
  await login(p)
  await p.getByText('山野之间的独立建筑').click()
  await button(p, '加载更多').click()
  const author = p.getByRole('combobox', { name: '作者', exact: true })
  await author.selectOption({ label: '作者59' })
  await p.getByPlaceholder('搜索 作者').fill('作者58')
  await expect(author.locator('option')).toHaveCount(3)
  await expect(author).toHaveValue('259')
  await button(p, '保存').click()
  await expect(p.getByText('作者59', { exact: true })).toBeVisible()
  await p.getByText('山野之间的独立建筑').click()
  await expect(author).toHaveValue('259')
  expect(sql('select author_id from app_articles where id=12')).toBe('259')
})
test('看板按当前页分组并复用详情', async ({ page: p }) => {
  await login(p)
  await button(p, '看板').click()
  await expect(p.locator('.lane .card')).toHaveCount(10)
  for (const status of ['草稿', '已发布']) {
    const lane = p.locator('.lane').filter({ has: p.locator('h2').filter({ hasText: status }) })
    await expect(lane).toHaveCount(1)
    const n = await lane.locator('.card').count()
    expect(n).toBeGreaterThan(0)
    await expect(lane.locator('.card').filter({ hasText: status })).toHaveCount(n)
  }
  await button(p, '下一页').click()
  await expect(p.locator('.lane .card')).toHaveCount(2)
  await p.locator('.lane .card').first().click()
  await expect(button(p, '保存')).toBeVisible()
  await expect(button(p, '发布')).toHaveCount(0)
})
test('订阅拒绝失效凭证后清空会话并允许重新登录', async ({ page: p }) => {
  await login(p)
  await p.evaluate(() => {
    sessionStorage.cmsToken = 'expired'
  })
  await p.getByRole('link', { name: '商品' }).click()
  await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  await expect(p.locator('tbody')).toHaveCount(0)
  expect(await p.evaluate(() => sessionStorage.getItem('cmsToken'))).toBeNull()
  await p.getByPlaceholder('访问令牌').fill(env.CMS_READER_TOKEN!)
  await button(p, '进入工作台').click()
  await expect(p.getByText('实时同步')).toBeVisible()
  await expect(button(p, '新增')).toHaveCount(0)
})
test('切换租户后概览只统计本租户记录', async ({ page: p }) => {
  for (const [tenant, token] of [
    ['A', env.CMS_EDITOR_TOKEN!],
    ['B', env.CMS_OTHER_TOKEN!],
  ]) {
    await login(p, token)
    await p.getByRole('link', { name: '数据概览' }).click()
    for (const [label, table] of [
      ['文章', 'articles'],
      ['商品', 'products'],
    ]) {
      const count = sql('SELECT COUNT(*) FROM app_' + table + " WHERE tenant_id='" + tenant + "'")
      await expect(
        p
          .locator('a.card')
          .filter({ has: p.getByRole('heading', { name: label, exact: true }) })
          .locator('strong'),
      ).toHaveText(count)
    }
    await button(p, '切换账号').click()
    await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  }
})
type Operation = string | { query: string; variables: Record<string, unknown> }
async function graphql(p: Page, token: string, query: Operation, endpoint = '/graphql') {
  const response = await p.request.post(endpoint, {
    headers: { Authorization: 'Bearer ' + token },
    data: typeof query === 'string' ? { query } : query,
  })
  return response.json()
}
for (const [status, label] of [
  ['draft', '草稿'],
  ['suspended', '已停用'],
  ['archived', '已归档'],
]) {
  test(label + '账号终止已打开的编辑会话并阻止读写', async ({ page: p, browser }) => {
    const editor = await browser.newPage()
    await login(editor)
    await button(editor, '新增').click()
    await editor.getByLabel('文章标题').fill('不能提交')
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '账号管理' }).click()
    await expect(p.locator('tbody tr')).toHaveCount(3)
    const set = (state: string) =>
      'mutation{accounts(id:"editor",update:{status:"' + state + '"}){id}}'
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, set(status))).errors?.length).toBeGreaterThan(0)
    try {
      await p.getByText('内容编辑', { exact: true }).click()
      await p.getByRole('combobox', { name: '账号状态' }).selectOption(status)
      await button(p, '保存').click()
      await expect(editor.getByPlaceholder('访问令牌')).toBeVisible()
      expect(sql("select status from app_accounts where id='editor'")).toBe(status)
      for (const doc of ['{articles{id}}', 'mutation{articles(insert:{title:"不能提交"}){id}}']) {
        const result = await graphql(p, env.CMS_EDITOR_TOKEN!, doc)
        expect(result.errors[0].message).toBe('session expired')
        expect(result.data).toBeFalsy()
      }
      expect(sql("select count(*) from app_articles where title='不能提交'")).toBe('0')
    } finally {
      await editor.close()
      expect((await graphql(p, env.CMS_ADMIN_TOKEN!, set('active'))).data.accounts).toHaveLength(1)
    }
  })
}
async function openViews(p: Page) {
  await button(p, '更多操作').click()
  await p.getByText('保存与切换视图', { exact: true }).click()
  await expect(p.getByPlaceholder('视图名称')).toBeVisible()
}
test('批量视图复制、共享、版本冲突与删除整批回滚', async ({ page: p }) => {
  const editor = env.CMS_EDITOR_TOKEN!
  const write = (items: object[], remove = false, token = editor) => graphql(p, token, {
    query: remove
      ? 'mutation($items:[BookmarkKey!]!){deleteBookmarks(collection:"articles",items:$items)}'
      : 'mutation($items:[BookmarkInput!]!){saveBookmarks(collection:"articles",items:$items)}',
    variables: { items },
  })
  const make = (name: string) => ({ name, settings: JSON.stringify({ search: name }), audience: 'private' })
  const original = ['Batch B', 'Batch A'].map(make)
  const filter = " FROM app_bookmarks WHERE name LIKE 'Batch %'"
  const ids = () => sql('SELECT id' + filter + ' ORDER BY name DESC').split('\n')
  const state = () => sql('SELECT revision' + filter + ' ORDER BY name DESC')
  const reject = async (result: any) => {
    expect(result.errors).toHaveLength(1)
    expect(result.data).toBeNull()
  }
  try {
    const created = await write(original)
    expect(created.errors).toBeFalsy()
    const [b, a] = ids()
    expect(created.data.saveBookmarks).toEqual([b, a])
    expect(state()).toBe('1\n1')
    const foreign = await write([make('Batch Other')], false, env.CMS_READER_TOKEN!)
    const other = foreign.data.saveBookmarks[0]
    const lookup = async (id: string) => {
      const result = await graphql(p, editor, '{bookmarks(collection:"articles",id:"' + id + '"){hasMore items{id name revision}}}')
      expect(result.errors).toBeFalsy()
      return result.data.bookmarks
    }
    expect(await lookup(a)).toEqual({ hasMore: false, items: [{ id: a, name: 'Batch A', revision: 1 }] })
    for (const id of [other, 'absent']) expect(await lookup(id)).toEqual({ hasMore: false, items: [] })
    const key = (id: string, revision = 1) => ({ id, revision })
    for (const invalid of [[], [key(a), key(a)], [key(a), key(b, 2)], [key(b), key(other)]]) {
      await reject(await write(invalid, true))
      expect(ids()).toEqual([other, b, a])
    }
    await reject(await write([{ ...make('Batch X'), ...key(b) }, { ...make('Batch Y'), ...key(a, 2) }]))
    await reject(await write([{ ...make('Batch X'), ...key(b) }, make('Batch A')]))
    expect(ids()).toEqual([other, b, a])
    expect(state()).toBe('1\n1\n1')
    await login(p)
    await openViews(p)
    const select = async () => {
      for (const name of ['Batch A', 'Batch B'])
        await p.getByLabel('选择视图 ' + name, { exact: true }).check()
    }
    await select()
    await button(p, '复制所选').click()
    await expect(button(p, 'Batch A 副本')).toBeVisible()
    await expect(button(p, 'Batch B 副本')).toBeVisible()
    expect(sql('SELECT settings' + filter + " AND name LIKE '%副本' ORDER BY name")).toBe(original.map((v) => v.settings).reverse().join('\n'))
    await select()
    await p.getByLabel('共享范围').selectOption('reader')
    await button(p, '应用共享范围').click()
    await expect.poll(() => sql('SELECT count(*)' + filter + " AND audience='reader' AND revision=2")).toBe('2')
    await expect(p.getByPlaceholder('视图名称')).toBeVisible()
    const visible = await graphql(p, env.CMS_READER_TOKEN!, '{bookmarks(collection:"articles"){items{id}}}')
    expect(visible.data.bookmarks.items).toEqual([{ id: a }, { id: b }, { id: other }])
    await select()
    await button(p, '删除所选').click()
    expect(sql('SELECT count(*)' + filter)).toBe('5')
    await button(p, '确认删除').click()
    await expect(button(p, 'Batch A')).toHaveCount(0)
    await expect(button(p, 'Batch B')).toHaveCount(0)
    expect(sql('SELECT count(*)' + filter)).toBe('3')
  } finally {
    sql('DELETE' + filter)
  }
})

test('保存视图跨过两百条，末页删除后订阅退回上一页', async ({ page: p }) => {
  const rows = Array.from({ length: 201 }, (_, i) => {
    const key = String(i + 1).padStart(3, '0')
    return "('page-" + key + "','A','editor','articles','View " + key + "','private','{}')"
  })
  rows.push("('page-hidden','A','reader','articles','View 000','private','{}')",
    "('page-other','B','other','articles','View 000','team','{}')")
  sql('INSERT INTO app_bookmarks(id,tenant_id,owner_id,collection,name,audience,settings) VALUES ' + rows.join(','))
  try {
    const views = (args: string) => graphql(p, env.CMS_EDITOR_TOKEN!,
      '{bookmarks(collection:"articles"' + args + '){hasMore items{id name}}}')
    const want = sql("SELECT id FROM app_bookmarks WHERE collection='articles' AND tenant_id='A' AND (owner_id='editor' OR audience IN ('editor','team')) ORDER BY name,id").split('\n')
    expect(want).toHaveLength(201)
    for (const offset of [0, 200, 201]) {
      const result = await views(offset ? ',offset:' + offset : '')
      expect(result.errors).toBeFalsy()
      expect(result.data.bookmarks).toEqual({
        hasMore: offset === 0,
        items: want.slice(offset, offset + 200).map((id) => ({ id, name: 'View ' + id.slice(-3) })),
      })
    }
    for (const args of [',limit:0', ',limit:201', ',offset:-1']) expect((await views(args)).errors).toHaveLength(1)
    await login(p)
    await openViews(p)
    const dialog = p.getByRole('dialog')
    const nav = (name: string) => dialog.getByRole('button', { name, exact: true })
    for (let i = 1; i <= 201; i += 25) {
      await expect(nav('View ' + String(i).padStart(3, '0'))).toBeVisible()
      await expect(nav('View 000')).toHaveCount(0)
      if (i < 201) await nav('下一页').click()
    }
    await expect(nav('下一页')).toBeDisabled()
    await nav('删除视图 View 201').click()
    await expect(nav('View 200')).toBeVisible()
    await expect(nav('下一页')).toBeDisabled()
    await nav('上一页').click()
    await expect(nav('View 151')).toBeVisible()
    expect(sql("SELECT count(*) FROM app_bookmarks WHERE id LIKE 'page-%'")).toBe('202')
  } finally {
    sql("DELETE FROM app_bookmarks WHERE id LIKE 'page-%'")
  }
})

test('角色共享视图跨浏览器生效，撤销实时同步', async ({ page: p, browser }) => {
  await login(p)
  await button(p, '看板').click()
  await openViews(p)
  await p.getByPlaceholder('视图名称').fill('读者看板')
  await p.getByLabel('共享范围').selectOption('reader')
  await button(p, '保存当前视图').click()
  await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
  const id = sql("select id from app_bookmarks where name='读者看板'")
  expect(id).toBeTruthy()
  for (const token of [env.CMS_PUBLISHER_TOKEN!, env.CMS_OTHER_TOKEN!]) {
    expect(
      (await graphql(p, token, '{bookmarks(collection:"articles"){items{name}}}')).data.bookmarks
        .items,
    ).toEqual([])
  }
  const reader = await browser.newPage()
  try {
    await login(reader, env.CMS_READER_TOKEN)
    await openViews(reader)
    await button(reader, '读者看板').click()
    await expect(reader.locator('.lane')).toHaveCount(3)
    await openViews(reader)
    await expect(button(reader, '读者看板')).toBeVisible()
    await expect(reader.getByLabel('共享范围')).toHaveCount(0)
    expect(
      (await graphql(p, env.CMS_READER_TOKEN!, 'mutation{deleteBookmarks(collection:"articles",items:[{id:"' + id + '",revision:1}])}')).errors
        ?.length,
    ).toBeGreaterThan(0)
    await p.reload()
    await openViews(p)
    const patch =
      'mutation{saveBookmarks(collection:"articles",items:[{id:"' +
      id +
      '",revision:1,name:"覆盖",settings:"{}",audience:"private"}])}'
    expect((await graphql(p, env.CMS_READER_TOKEN!, patch)).errors).toBeTruthy()
    await button(p, '编辑视图 读者看板').click()
    await p.getByPlaceholder('视图名称').fill('新版读者看板')
    await button(p, '更新视图').click()
    await expect(button(reader, '新版读者看板')).toBeVisible()
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, patch)).errors).toBeTruthy()
    await button(reader, '新版读者看板').click()
    await expect(reader.locator('.lane')).toHaveCount(3)
    await openViews(reader)
    await expect(button(reader, '新版读者看板')).toBeVisible()
    await openViews(p)
    await button(p, '删除视图 新版读者看板').click()
    await expect(button(reader, '新版读者看板')).toHaveCount(0)
    expect(sql('select count(*) from app_bookmarks')).toBe('0')
  } finally {
    await reader.close()
  }
})
test('驳回重提、重复审批和跨动作回滚', async ({ page: p }) => {
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const reviewer = (q: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, q)
  const id = (await editor('mutation{articles(insert:{title:"审批并发测试"}){id}}')).data
    .articles[0].id
  const act = (name: string) => 'mutation{' + name + '(id:' + id + ')}'
  const state = () => sql('select status from app_articles where id=' + id)
  const audit = () => sql('select count(*) from app_activity where article_id=' + id)
  expect((await editor(act('submitReview'))).data.submitReview).toBe(true)
  const inbox = '{notifications(where:{articleId:{eq:' + id + '}}){id subject state}}'
  const [notice] = (await reviewer(inbox)).data.notifications
  expect(notice.subject).toBe('submitReview')
  expect((await editor(inbox)).data.notifications).toEqual([])
  expect(
    (await editor('mutation{notifications(id:' + notice.id + ',update:{state:"read"}){id}}')).data
      .notifications,
  ).toEqual([])
  expect(
    (await reviewer('mutation{notifications(id:' + notice.id + ',update:{state:"read"}){state}}'))
      .data.notifications[0].state,
  ).toBe('read')
  expect(
    (await editor('mutation{articles(id:' + id + ',update:{title:"越权"}){id}}')).data.articles,
  ).toEqual([])
  expect((await editor(act('rejectReview'))).errors).toBeTruthy()
  expect((await reviewer(act('rejectReview'))).data.rejectReview).toBe(true)
  expect(state()).toBe('draft')
  await editor(act('submitReview'))
  const before = audit()
  const delivered = () => sql('select count(*) from app_notifications where article_id=' + id)
  const initial = delivered()
  expect(
    (await reviewer('mutation{publish(id:' + id + ') rejectReview(id:' + id + ')}')).errors,
  ).toBeTruthy()
  expect(state()).toBe('review')
  expect(audit()).toBe(before)
  expect(delivered()).toBe(initial)
  const attempts = await Promise.all([reviewer(act('publish')), reviewer(act('publish'))])
  expect(attempts.filter((a) => a.data?.publish)).toHaveLength(1)
  expect(state()).toBe('published')
  expect(Number(audit())).toBe(Number(before) + 1)
  expect((await reviewer(act('unpublish'))).data.unpublish).toBe(true)
  expect(state()).toBe('draft')
  await editor('mutation{articles(id:' + id + ',delete:true){id}}')
})
test('评论提及按接收人可见范围去重，批量新增和回滚保持一致', async ({ page: p }) => {
  const editor = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const filter = " FROM app_notifications WHERE subject='mention' AND article_id=12"
  const notes = () =>
    sql('SELECT recipient,sender,message' + filter + ' ORDER BY recipient,message')
  expect(notes()).toBe('')
  await login(p)
  await p.goto('/#/articles/12')
  await button(p, '评论').click()
  const input = p.getByLabel('评论内容')
  await input.fill('长'.repeat(4000))
  await button(p, '@ 提及').click()
  await p.getByLabel('提及账号').selectOption('reader')
  await expect(p.getByText('评论过长，请缩短后再提及。')).toBeVisible()
  await expect(input).toHaveValue('长'.repeat(4000))
  await input.fill('请看')
  await p.getByLabel('提及账号').selectOption('publisher')
  await expect(input).toHaveValue('请看 @publisher ')
  const body = '请看 @publisher @publisher @other x@reader.test'
  await input.fill(body)
  await button(p, '发表评论').click()
  const preview = '请看 @内容发布者 @内容发布者 @未知用户 x@reader.test'
  await expect(p.getByText(preview, { exact: true })).toBeVisible()
  expect(sql('SELECT body FROM app_comments WHERE article_id=12')).toBe(body)
  const first = 'publisher|editor|' + body
  expect(notes()).toBe(first)
  await button(p, '编辑评论').click()
  await expect(input).toHaveValue(body)
  await input.fill('编辑这里 内容')
  await input.evaluate((el: HTMLTextAreaElement) => el.setSelectionRange(2, 4))
  await button(p, '@ 提及').click()
  await p.getByLabel('提及账号').selectOption('reader')
  await expect(input).toHaveValue('编辑 @reader 内容')
  await button(p, '更新评论').click()
  await expect(p.getByText('编辑 @内容读者 内容', { exact: true })).toBeVisible()
  expect(sql('SELECT body FROM app_comments WHERE article_id=12')).toBe('编辑 @reader 内容')
  expect(notes()).toBe(first)
  const insert =
    'comments(insert:[{article:{connect:12},body:"甲 @publisher @reader"},{article:{connect:12},body:"乙 @reader"}],returnRows:false){id}'
  const failed = await editor(
    'mutation{a:' + insert + ' b:comments(insert:{article:{connect:12},body:""}){id}}',
  )
  expect(failed.errors?.map((e: Error) => e.message)).toEqual(['operation failed'])
  expect(failed.data).toBeNull()
  expect(sql('SELECT count(*) FROM app_comments WHERE article_id=12')).toBe('1')
  expect(notes()).toBe(first)
  const rules = await admin(
    'mutation{restrictions(insert:{role:"publisher",collection:"articles",operation:"access"}){id}}',
  )
  expect(rules.errors).toBeFalsy()
  const rule = rules.data.restrictions[0].id
  try {
    const batch = await editor('mutation{' + insert + '}')
    expect(batch.errors).toBeFalsy()
    expect(batch.data.comments).toEqual([])
    expect(sql('SELECT count(*) FROM app_comments WHERE article_id=12')).toBe('3')
    expect(notes().split('\n').sort()).toEqual(
      [first, 'reader|editor|甲 @publisher @reader', 'reader|editor|乙 @reader'].sort(),
    )
  } finally {
    expect(
      (await admin('mutation{restrictions(id:' + rule + ',delete:true){id}}')).errors,
    ).toBeFalsy()
  }
  const own = await admin(
    'mutation{restrictions(insert:{role:"reader",collection:"comments",operation:"scope"}){id}}',
  )
  expect(own.errors).toBeFalsy()
  try {
    const result = await editor(
      'mutation{comments(insert:{article:{connect:12},body:"范围 @publisher @reader"}){id}}',
    )
    expect(result.errors).toBeFalsy()
    expect(notes().split('\n').sort()).toEqual(
      [
        first,
        'reader|editor|甲 @publisher @reader',
        'reader|editor|乙 @reader',
        'publisher|editor|范围 @publisher @reader',
      ].sort(),
    )
  } finally {
    expect(
      (await admin(`mutation{restrictions(id:${own.data.restrictions[0].id},delete:true){id}}`))
        .errors,
    ).toBeFalsy()
  }
  const ids = sql(
    "SELECT id FROM app_comments WHERE article_id=12 AND author='editor' ORDER BY id",
  ).split('\n')
  expect(ids).toHaveLength(4)
  expect(
    (
      await editor(
        'mutation{comments(where:{id:{in:[' + ids + ']}},expectedCount:4,delete:true){id}}',
      )
    ).errors,
  ).toBeFalsy()
  sql('DELETE' + filter + " AND sender='editor'")
})
for (const recipient of ['editor', 'reader']) {
  test('提及通知按收件人目录权限显示姓名 ' + recipient, async ({ page: p }) => {
    const body = recipient + ' 通知 @reader @editor @reader @other x@editor.test'
    const editor = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
    const created = await editor(
      'mutation{comments(insert:{article:{connect:12},body:"' + body + '"}){id}}',
    )
    expect(created.errors).toBeFalsy()
    const id = created.data.comments[0].id
    const filter = " FROM app_notifications WHERE article_id=12 AND subject='mention' AND message='" + body + "'"
    try {
      expect(sql('SELECT recipient' + filter + ' ORDER BY recipient')).toBe('editor\nreader')
      const note = sql('SELECT id' + filter + " AND recipient='" + recipient + "'")
      const lookups: string[][] = []
      p.on('request', (req) => {
        if (req.method() !== 'POST' || new URL(req.url()).pathname !== '/graphql') return
        const { query, variables } = req.postDataJSON()
        if (query?.startsWith('query MentionNames')) lookups.push(variables.where.id.in)
      })
      const canRead = recipient === 'editor'
      await login(p, canRead ? env.CMS_EDITOR_TOKEN : env.CMS_READER_TOKEN)
      await p.goto('/#/notifications/' + note)
      const dialog = p.getByRole('dialog')
      const preview = canRead
        ? 'editor 通知 @内容读者 @内容编辑 @内容读者 @未知用户 x@editor.test'
        : 'reader 通知 @未知用户 @未知用户 @未知用户 @未知用户 x@editor.test'
      await expect(dialog.getByText(preview, { exact: true })).toBeVisible()
      await expect(dialog.getByText(body, { exact: true })).toHaveCount(0)
      const batch = ['editor', 'other', 'reader']
      expect(lookups).toEqual(canRead ? [batch] : [])
      await p.goto('/#/notifications')
      await button(p, 'English').click()
      await expect(button(p, 'Inbox')).toBeVisible()
      await p.goto('/#/notifications/' + note)
      await expect(dialog.getByText(preview.replaceAll('未知用户', 'Unknown User'), { exact: true })).toBeVisible()
      expect(lookups).toEqual(canRead ? [batch, batch] : [])
      expect(sql('SELECT state' + filter + ' ORDER BY recipient')).toBe('unread\nunread')
    } finally {
      expect((await editor('mutation{comments(id:' + id + ',delete:true){id}}')).errors).toBeFalsy()
      sql('DELETE' + filter)
    }
  })
}
test('提及通知定位旧评论，撤权后隐藏，删除保留原通知', async ({ page: p }) => {
  const editor = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const body = '旧评论 @reader'
  const created = await editor('mutation{comments(insert:{article:{connect:12},body:"' + body + '"}){id}}')
  expect(created.errors).toBeFalsy()
  const id = created.data.comments[0].id
  const note = sql("SELECT id FROM app_notifications WHERE recipient='reader' AND comment_id=" + id)
  expect(note).toMatch(/^\d+$/)
  const source = ' FROM app_notifications WHERE id=' + note
  const newer = Array.from({ length: 51 }, (_, i) => '{article:{connect:12},body:"后续评论' + i + '"}')
  const url = '/#/articles/12?comment=' + id
  try {
    expect((await editor('mutation{comments(insert:[' + newer.join(',') + '],returnRows:false){id}}')).errors).toBeFalsy()
    expect(sql('SELECT count(*) FROM app_comments WHERE article_id=12 AND id>' + id)).toBe('51')
    expect((await editor('mutation{comments(id:' + id + ',update:{body:"定位修订"}){id}}')).errors).toBeFalsy()
    await login(p, env.CMS_READER_TOKEN)
    await p.goto('/#/notifications/' + note)
    const link = p.getByRole('dialog').getByRole('link', { name: sql('SELECT title FROM app_articles WHERE id=12') })
    await expect(link).toHaveAttribute('href', url.slice(1))
    await link.click()
    const current = p.getByText('定位修订', { exact: true })
    const recent = p.getByText('后续评论50', { exact: true })
    await expect(current).toBeVisible()
    await expect(recent).toHaveCount(0)
    await p.getByRole('link', { name: '查看最近评论' }).click()
    await expect(recent).toBeVisible()
    await expect(current).toHaveCount(0)
    await p.goto('/#/articles/11?comment=' + id)
    await expect(p.getByText('评论不可用')).toBeVisible()
    await expect(current).toHaveCount(0)
    await p.goto(url)
    await expect(current).toBeVisible()
    const rule = await admin('mutation{restrictions(insert:{role:"reader",collection:"comments",operation:"scope"}){id}}')
    expect(rule.errors).toBeFalsy()
    try {
      await expect(p.getByText('评论不可用')).toBeVisible()
      await expect(current).toHaveCount(0)
    } finally {
      expect((await admin('mutation{restrictions(id:' + rule.data.restrictions[0].id + ',delete:true){id}}')).errors).toBeFalsy()
    }
    await p.reload()
    await expect(current).toBeVisible()
    expect((await editor('mutation{comments(id:' + id + ',delete:true){id}}')).errors).toBeFalsy()
    await expect(p.getByText('评论不可用')).toBeVisible()
    expect(sql('SELECT message,state' + source + ' AND comment_id IS NULL')).toBe(body + '|unread')
    await p.goto('/#/notifications/' + note)
    await expect(link).toHaveAttribute('href', '#/articles/12')
  } finally {
    sql("DELETE FROM app_comments WHERE article_id=12 AND author='editor' AND (id=" + id + " OR body LIKE '后续评论%')")
    sql('DELETE' + source)
  }
})
test('评论作者限制、修改删除和租户隔离', async ({ page: p }) => {
  await login(p)
  await p.goto('/#/articles/12')
  await button(p, '评论').click()
  await p.getByLabel('评论内容').fill('添加新评论')
  await button(p, '发表评论').click()
  await expect(p.getByText('添加新评论', { exact: true })).toBeVisible()
  const id = sql("select id from app_comments where body='添加新评论' and author='editor'")
  expect(id).toBeTruthy()
  for (const token of [env.CMS_PUBLISHER_TOKEN!, env.CMS_OTHER_TOKEN!]) {
    const res = await graphql(
      p,
      token,
      'mutation{comments(id:' + id + ',update:{body:"越权"}){id}}',
    )
    expect(res.data.comments).toEqual([])
  }
  expect((await graphql(p, env.CMS_OTHER_TOKEN!, '{comments{id}}')).data.comments).toEqual([])
  await button(p, '编辑评论').click()
  await p.getByLabel('评论内容').fill('修订评论')
  await button(p, '更新评论').click()
  await expect(p.getByText('修订评论', { exact: true })).toBeVisible()
  await button(p, '删除评论').click()
  await expect(button(p, '删除评论')).toHaveCount(0)
  expect(sql('select count(*) from app_comments')).toBe('0')
})
test('日历按月读取、跨月翻页与新增日期预填', async ({ page: p }) => {
  await login(p)
  await button(p, '日历').click()
  await p.getByLabel('月份').fill('2026-04')
  await expect(button(p, '山野之间的独立建筑')).toBeVisible()
  await button(p, '上个月').click()
  await expect(button(p, '一张海报里的城市记忆')).toBeVisible()
  await expect(button(p, '山野之间的独立建筑')).toHaveCount(0)
  await button(p, '新增于 2026-03-22').click()
  await expect(p.locator('input[type=date]')).toHaveValue('2026-03-22')
})
test('内容语言按租户配置，当前文章同步更新并保护已有译文', async ({ page: p, browser }) => {
  const admin = env.CMS_ADMIN_TOKEN!
  const run = async (doc: string, token = admin) => {
    expect(validate(schema, parse(doc))).toEqual([])
    return graphql(p, token, doc)
  }
  const before = (await run('{languageRevision languages{code}}', env.CMS_OTHER_TOKEN!)).data
  const add = 'mutation{languages(insert:{code:"pt-BR"}){id}}'
  const translate =
    'mutation{translations(insert:{article:{connect:12},locale:"pt-BR",title:"Casa"}){id}}'
  await login(p)
  await p.goto('/#/articles/12')
  await button(p, '内容翻译').click()
  const link = p.getByRole('link', { name: '新增翻译 · pt-BR' })
  await expect(p.getByRole('link', { name: '新增翻译 · en' })).toBeVisible()
  await expect(link).toHaveCount(0)
  expect((await run(add, env.CMS_EDITOR_TOKEN!)).errors).toBeTruthy()
  expect((await run(add.replace('pt-BR', 'bad_tag!'))).errors).toBeTruthy()
  expect((await run(translate)).errors).toBeTruthy()
  // Fill the first page before adding the language selected by the editor.
  const codes = Array.from({ length: 196 }, (_, i) => '{code:"en-x-t' + i + '"}')
  const batch = await run('mutation{languages(insert:[' + codes.join(',') + ']){id}}')
  expect(batch.data.languages).toHaveLength(codes.length)
  const ids = batch.data.languages.map((r: { id: string }) => r.id)
  const settings = await browser.newPage()
  try {
    await login(settings, admin)
    await settings.getByRole('link', { name: '内容语言', exact: true }).click()
    await button(settings, '新增').click()
    await settings.getByLabel('语言标识').fill('pt-BR')
    await settings.getByLabel('书写方向').selectOption({ label: '从左到右' })
    await button(settings, '保存').click()
    await expect(settings.getByText('pt-BR', { exact: true })).toBeVisible()
    await expect(link).toBeVisible()
    const id = sql("select id from app_languages where tenant_id='A' and code='pt-BR'")
    const options = p
      .getByRole('group', { name: '译文编辑' })
      .getByLabel('语言 1')
      .locator('option')
    const codes = () =>
      options.evaluateAll((items) =>
        items.map((o) => (o as HTMLOptionElement).value).filter(Boolean),
      )
    await expect.poll(async () => (await codes()).length).toBe(201)
    const ordered = () =>
      sql(
        "select code from app_languages where tenant_id='A' order by case when position is null then 1 else 0 end,position,id",
      ).split('\n')
    expect(await codes()).toEqual(ordered())
    expect((await run(`mutation{languages(id:${id},update:{position:-1}){id}}`)).errors).toBeFalsy()
    await expect.poll(codes).toEqual(ordered())
    expect((await codes())[0]).toBe('pt-BR')
    expect((await run(add)).errors).toBeTruthy()
    expect((await run('{languageRevision languages{code}}', env.CMS_OTHER_TOKEN!)).data).toEqual(
      before,
    )
    await link.click()
    await expect(p.getByLabel('译文语言')).toHaveValue('pt-BR')
    await expect(p.getByLabel('译文标题')).toHaveAttribute('lang', 'pt-BR')
    await expect(p.getByLabel('译文正文')).toHaveAttribute('dir', 'ltr')
    const changeDirection = (value: string) =>
      run(`mutation{languages(id:${id},update:{direction:"${value}"}){id}}`)
    expect((await changeDirection('RTL')).errors).toBeTruthy()
    await p.getByLabel('译文标题').fill('Casa')
    expect((await changeDirection('auto')).errors).toBeFalsy()
    await expect(p.getByLabel('译文标题')).toHaveAttribute('dir', 'auto')
    await expect(p.getByLabel('译文标题')).toHaveValue('Casa')
    expect(sql('select direction from app_languages where id=' + id)).toBe('auto')
    await button(p, '保存').click()
    await expect(p.getByText('Casa', { exact: true })).toBeVisible()
    const translation = sql(
      "select id from app_translations where article_id=12 and locale='pt-BR'",
    )
    // The last locale has a complete translation beyond the first 200 rows.
    const tags = ['en', 'ja', 'fr', 'de', ...Array.from({ length: 196 }, (_, i) => 'en-x-t' + i)]
    const drafts = tags.map(
      (code) =>
        `{article:{connect:12},locale:"${code}",title:"Title"${code === tags.at(-1) ? ',body:"Complete"' : ''}}`,
    )
    const written = await run(`mutation{translations(insert:[${drafts}]){id}}`)
    expect(written.data.translations).toHaveLength(200)
    try {
      const pages: string[] = []
      p.on('request', (r) => {
        if (r.method() !== 'POST' || !r.url().endsWith('/graphql')) return
        const { query, variables } = r.postDataJSON()
        if (query?.includes('rows:translations(') && query.includes('countBody'))
          pages.push(variables.after ?? '')
      })
      await p.goto('/#/articles/12')
      await button(p, '内容翻译').click()
      const dialog = p.getByRole('group', { name: '译文编辑' })
      await expect(dialog.getByLabel('语言 1').locator('option[value="en-x-t195"]')).toHaveText(
        'en-x-t195 · 2/2',
      )
      expect(pages).toHaveLength(2)
      expect(pages[0]).toBe('')
      expect(pages[1]).not.toBe('')
      expect((await changeDirection('rtl')).errors).toBeFalsy()
      await expect(dialog.getByLabel('语言 1')).toHaveValue('pt-BR')
      await expect(dialog.getByLabel('译文标题').first()).toHaveAttribute('dir', 'rtl')
      await expect(dialog.getByLabel('译文标题').nth(1)).toHaveAttribute('dir', 'auto')
    } finally {
      const keys = written.data.translations.map((r: { id: string }) => r.id)
      const cleared = await run(`mutation{translations(where:{id:{in:[${keys}]}},delete:true){id}}`)
      expect(cleared.data.translations).toHaveLength(200)
    }
    const remove = 'mutation{languages(id:' + id + ',delete:true){id}}'
    expect((await run(remove)).errors).toBeTruthy()
    expect(
      (await run('mutation{languages(id:' + id + ',update:{code:"it"}){id}}')).errors,
    ).toBeTruthy()
    expect(
      (await run('mutation{translations(id:' + translation + ',delete:true){id}}')).data
        .translations,
    ).toHaveLength(1)
    await button(p, '内容翻译').click()
    await button(p, '内容翻译').click()
    await expect(link).toBeVisible()
    expect((await run(remove)).data.languages).toHaveLength(1)
    await expect(link).toHaveCount(0)
  } finally {
    const removed = await run(
      'mutation{languages(where:{id:{in:[' + ids.join(',') + ']}},delete:true){id}}',
    )
    expect(removed.data.languages).toHaveLength(ids.length)
    await settings.close()
  }
})
test('内容语言手动排序同步到只读选项，保留译文选择和草稿', async ({ page: p, browser }) => {
  const admin = await browser.newPage()
  const call = (doc: string, token = env.CMS_ADMIN_TOKEN!) => graphql(p, token, doc)
  const move = 'mutation{languages(id:3,moveTo:2){id}}'
  const order = () =>
    sql("select code from app_languages where tenant_id='A' order by position,id").split('\n')
  const meta = async (token: string) => {
    const doc = '{cms{name sortField fields{name manualOrder}}}'
    expect(validate(schema, parse(doc))).toEqual([])
    const { data } = await call(doc, token)
    const info = data.cms.find((c: any) => c.name === 'languages')
    return [info.sortField, info.fields.filter((f: any) => f.manualOrder).map((f: any) => f.name)]
  }
  try {
    await login(p)
    expect(await meta(env.CMS_EDITOR_TOKEN!)).toEqual(['position', []])
    expect(await meta(env.CMS_ADMIN_TOKEN!)).toEqual(['position', ['position']])
    expect((await call(move, env.CMS_EDITOR_TOKEN!)).errors).toBeTruthy()
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    const pair = p.getByRole('group', { name: '译文编辑' })
    const lang = pair.getByLabel('语言 1')
    const codes = () =>
      lang
        .locator('option')
        .evaluateAll((opts) => opts.map((o) => (o as HTMLOptionElement).value).filter(Boolean))
    await expect.poll(codes).toEqual(['en', 'ja', 'fr', 'de'])
    await pair.locator('input[lang="ja"]').fill('家')
    await login(admin, env.CMS_ADMIN_TOKEN!)
    await admin.getByRole('link', { name: '内容语言', exact: true }).click()
    await button(admin, '手动排序').click()
    await button(admin, '上移 · fr').click()
    await expect.poll(codes).toEqual(['en', 'fr', 'ja', 'de'])
    expect(order()).toEqual(await codes())
    expect(sql("select count(position) from app_languages where tenant_id='B'")).toBe('0')
    await expect(pair.getByLabel('语言 2')).toHaveValue('ja')
    await expect(pair.locator('input[lang="ja"]')).toHaveValue('家')
    await button(p, '取消').click()
    await p.reload()
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(pair.getByLabel('语言 2')).toHaveValue('fr')
  } finally {
    await admin.close()
    expect(
      (await call('mutation{languages(where:{id:{in:[1,2,3,4]}},update:{position:null}){id}}'))
        .errors,
    ).toBeFalsy()
  }
})
test('译文校验展开折叠面板，定位隐藏语言并保留未保存值', async ({ page: p }) => {
  await login(p)
  await p.goto('/#/articles/12')
  const toggle = button(p, '内容翻译')
  const save = button(p, '保存')
  await toggle.click()
  const pair = p.getByRole('group', { name: '译文编辑' })
  const first = pair.getByLabel('语言 1')
  const second = pair.getByLabel('语言 2')
  const edit = (code: string) => pair.locator('input[lang="' + code + '"]')
  const body = (code: string) => pair.locator('textarea[lang="' + code + '"]')
  const sent: string[] = []
  p.on('request', (r) => {
    if (
      r.method() === 'POST' &&
      r.url().endsWith('/graphql') &&
      r.postDataJSON()?.query?.startsWith('mutation')
    )
      sent.push(r.postDataJSON().query)
  })
  const count = () => sql('select count(*) from app_translations where article_id=12')
  try {
    await body('en').fill('Draft')
    await second.selectOption('fr')
    await edit('fr').fill('   ')
    await body('fr').fill('Texte')
    await first.selectOption('de')
    await second.selectOption('ja')
    await toggle.click()
    await expect(pair).toBeHidden()
    await save.click()
    await expect(edit('en')).toBeFocused()
    await expect(edit('en')).toHaveAttribute('aria-invalid', 'true')
    await expect(body('en')).toHaveValue('Draft')
    await expect(pair.getByRole('alert').getByRole('button')).toHaveCount(2)
    await pair.getByRole('button', { name: 'fr · 请填写 译文标题' }).press('Enter')
    await expect(edit('fr')).toBeFocused()
    await edit('fr').fill('Maison')
    await expect(pair.getByRole('alert').getByRole('button')).toHaveCount(1)
    await p.setViewportSize({ width: 390, height: 844 })
    await save.click()
    await expect(edit('en')).toBeFocused()
    expect(sent).toHaveLength(0)
    expect(count()).toBe('0')
    await edit('en').fill('Home')
    await expect(pair.getByRole('alert')).toHaveCount(0)
    await save.click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(sent).toHaveLength(1)
    expect(
      sql('select locale,title,body from app_translations where article_id=12 order by locale'),
    ).toBe('en|Home|Draft\nfr|Maison|Texte')
    await p.goto('/#/articles/12')
    await toggle.click()
    await edit('en').fill('')
    await first.selectOption('ja')
    await save.click()
    await expect(edit('en')).toBeFocused()
    expect(sent).toHaveLength(1)
    await button(p, '放弃译文修改').click()
    await expect(edit('en')).toHaveValue('Home')
    await expect(pair.getByRole('alert')).toHaveCount(0)
    await edit('en').fill('Retained')
    await first.selectOption('fr')
    await edit('fr').fill('Local')
    await first.selectOption('ja')
    await toggle.click()
    const id = sql("select id from app_translations where article_id=12 and locale='fr'")
    const updated = await graphql(
      p,
      env.CMS_ADMIN_TOKEN!,
      `mutation{translations(id:${id},update:{title:"Remote"}){id}}`,
    )
    expect(updated.errors).toBeFalsy()
    const probes: string[] = []
    p.on('request', (r) => {
      if (r.method() !== 'POST' || !r.url().endsWith('/graphql')) return
      const { query, variables } = r.postDataJSON()
      if (query?.includes('rows:translations(') && variables?.where?.or) probes.push(query)
    })
    await save.click()
    await expect(p.getByRole('dialog').getByRole('alert')).toBeVisible()
    expect(probes).toHaveLength(1)
    expect(probes[0]).toMatch(/\)\s*\{\s*id\s*\}/)
    await expect(first).toHaveValue('fr')
    await expect(edit('fr')).toHaveValue('Local')
    await first.selectOption('en')
    await expect(edit('en')).toHaveValue('Retained')
    expect(sql('select title from app_translations where article_id=12 order by locale')).toBe(
      'Home\nRemote',
    )
  } finally {
    await graphql(
      p,
      env.CMS_ADMIN_TOKEN!,
      'mutation{translations(where:{articleId:{eq:12}},delete:true){id}}',
    )
  }
})
test('翻译设置按字段映射语言名称和方向，重命名时保留草稿与关联键', async ({ page: p }) => {
  await login(p, env.CMS_ADMIN_TOKEN!)
  const run = (doc: string, token = env.CMS_ADMIN_TOKEN!) => {
    expect(validate(schema, parse(doc))).toEqual([])
    return graphql(p, token, doc)
  }
  const update = (patch: string) =>
    run('mutation{translationSettings(id:1,update:{' + patch + '}){id}}')
  const language = (patch: string) =>
    run('mutation{languages(id:1,update:{' + patch + '}){id code name direction}}')
  const read =
    '{languageRevision languages{code name} translationSettings{languageField languageDirectionField}}'
  const other = (await run(read, env.CMS_OTHER_TOKEN!)).data
  for (const key of ['languageField', 'languageDirectionField'])
    expect((await update(key + ':"tenant_id"')).errors).toBeTruthy()
  try {
    expect((await language('name:"英语",direction:"rtl"')).errors).toBeFalsy()
    await p.getByRole('link', { name: '翻译设置', exact: true }).click()
    await p.getByText('translations.articleId', { exact: true }).click()
    const label = p.getByLabel('语言名称字段')
    const direction = p.getByLabel('书写方向字段')
    await expect(label).toHaveValue('code')
    await expect(direction).toHaveValue('direction')
    await label.selectOption({ label: '语言名称' })
    await direction.selectOption('code')
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(
      sql(
        "select language_field,language_direction_field from app_translation_settings where tenant_id='A'",
      ),
    ).toBe('name|code')
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    const pair = p.getByRole('group', { name: '译文编辑' })
    const first = pair.getByLabel('语言 1')
    const option = first.locator('option[value="en"]')
    await expect(option).toContainText('英语')
    await expect(first.locator('option[value="ja"]')).toContainText('ja')
    const input = pair.locator('input[lang="en"]')
    await expect(input).toHaveAttribute('dir', 'auto')
    await input.fill('Draft')
    expect((await language('name:"English"')).errors).toBeFalsy()
    await expect(option).toContainText('English')
    await expect(input).toHaveValue('Draft')
    await expect(first).toHaveValue('en')
    await expect(pair.getByText('待保存 · English')).toBeVisible()
    expect((await run(read, env.CMS_OTHER_TOKEN!)).data).toEqual(other)
    await button(p, '取消').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect((await update('languageDirectionField:"direction"')).errors).toBeFalsy()
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(input).toHaveAttribute('dir', 'rtl')
    await expect(input).toHaveValue('')
    expect((await language('name:null')).errors).toBeFalsy()
    await expect(option).toHaveText(/^en ·/)
    expect((await update('languageField:null,languageDirectionField:null')).errors).toBeFalsy()
    await button(p, '内容翻译').click()
    await button(p, '内容翻译').click()
    await expect(option).toHaveText(/^1 ·/)
    await expect(first).toHaveValue('en')
    await expect(input).toHaveAttribute('dir', 'auto')
  } finally {
    expect((await language('name:null,direction:"auto"')).errors).toBeFalsy()
    expect(
      (await update('languageField:"code",languageDirectionField:"direction"')).errors,
    ).toBeFalsy()
  }
})
test('翻译设置按租户保存，内嵌编辑按控件宽度切换布局并保留草稿', async ({ page: p }) => {
  await login(p, env.CMS_ADMIN_TOKEN!)
  const run = (doc: string, token = env.CMS_ADMIN_TOKEN!) => graphql(p, token, doc)
  const read = '{translationSettings{fieldName locale languagePriority initialLayout}}'
  const update = (patch: string) => 'mutation{translationSettings(id:1,update:{' + patch + '}){id}}'
  const other = (await run(read, env.CMS_OTHER_TOKEN!)).data
  expect(other.translationSettings).toEqual([
    {
      fieldName: 'translations.articleId',
      locale: null,
      languagePriority: 'field',
      initialLayout: 'single',
    },
  ])
  const stored = () =>
    sql(
      "select locale,language_priority,initial_layout from app_translation_settings where tenant_id='A'",
    )
  expect((await run(update('locale:"fr"'), env.CMS_EDITOR_TOKEN!)).errors).toBeTruthy()
  expect((await run(update('locale:"zz"'))).errors).toBeTruthy()
  const pair = p.getByRole('group', { name: '译文编辑' })
  const first = pair.getByLabel('语言 1')
  const second = pair.getByLabel('语言 2')
  const split = button(p, '双栏')
  const payloads: string[][] = []
  p.on('request', (r) => {
    if (r.method() !== 'POST' || !r.url().endsWith('/graphql')) return
    const { query, variables } = r.postDataJSON()
    if (query?.includes('rows:translations(') && variables?.where?.locale?.in)
      payloads.push(variables.where.locale.in)
  })
  try {
    await p.getByRole('link', { name: '翻译设置', exact: true }).click()
    await p.getByText('translations.articleId', { exact: true }).click()
    await p.getByRole('combobox', { name: '默认语言' }).selectOption('fr')
    await p.getByLabel('语言优先级').selectOption({ label: '默认语言优先' })
    await p.getByLabel('初始布局').selectOption({ label: '单栏' })
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(stored()).toBe('fr|field|single')
    expect((await run(read, env.CMS_OTHER_TOKEN!)).data).toEqual(other)
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(first).toHaveValue('fr')
    await expect(second).toHaveCount(0)
    await pair.locator('input[lang="fr"]').fill('Maison')
    expect(payloads).toEqual([['fr']])
    await split.click()
    await expect(second).toHaveValue('en')
    await pair.locator('input[lang="en"]').fill('Home')
    const grid = pair.locator('div.grid').first()
    const width = await grid.evaluate((el) => el.clientWidth)
    const outer = await p
      .getByRole('dialog')
      .locator('.panel')
      .first()
      .evaluate((el) => el.clientWidth)
    for (const size of [960, 961]) {
      await p.setViewportSize({ width: size + outer - width, height: 850 })
      await expect.poll(() => grid.evaluate((el) => el.clientWidth)).toBe(size)
      await expect(second).toHaveCount(size === 960 ? 0 : 1)
      await expect(split).toHaveCount(size === 960 ? 0 : 1)
      await expect(pair.locator('input[lang="fr"]')).toHaveValue('Maison')
    }
    await expect(pair.locator('input[lang="en"]')).toHaveValue('Home')
    await split.click()
    await first.selectOption('en')
    await split.click()
    await expect(second).toHaveValue('fr')
    await expect(pair.locator('input[lang="fr"]')).toHaveValue('Maison')
    expect(payloads).toEqual([['fr'], ['en']])
    await button(p, '取消').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect((await run(update('languagePriority:"user",initialLayout:"split"'))).errors).toBeFalsy()
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(first).toHaveValue('en')
    await expect(second).toHaveValue('fr')
    expect((await run(update('locale:"en"'))).errors).toBeFalsy()
    await button(p, '内容翻译').click()
    await button(p, '内容翻译').click()
    await expect(first).toHaveValue('en')
    await expect(second).toHaveValue('ja')
  } finally {
    expect(
      (await run(update('locale:null,languagePriority:"user",initialLayout:"split"'))).errors,
    ).toBeFalsy()
  }
})
test('翻译设置只有一种语言时禁用分栏，恢复选项保留草稿', async ({ page: p }) => {
  await login(p)
  const run = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const remove = 'mutation{languages(where:{code:{in:["ja","fr","de"]}},delete:true){id}}'
  const restore = 'mutation{languages(insert:[{code:"ja"},{code:"fr"},{code:"de"}]){id}}'
  const removed = await run(remove)
  let restored = false
  try {
    expect(removed.data.languages).toHaveLength(3)
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    const pair = p.getByRole('group', { name: '译文编辑' })
    await expect(pair.getByLabel('语言 1')).toHaveValue('en')
    await expect(pair.getByLabel('语言 2')).toHaveCount(0)
    await expect(button(p, '双栏')).toHaveCount(0)
    await pair.getByLabel('译文标题').fill('Draft')
    expect((await run(restore)).data.languages).toHaveLength(3)
    restored = true
    await expect(button(p, '双栏')).toBeVisible()
    await expect(pair.getByLabel('语言 2')).toHaveValue('ja')
    await expect(pair.locator('input[lang="en"]')).toHaveValue('Draft')
    await button(p, '取消').click()
    expect(sql('select count(*) from app_translations where article_id=12')).toBe('0')
  } finally {
    if (!restored && removed.data?.languages?.length) await run(restore)
  }
})
test('并排翻译优先选择工作台语言，当前草稿保留所选语言', async ({ page: p }) => {
  await login(p)
  const run = async (doc: string) => {
    expect(validate(schema, parse(doc))).toEqual([])
    return graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  }
  const created = await run('mutation{languages(insert:[{code:"zh-CN"},{code:"en-US"}]){id}}')
  const ids = created.data.languages.map((r: { id: string }) => r.id)
  try {
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(p.getByRole('link', { name: '新增翻译 · zh-CN' })).toBeVisible()
    const dialog = p.getByRole('group', { name: /译文编辑|Translation editor/ })
    await expect(dialog.getByLabel('语言 1')).toHaveValue('zh-CN')
    await expect(dialog.getByLabel('语言 2')).toHaveValue('en')
    await dialog.getByLabel('语言 1').selectOption('fr')
    await dialog.getByLabel('语言 2').selectOption('zh-CN')
    const french = dialog.locator('input[lang="fr"]')
    await french.fill('Brouillon')
    await expect(dialog.getByText('待保存 · fr')).toBeVisible()
    await run('mutation{languages(id:' + ids[0] + ',update:{direction:"rtl"}){id}}')
    await expect(dialog.getByLabel('译文标题').nth(1)).toHaveAttribute('dir', 'rtl')
    await expect(dialog.getByLabel('语言 1')).toHaveValue('fr')
    await expect(french).toHaveValue('Brouillon')
    await button(p, '取消').click()
    await p.goto('/#/articles')
    await button(p, 'English').click()
    await p.goto('/#/articles/12')
    await button(p, 'Translations').click()
    await expect(dialog.getByLabel('Language 1')).toHaveValue('en-US')
    await expect(dialog.getByLabel('Language 2')).toHaveValue('en')
    const removed = await run('mutation{languages(id:' + ids[1] + ',delete:true){id}}')
    expect(removed.data.languages).toHaveLength(1)
    await expect(p.getByRole('link', { name: 'New translation · en-US' })).toHaveCount(0)
    await button(p, 'Translations').click()
    await button(p, 'Translations').click()
    await expect(dialog.getByLabel('Language 1')).toHaveValue('en')
    await expect(dialog.getByLabel('Language 2')).toHaveValue('ja')
  } finally {
    const cleared = await run(
      'mutation{languages(where:{id:{in:[' + ids.join(',') + ']}},delete:true){id}}',
    )
    expect(cleared.errors).toBeFalsy()
  }
})
test('并排翻译跨语言保留草稿，同一事务写入并拒绝过期修改', async ({ page: p }) => {
  const run = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const current = () =>
    sql('select locale,title,body from app_translations where article_id=12 order by locale')
  await login(p)
  await p.goto('/#/articles/12')
  await button(p, '内容翻译').click()
  const pair = p.getByRole('group', { name: '译文编辑' })
  const title = pair.getByLabel('译文标题')
  const save = button(p, '保存')
  const edits: string[] = []
  p.on('request', (r) => {
    if (r.method() !== 'POST' || !r.url().endsWith('/graphql')) return
    const doc = r.postDataJSON()?.query
    if (doc?.startsWith('mutation Edit(')) edits.push(doc)
  })
  try {
    await expect(pair.getByText('0 / 2')).toHaveCount(2)
    await expect(button(p, '放弃译文修改')).toHaveCount(0)
    await expect(pair.getByLabel('语言 1').locator('option:has-text("ja")')).toBeDisabled()
    await title.first().fill('House')
    await expect(pair.getByText('1 / 2')).toBeVisible()
    await pair.getByLabel('语言 2').selectOption('fr')
    await title.nth(1).fill('Maison')
    await pair.getByLabel('语言 2').selectOption('ja')
    await expect(title.nth(1)).toHaveValue('')
    await expect(pair.getByText('待保存 · en, fr')).toBeVisible()
    await pair.getByLabel('语言 2').selectOption('fr')
    await expect(title.nth(1)).toHaveValue('Maison')
    await expect(button(p, '放弃译文修改')).toBeVisible()
    expect(edits).toHaveLength(0)
    await save.click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(p.getByRole('link', { name: /fr · Maison/ })).toBeVisible()
    expect(current()).toContain('House')
    expect(edits).toHaveLength(1)
    await title.first().fill('Home')
    await pair.getByLabel('语言 2').selectOption('de')
    await title.nth(1).fill('Haus')
    await pair.getByLabel('译文正文').nth(1).fill('Eine Geschichte')
    await expect(pair.getByText('2 / 2')).toBeVisible()
    await expect(button(p, '放弃译文修改')).toBeVisible()
    expect(edits).toHaveLength(1)
    await save.click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    await p.goto('/#/articles/12')
    await button(p, '内容翻译').click()
    await expect(p.getByRole('link', { name: /de · Haus/ })).toBeVisible()
    expect(current()).toContain('Eine Geschichte')
    expect(edits).toHaveLength(2)
    expect(edits[1]).toContain('changes:')
    expect(edits[1]).toContain('insert:')
    for (const doc of edits) expect(validate(schema, parse(doc))).toEqual([])
    await p.setViewportSize({ width: 390, height: 844 })
    await expect(title.first()).toHaveValue('Home')
    await expect(title).toHaveCount(1)
    expect(await pair.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true)
    await pair.getByLabel('语言 1').selectOption('ja')
    await pair.locator('input[lang="ja"]').fill('家')
    await pair.getByLabel('语言 1').selectOption('en')
    await expect(title).toHaveValue('Home')
    await title.first().fill('Must roll back')
    expect(
      (
        await run(
          'mutation{translations(insert:{article:{connect:12},locale:"ja",title:"別の家"}){id}}',
        )
      ).errors,
    ).toBeFalsy()
    const conflict = current()
    await save.click()
    await expect(p.getByRole('dialog').getByRole('alert')).toBeVisible()
    expect(current()).toBe(conflict)
    await expect(pair.getByLabel('语言 1')).toHaveValue('ja')
    await expect(title.first()).toHaveValue('家')
    await pair.getByLabel('语言 1').selectOption('en')
    await expect(title.first()).toHaveValue('Must roll back')
    await button(p, '内容翻译').click()
    await expect(pair).toBeHidden()
    await button(p, '内容翻译').click()
    await expect(title.first()).toHaveValue('Must roll back')
    await p.setViewportSize({ width: 1360, height: 930 })
    await expect(title).toHaveCount(2)
    await button(p, '放弃译文修改').click()
    await expect(p.getByRole('link', { name: /ja · 別の家/ })).toBeVisible()
    await expect(title.first()).toHaveValue('Home')
    await title.first().fill('Lost')
    await pair.getByLabel('语言 2').selectOption('fr')
    await title.nth(1).fill('Rollback')
    const id = sql("select id from app_translations where article_id=12 and locale='fr'")
    expect(
      (await run('mutation{translations(id:' + id + ',update:{title:"Other"}){id}}')).errors,
    ).toBeFalsy()
    const before = current()
    await save.click()
    await expect(p.getByRole('dialog').getByRole('alert')).toBeVisible()
    expect(current()).toBe(before)
    await expect(title.first()).toHaveValue('Lost')
    await button(p, '取消').click()
  } finally {
    const cleanup = await run('mutation{translations(where:{articleId:{eq:12}},delete:true){id}}')
    expect(cleanup.errors).toBeFalsy()
  }
})
test('原文与多语言译本同笔写入，后一根冲突整笔回滚', async ({ page: p }) => {
  await login(p)
  const edit = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const id = (await edit('mutation{articles(insert:{title:"山居",body:"旧正文"}){id}}')).data
    .articles[0].id
  const source = () => sql('select title,body from app_articles where id=' + id)
  const texts = () =>
    sql('select title from app_translations where article_id=' + id + ' order by locale')
  const history = () => sql('select count(*) from app_activity where article_id=' + id)
  const pair = p.getByRole('group', { name: '译文编辑' })
  const save = button(p, '保存')
  const choose = async () => {
    await button(p, '内容翻译').click()
    await pair.getByLabel('语言 2').selectOption({ label: '原文' })
  }
  const writes: string[] = []
  const summaries: string[] = []
  p.on('request', (r) => {
    if (r.method() !== 'POST' || !r.url().endsWith('/graphql')) return
    const doc = r.postDataJSON()?.query
    if (doc?.startsWith('mutation Edit(')) writes.push(doc)
    if (doc?.includes('countBody') && doc.includes('rows:translations(')) summaries.push(doc)
  })
  try {
    const tid = (
      await edit(
        `mutation{translations(insert:{article:{connect:${id}},locale:"en",title:"Cabin"}){id}}`,
      )
    ).data.translations[0].id
    await p.goto('/#/articles/' + id)
    await p.getByLabel('文章标题').fill('主表单草稿')
    await choose()
    await expect(pair.getByLabel('文章标题')).toHaveValue('主表单草稿')
    await pair.getByLabel('文章标题').fill('山里的家')
    await pair.getByLabel('正文', { exact: true }).fill('新的正文')
    await pair.getByLabel('译文标题').fill('Home')
    await pair.getByLabel('语言 2').selectOption('fr')
    await pair.getByLabel('译文标题').nth(1).fill('Maison')
    await expect(button(p, '放弃译文修改')).toBeVisible()
    await expect(p.getByLabel('文章标题')).toHaveValue('山里的家')
    expect(writes).toHaveLength(0)
    expect(source()).toContain('山居')
    expect(texts()).toBe('Cabin')
    await p.getByLabel('文章标题').fill('山居新记')
    await save.click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(source()).toContain('山居新记')
    expect(writes).toHaveLength(1)
    expect(writes[0]).toMatch(
      /articles\(update:.*expectedCount:1.*translations\(changes:.*translations\(insert:/,
    )
    expect(validate(schema, parse(writes[0]))).toEqual([])
    expect(source()).toContain('新的正文')
    expect(texts().split('\n')).toEqual(['Home', 'Maison'])
    expect(
      (
        await edit(
          `mutation{translations(insert:{article:{connect:${id}},locale:"de",title:"Haus",body:"Ein Haus"}){id}}`,
        )
      ).errors,
    ).toBeFalsy()
    await p.goto('/#/articles/' + id)
    await choose()
    const langs = pair.getByLabel('语言 1')
    await expect(langs.locator('option[value=de]')).toHaveText('de · 2/2')
    await expect(langs.locator('option[value=fr]')).toHaveText('fr · 1/2')
    await expect(langs.locator('option[value=ja]')).toHaveText('ja · 0/2')
    await pair.getByLabel('译文正文').fill('A home')
    await expect(langs.locator('option[value=en]')).toHaveText('en · 2/2')
    expect(summaries).toHaveLength(1)
    expect(validate(schema, parse(summaries[0]))).toEqual([])
    expect(summaries[0]).not.toMatch(/\bbody\b/)
    await pair.getByLabel('文章标题').fill('不应写入')
    await pair.getByLabel('译文标题').fill('Lost')
    expect(
      (await edit(`mutation{translations(id:${tid},update:{title:"Other"}){id}}`)).errors,
    ).toBeFalsy()
    const original = source(),
      previous = history()
    await save.click()
    await expect(p.getByRole('dialog').getByRole('alert')).toBeVisible()
    expect(writes).toHaveLength(2)
    expect(source()).toBe(original)
    expect(history()).toBe(previous)
    expect(texts().split('\n')).toEqual(['Haus', 'Other', 'Maison'])
    await pair.getByLabel('语言 2').selectOption({ label: '原文' })
    await expect(pair.getByLabel('文章标题')).toHaveValue('不应写入')
    await expect(pair.getByLabel('译文标题')).toHaveValue('Lost')
    await button(p, '放弃译文修改').click()
    await expect(p.getByLabel('文章标题')).toHaveValue('不应写入')
    await expect(pair.getByLabel('译文标题').first()).toHaveValue('Other')
  } finally {
    expect((await edit(`mutation{articles(id:${id},delete:true){id}}`)).errors).toBeFalsy()
  }
})
test('并排翻译取消主表单不写库，文章并发更新阻止新增译本', async ({ page: p }) => {
  await login(p)
  const run = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const id = (await run('mutation{articles(insert:{title:"合并前"}){id}}')).data.articles[0].id
  const title = () => sql('select title from app_articles where id=' + id)
  const count = () => sql('select count(*) from app_translations where article_id=' + id)
  const pair = p.getByRole('group', { name: '译文编辑' })
  const stage = async () => {
    await p.goto('/#/articles/' + id)
    await expect(p.getByLabel('文章标题')).toHaveValue('合并前')
    await p.getByLabel('文章标题').fill('本地文章')
    await button(p, '内容翻译').click()
    await expect(pair.getByLabel('译文标题').first()).toHaveValue('')
    await pair.getByLabel('译文标题').first().fill('New')
    await expect(button(p, '放弃译文修改')).toBeVisible()
  }
  try {
    await stage()
    await button(p, '取消').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(title()).toBe('合并前')
    expect(count()).toBe('0')
    await stage()
    let requests = 0
    await p.route('**/graphql', async (route) => {
      const body = route.request().postDataJSON()
      if (body?.query?.startsWith('mutation Edit(')) {
        requests++
        expect(body.variables.where.title).toEqual({ eq: '合并前' })
        expect(
          (await run(`mutation{articles(id:${id},update:{title:"并发文章"}){id}}`)).errors,
        ).toBeFalsy()
      }
      await route.continue()
    })
    await button(p, '保存').click()
    await expect(p.getByRole('dialog').getByRole('alert')).toBeVisible()
    expect(requests).toBe(1)
    expect(title()).toBe('并发文章')
    expect(count()).toBe('0')
    await expect(p.getByLabel('文章标题')).toHaveValue('本地文章')
    await expect(pair.getByLabel('译文标题').first()).toHaveValue('New')
  } finally {
    expect((await run(`mutation{articles(id:${id},delete:true){id}}`)).errors).toBeFalsy()
  }
})
test('译本独立编辑、审核发布、撤回与历史恢复', async ({ page: p }) => {
  const original = () => sql('select title,status from app_articles where id=12')
  const before = original()
  await login(p)
  await p.goto('/#/articles/12')
  await button(p, '内容翻译').click()
  await p.getByRole('link', { name: '新增翻译 · en' }).click()
  await expect(p.getByLabel('译文语言')).toHaveValue('en')
  await expect(p.getByRole('combobox', { name: '原文' })).toHaveValue('12')
  await p.getByLabel('译文标题').fill('A house')
  await p.getByLabel('译文正文').fill('An English story')
  await button(p, '保存').click()
  await p.getByText('A house', { exact: true }).click()
  await p.getByLabel('译文标题').fill('An independent house')
  await button(p, '保存').click()
  await p.getByText('An independent house', { exact: true }).click()
  await button(p, '提交审核').click()
  await expect(p.locator('tbody')).toContainText('待审核')
  const id = sql("select id from app_translations where locale='en' and article_id=12")
  const act = (name: string, token = env.CMS_PUBLISHER_TOKEN!) =>
    graphql(p, token, 'mutation{' + name + 'Translation(id:' + id + ')}')
  expect((await act('publish', env.CMS_EDITOR_TOKEN)).errors).toBeTruthy()
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const preview = async () =>
    (
      await graphql(
        p,
        env.CMS_PUBLISHER_TOKEN!,
        `{cmsItemPermissions(collection:translations,id:${id}){transitions}}`,
      )
    ).data.cmsItemPermissions
  expect((await preview()).transitions).toEqual(['rejectReviewTranslation', 'publishTranslation'])
  const restriction = await admin(
    'mutation{restrictions(insert:{role:"publisher",collection:"articles",operation:"access"}){id}}',
  )
  const rule = restriction.data.restrictions[0].id
  try {
    expect(await preview()).toBeNull()
    expect((await act('publish')).errors).toBeTruthy()
    expect(sql('select status from app_translations where id=' + id)).toBe('review')
  } finally {
    expect((await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)).errors).toBeFalsy()
  }
  expect((await act('publish')).data.publishTranslation).toBe(true)
  expect(sql('select status from app_translations where id=' + id)).toBe('published')
  expect((await act('unpublish')).data.unpublishTranslation).toBe(true)
  await p.goto('/#/translations/' + id)
  await button(p, '历史版本').click()
  const version = p.locator('details').filter({ hasText: 'A house' }).last()
  await version.locator('summary').click()
  await version.getByRole('button', { name: '载入此版本' }).click()
  await button(p, '保存').click()
  await expect(p.locator('tbody')).toContainText('A house')
  expect(original()).toBe(before)
  expect((await graphql(p, env.CMS_OTHER_TOKEN!, '{translations{id}}')).data.translations).toEqual(
    [],
  )
})
test('命名版本分页与原文列比较', async ({ page: p }) => {
  const run = async (doc: string) => {
    expect(validate(schema, parse(doc))).toEqual([])
    const res = await graphql(p, env.CMS_EDITOR_TOKEN!, doc)
    expect(res.errors).toBeFalsy()
    return res.data
  }
  await login(p)
  const id = (await run('mutation{articles(insert:{title:"分页起点"}){id}}')).articles[0].id
  try {
    for (let i = 0; i < 21; i += 7) {
      const forks = Array.from(
        { length: 7 },
        (_, j) => `v${j}:forkVersion(id:${id},name:"副本${i + j}")`,
      )
      await run('mutation{' + forks.join(' ') + '}')
    }
    const original = sql('select min(id) from app_versions where article_id=' + id)
    await run(`mutation{versions(id:${original},update:{title:"修订版"}){id}}`)
    const changes = await run(
      `{versions(where:{articleId:{eq:${id}},compare:{title:{neq:baseTitle}}}){id}}`,
    )
    expect(changes.versions.map((r: { id: string }) => String(r.id))).toEqual([original])
    await run(`mutation{articles(id:${id},update:{title:"新的原文"}){id}}`)
    const stale = await run(
      `{versions(where:{articleId:{eq:${id}},compare:{baseTitle:{via:{article:{neq:title}}}}}){countRows}}`,
    )
    expect(Number(stale.versions[0].countRows)).toBe(
      Number(
        sql(
          'select count(*) from app_versions v join app_articles a on a.id=v.article_id where v.article_id=' +
            id +
            ' and v.base_title<>a.title',
        ),
      ),
    )
    expect(Number(stale.versions[0].countRows)).toBe(21)
    await p.goto('/#/articles/' + id)
    await button(p, '内容版本').click()
    const items = p.locator('summary').filter({ hasText: /^副本[0-9]+$/ })
    await expect(items).toHaveCount(20)
    await expect(items.first()).toHaveText('副本20')
    await button(p, '加载更早版本').click()
    await expect(items).toHaveCount(21)
    await expect(items.last()).toHaveText('副本0')
    await expect(button(p, '加载更早版本')).toHaveCount(0)
    await items.last().click()
    await expect(p.locator('details[open]').getByText('原文已修改，请重新创建版本。')).toBeVisible()
  } finally {
    await run(`mutation{articles(id:${id},delete:true){id}}`)
  }
})
test('命名版本独立编辑与冲突保护', async ({ page: p }) => {
  const execute = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const id = (await execute('mutation{articles(insert:{title:"原始草稿"}){id}}')).data.articles[0]
    .id
  await login(p)
  await p.goto('/#/articles/' + id)
  await button(p, '内容版本').click()
  await p.getByLabel('版本名称').fill('候选一')
  await button(p, '创建版本').click()
  await p.getByText('候选一', { exact: true }).click()
  await p.getByRole('link', { name: '编辑版本' }).click()
  await p.getByLabel('版本标题').fill('调整标题')
  await button(p, '保存').click()
  await expect(p.locator('tbody')).toContainText('调整标题')
  const original = () => sql('select title from app_articles where id=' + id)
  expect(original()).toBe('原始草稿')
  await p.goto('/#/articles/' + id)
  await button(p, '内容版本').click()
  await p.locator('summary').filter({ hasText: '候选一' }).click()
  await button(p, '合并到草稿').click()
  await expect(p.getByLabel('文章标题')).toHaveValue('调整标题')
  expect(original()).toBe('调整标题')
  await execute('mutation{forkVersion(id:' + id + ',name:"并行版")}')
  const v = sql('select id from app_versions where article_id=' + id)
  await execute('mutation{articles(id:' + id + ',update:{title:"新修订"}){id}}')
  expect(
    (await execute('mutation{promoteVersion(id:' + v + ',title:"调整标题")}')).errors,
  ).toBeTruthy()
  expect(original()).toBe('新修订')
  expect(sql('select count(*) from app_versions where article_id=' + id)).toBe('1')
  await execute('mutation{articles(id:' + id + ',delete:true){id}}')
})
const conditionalValue = `{
  products {
    amount: aggregate(expr: {sum: {case: {
      arms: [{when: {stock: {gte: 4}}, then: {mul: [{column: stock}, {column: price}]}}]
      else: {value: 0}
    }}})
  }
}`
const inventorySpread = `{
  products { spread: aggregate(expr: {stddevSamp: {mul: [{column: stock}, {column: price}]}}) }
}`
test('仪表盘批量新建、共享与删除在旧快照冲突时整批回滚', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '仪表盘' }).click()
  const batch = button(p, '批量管理')
  const save = button(p, '保存')
  const cancel = button(p, '取消')
  const mode = p.getByRole('combobox', { name: '批量操作', exact: true })
  const title = p.getByLabel('仪表盘名称（每行一个）')
  const first = '批量周报'
  const second = '批量月报'
  const count = (where = '1=1') =>
    sql("select count(*) from app_dashboards where tenant_id='A' and " + where)
  const writes: string[] = []
  p.on('request', (r) => {
    if (r.resourceType() !== 'fetch' || !r.postData()) return
    const body = r.postDataJSON()
    if (body.query?.includes('rows:dashboards(') && body.query.startsWith('mutation'))
      writes.push(body.query)
  })
  await batch.click()
  await title.fill(first + '\n' + first)
  await save.click()
  await expect(p.getByRole('alert')).toContainText('请移除重复')
  expect(writes).toHaveLength(0)
  await title.fill(first + '\n' + second)
  await save.click()
  await expect(p.getByLabel('选择仪表盘').locator('option')).toHaveCount(2)
  expect(count()).toBe('2')
  expect(writes).toHaveLength(1)
  const duplicate = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    `mutation{dashboards(insert:[{name:"应当回滚"},{name:"${first}"}]){id}}`,
  )
  expect(duplicate.errors?.length).toBeGreaterThan(0)
  expect(duplicate.data).toBeFalsy()
  expect(count()).toBe('2')
  const ids = sql("select id from app_dashboards where tenant_id='A' order by id").split('\n')
  const visible = async (token: string) =>
    (await graphql(p, token, '{dashboards{id name}}')).data.dashboards
  expect(await visible(env.CMS_OTHER_TOKEN!)).toEqual([])
  expect(await visible(env.CMS_READER_TOKEN!)).toHaveLength(2)
  expect(
    (
      await graphql(
        p,
        env.CMS_READER_TOKEN!,
        `mutation{dashboards(where:{id:{in:[${ids}]}},delete:true,expectedCount:2){id}}`,
      )
    ).errors?.length,
  ).toBeGreaterThan(0)
  const choose = async (op: string) => {
    await batch.click()
    await mode.selectOption(op)
    await p.getByRole('checkbox', { name: first }).check()
    await p.getByRole('checkbox', { name: second }).check()
    if (op === 'update')
      await p.getByRole('combobox', { name: '共享范围', exact: true }).selectOption('editors')
  }
  await choose('update')
  const rename = async (name: string) =>
    expect(
      (
        await graphql(
          p,
          env.CMS_EDITOR_TOKEN!,
          `mutation{dashboards(id:${ids[0]},update:{name:"${name}"}){id}}`,
        )
      ).errors,
    ).toBeUndefined()
  await rename('并发改名')
  await save.click()
  await expect(p.getByRole('alert')).toContainText('记录已变更')
  expect(count("audience='team'")).toBe('2')
  await rename(first)
  await save.click()
  await expect(mode).toHaveCount(0)
  expect(count("audience='editors'")).toBe('2')
  expect(await visible(env.CMS_READER_TOKEN!)).toEqual([])
  expect(writes).toHaveLength(3)
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{panels(insert:{dashboard:{connect:${ids[0]}},title:"每周",source:"products",metric:"countRows"}){id}}`,
      )
    ).errors,
  ).toBeUndefined()
  await choose('delete')
  await expect(p.getByText('所选仪表盘及其中的面板将永久删除。')).toBeVisible()
  await cancel.click()
  expect(count()).toBe('2')
  await choose('delete')
  await rename('保留月报')
  await button(p, '确认删除').click()
  await expect(p.getByRole('alert')).toContainText('记录已变更')
  expect(count()).toBe('2')
  const panels = () => sql(`select count(*) from app_panels where dashboard_id in (${ids})`)
  expect(panels()).toBe('1')
  await rename(first)
  await button(p, '确认删除').click()
  await expect(mode).toHaveCount(0)
  await expect(p.getByLabel('选择仪表盘')).toHaveCount(0)
  expect(count()).toBe('0')
  expect(panels()).toBe('0')
  expect(writes).toHaveLength(5)
  await button(p, 'English').click()
  await button(p, 'Manage dashboards').click()
  await expect(p.getByRole('textbox', { name: 'Dashboard names (one per line)' })).toBeVisible()
  await button(p, 'Cancel').click()
  await button(p, '简体中文').click()
})

test('仪表盘逐项编辑跨页保留改动，末组冲突回滚名称和共享范围', async ({ page: p }) => {
  test.setTimeout(90000)
  await login(p)
  const edit = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{${doc}}`)
  const names = Array.from({ length: 201 }, (_, i) => '逐项旧名' + (1000 + i))
  const count = (where: string) =>
    sql(
      `select count(*) from app_dashboards where tenant_id='A' and name like '逐项%' and ${where}`,
    )
  const writes: Record<string, any>[] = []
  p.on('request', (r) => {
    if (r.resourceType() !== 'fetch' || !r.postData()) return
    const { query, variables } = r.postDataJSON()
    if (query?.startsWith('mutation Edit') && query.includes('changes:dashboards('))
      writes.push(variables)
  })
  try {
    expect(
      (await edit(`dashboards(insert:[${names.map((name) => `{name:"${name}"}`).join(',')}]){id}`))
        .data.dashboards,
    ).toHaveLength(201)
    await p.getByRole('link', { name: '仪表盘' }).click()
    await button(p, '批量管理').click()
    const mode = p.getByRole('combobox', { name: '批量操作' })
    await mode.selectOption('edit')
    const save = button(p, '保存')
    await expect(save).toBeDisabled()
    const first = p.getByRole('textbox', { name: names[0], exact: true })
    await first.fill('不应写入')
    await first.fill(names[0]!)
    await expect(save).toBeDisabled()
    await p.getByLabel('共享范围 · ' + names[0]).selectOption('editors')
    for (const [i, name] of names.entries()) {
      if (i && i % 50 === 0) await button(p, '下一页').click()
      await p.getByRole('textbox', { name, exact: true }).fill(name.replace('旧名', '新名'))
    }
    await expect(p.getByText('已修改 · 201', { exact: true })).toBeVisible()
    await button(p, '上一页').click()
    await expect(p.getByRole('textbox', { name: names[150], exact: true })).toHaveValue(
      '逐项新名1150',
    )
    const id = sql("select id from app_dashboards where tenant_id='A' and name='逐项旧名1200'")
    const share = async (value: string) =>
      expect(
        (await edit(`dashboards(id:${id},update:{audience:"${value}"}){id}`)).data.dashboards,
      ).toEqual([{ id }])
    await share('editors')
    await save.click()
    await expect(p.getByRole('alert')).toContainText('记录已变更')
    expect(count("name like '逐项旧名%'")).toBe('201')
    expect(count("audience='editors'")).toBe('1')
    await share('team')
    await save.click()
    await expect(mode).toHaveCount(0)
    expect(count("name like '逐项新名%'")).toBe('201')
    expect(count("audience='editors' and name='逐项新名1000'")).toBe('1')
    expect(count("audience='team'")).toBe('200')
    expect(writes).toHaveLength(2)
    for (const vars of writes) {
      expect(vars.changes).toHaveLength(200)
      expect(vars.changes1).toHaveLength(1)
      expect(vars.changes[0].patch).toEqual({ name: '逐项新名1000', audience: 'editors' })
      expect(vars.changes1[0]).toMatchObject({
        id,
        patch: { name: '逐项新名1200' },
        expected: { name: { eq: '逐项旧名1200' }, audience: { eq: 'team' } },
      })
    }
  } finally {
    await edit(
      'dashboards(where:{or:[{name:{startsWith:"逐项旧名"}},{name:{startsWith:"逐项新名"}}]},delete:true){id}',
    )
    expect(count('1=1')).toBe('0')
  }
})

test('仪表盘按条件跨页修改和删除，只操作预览记录，末组失配回滚', async ({ page: p }) => {
  await login(p)
  const edit = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{${doc}}`)
  const names = Array.from({ length: 201 }, (_, i) => '条件月报' + (1000 + i))
  const count = (where = '1=1') =>
    sql(
      `select count(*) from app_dashboards where tenant_id='A' and (name like '条件月报%' or name in ('条件失配','条件例外')) and ${where}`,
    )
  const writes: Record<string, any>[] = []
  p.on('request', (r) => {
    if (r.resourceType() !== 'fetch' || !r.postData()) return
    const { query, variables } = r.postDataJSON()
    if (query?.startsWith('mutation ') && query.includes('rows:dashboards(')) writes.push(variables)
  })
  try {
    const created = await edit(
      `dashboards(insert:[${[...names, '条件例外'].map((name) => `{name:"${name}"}`).join(',')}]){id}`,
    )
    expect(created.data.dashboards).toHaveLength(202)
    await p.getByRole('link', { name: '仪表盘' }).click()
    async function choose(op: string) {
      await button(p, '批量管理').click()
      await p.getByRole('combobox', { name: '批量操作' }).selectOption(op)
      await p.getByLabel('按条件选择').check()
      const submit = button(p, op === 'update' ? '保存' : '确认删除')
      await expect(submit).toBeDisabled()
      await button(p, '添加条件').click()
      const rule = p.locator('dialog .rule')
      await rule.locator('select').first().selectOption('name')
      await rule.locator('select').nth(1).selectOption('startsWith')
      await rule.locator('input').fill('条件月报')
      await expect(p.getByText('匹配的仪表盘 · 201', { exact: true })).toBeVisible()
      await expect(p.getByText('仅显示前 50 项')).toBeVisible()
      return submit
    }
    const save = await choose('update')
    await p.getByRole('combobox', { name: '共享范围', exact: true }).selectOption('editors')
    expect(
      (await edit('dashboards(insert:{name:"条件月报临时"}){id}')).data.dashboards,
    ).toHaveLength(1)
    await save.click()
    await expect(p.getByLabel('按条件选择')).toHaveCount(0)
    expect(count("audience='editors'")).toBe('201')
    expect(count("audience='team' and name in ('条件月报临时','条件例外')")).toBe('2')
    expect(
      (await edit('dashboards(where:{name:{eq:"条件月报临时"}},delete:true){id}')).data.dashboards,
    ).toHaveLength(1)
    const share = await choose('update')
    await p.getByRole('combobox', { name: '共享范围', exact: true }).selectOption('selected')
    await p.getByRole('checkbox', { name: 'reader', exact: true }).check()
    await share.click()
    await expect(p.getByLabel('按条件选择')).toHaveCount(0)
    expect(count("audience='selected'")).toBe('201')
    const roleCount = () =>
      sql(
        "select count(*) from app_dashboard_roles r join app_dashboards d on d.id=r.dashboard_id where d.name like '条件月报%' and r.role_id=1",
      )
    expect(roleCount()).toBe('201')
    const remove = await choose('delete')
    const last = sql(
      "select max(id) from app_dashboards where tenant_id='A' and name like '条件月报%'",
    )
    const original = sql('select name from app_dashboards where id=' + last)
    const rename = async (name: string) =>
      expect(
        (await edit(`dashboards(id:${last},update:{name:"${name}"}){id}`)).data.dashboards,
      ).toEqual([{ id: last }])
    await rename('条件失配')
    await remove.click()
    await expect(p.getByRole('alert')).toContainText('记录已变更')
    expect(count()).toBe('202')
    await rename(original)
    await remove.click()
    await expect(p.getByLabel('按条件选择')).toHaveCount(0)
    expect(count()).toBe('1')
    expect(count("name='条件例外'")).toBe('1')
    expect(roleCount()).toBe('0')
    expect(writes).toHaveLength(4)
    for (const vars of writes) {
      expect(vars.expected).toBe(200)
      expect(vars.expected1).toBe(1)
      for (const key of ['where', 'where1'])
        expect(vars[key].and[0]).toEqual({ and: [{ name: { startsWith: '条件月报' } }] })
    }
  } finally {
    await edit(
      'dashboards(where:{or:[{name:{startsWith:"条件月报"}},{name:{in:["条件失配","条件例外"]}}]},delete:true){id}',
    )
    expect(count()).toBe('0')
  }
})

test('仪表盘跨页选择超过两百条，末组冲突回滚全部写入', async ({ page: p, browser }) => {
  const reader = await browser.newPage()
  await login(p)
  await p.getByRole('link', { name: '仪表盘' }).click()
  const manage = button(p, '批量管理')
  const save = button(p, '保存')
  const mode = p.getByRole('combobox', { name: '批量操作' })
  const boards = p.getByLabel('选择仪表盘', { exact: true })
  const names = Array.from({ length: 202 }, (_, i) => '跨页周报' + (1000 + i))
  const count = (condition = '1=1') =>
    sql(
      "select count(*) from app_dashboards where tenant_id='A' and name like '跨页%' and " +
        condition,
    )
  const writes: { query: string; variables: Record<string, unknown> }[] = []
  p.on('request', (r) => {
    if (r.resourceType() !== 'fetch' || !r.postData()) return
    const body = r.postDataJSON()
    const { query } = body
    if (query?.startsWith('mutation') && query.includes('rows:dashboards(')) writes.push(body)
  })
  try {
    await manage.click()
    await p.getByLabel('仪表盘名称（每行一个）').fill(names.join('\n'))
    await save.click()
    await expect(boards.locator('option')).toHaveText(names)
    expect(count()).toBe('202')
    const last = sql("select id from app_dashboards where tenant_id='A' and name='跨页周报1201'")
    await boards.selectOption({ label: names.at(-1)! })
    await button(p, '刷新').click()
    await expect(boards).toHaveValue(last)
    const rename = async (name: string) => {
      const result = await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{dashboards(id:${last},update:{name:"${name}"}){id}}`,
      )
      expect(result.data.dashboards).toEqual([{ id: last }])
    }
    await login(reader, env.CMS_READER_TOKEN)
    await reader.getByRole('link', { name: '仪表盘' }).click()
    const directory = reader.getByLabel('选择仪表盘', { exact: true })
    await expect(directory.locator('option')).toHaveText(names)
    const selected = await directory.inputValue()
    await rename('跨页并发改名')
    await expect(directory.locator('option').last()).toHaveText('跨页并发改名', { timeout: 10000 })
    await expect(directory).toHaveValue(selected)
    await rename(names.at(-1)!)
    await expect(directory.locator('option')).toHaveText(names, { timeout: 10000 })
    await directory.selectOption(last)
    const first = names[0]!
    const access = async (value: string) => {
      const result = await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{dashboards(id:${selected},update:{audience:"${value}"}){id}}`,
      )
      expect(result.data.dashboards).toEqual([{ id: selected }])
      expect(count("audience='" + value + "' and name='" + first + "'")).toBe('1')
    }
    await access('editors')
    await expect(directory.locator('option')).toHaveText(names.slice(1), { timeout: 10000 })
    await expect(directory).toHaveValue(last)
    await access('team')
    await expect(directory.locator('option')).toHaveText(names, { timeout: 10000 })
    await expect(directory).toHaveValue(last)
    for (const op of ['update', 'delete']) {
      await manage.click()
      await mode.selectOption(op)
      for (let i = 0; i < 5; i++) {
        if (i) await button(p, '下一页').click()
        await button(p, '选择本页').click()
      }
      const finalBox = p.getByRole('checkbox', { name: names.at(-1), exact: true })
      await finalBox.uncheck()
      await expect(p.locator('legend')).toContainText('201 / 202')
      await finalBox.check()
      await expect(p.locator('legend')).toContainText('202 / 202')
      const search = p.getByRole('searchbox', { name: '搜索仪表盘' })
      await search.fill(names[0]!)
      await button(p, '取消选择本页').click()
      await search.clear()
      await expect(p.getByRole('checkbox', { name: names[0], exact: true })).not.toBeChecked()
      await expect(p.getByRole('checkbox', { name: names[1], exact: true })).toBeChecked()
      await expect(p.locator('legend')).toContainText('201 / 202')
      if (op === 'update')
        await p.getByRole('combobox', { name: '共享范围', exact: true }).selectOption('editors')
      const confirm = op === 'update' ? save : button(p, '确认删除')
      await rename('跨页并发改名')
      await confirm.click()
      await expect(p.getByRole('alert')).toContainText('记录已变更')
      expect(count()).toBe('202')
      expect(count("audience='editors'")).toBe(op === 'update' ? '0' : '201')
      await rename(names.at(-1)!)
      await confirm.click()
      await expect(mode).toHaveCount(0)
      expect(count("audience='editors'")).toBe(op === 'update' ? '201' : '0')
      expect(count("audience='team' and name='跨页周报1000'")).toBe('1')
    }
    await expect(boards.locator('option')).toHaveText([names[0]!])
    expect(count()).toBe('1')
    expect(writes).toHaveLength(5)
    for (const { query: doc, variables } of writes.slice(1)) {
      expect(doc).toContain('expectedCount:$expected)')
      expect(doc).toContain('rows1:dashboards(')
      expect(doc).toContain('expectedCount:$expected1)')
      expect(variables).toMatchObject({
        expected: 200,
        expected1: 1,
        where1: { or: [{ id: { eq: last } }] },
      })
    }
  } finally {
    await reader.close()
    const cleanup = await graphql(
      p,
      env.CMS_EDITOR_TOKEN!,
      `mutation{dashboards(where:{name:{in:${JSON.stringify([...names, '跨页并发改名'])}}},delete:true){id}}`,
    )
    expect(cleanup.errors).toBeUndefined()
    expect(count()).toBe('0')
  }
})

test('复制仪表盘跨页保留全部面板配置和布局，取消不写入', async ({ page: p }) => {
  const title = '跨页面板原件'
  const duplicate = '跨页面板副本'
  const id = (name: string) =>
    sql(`select id from app_dashboards where tenant_id='A' and name='${name}'`)
  sql(`insert into app_dashboards(tenant_id,name) values ('A','${title}')`)
  const original = id(title)
  try {
    const rows = Array.from(
      { length: 201 },
      (_, i) => `('A',${original},'跨页面板${i}','products','countRows',0,${i * 3},4,3)`,
    )
    sql(
      `insert into app_panels(tenant_id,dashboard_id,title,source,metric,position_x,position_y,width,height) values ${rows.join(',')}`,
    )
    await login(p)
    await p.getByRole('link', { name: '仪表盘' }).click()
    const picker = p.getByLabel('选择仪表盘')
    await picker.selectOption(original)
    const copy = button(p, '复制仪表盘')
    let writes = 0
    p.on('request', (r) => {
      if (r.resourceType() === 'fetch' && r.postData()?.includes('mutation Change')) writes++
    })
    await copy.click()
    await expect(p.getByRole('alert')).toContainText('一次最多复制 200 个面板')
    expect(writes).toBe(0)
    expect(id(duplicate)).toBe('')
    sql(`delete from app_panels where dashboard_id=${original} and title='跨页面板200'`)
    await copy.click()
    await button(p, '取消').click()
    expect(writes).toBe(0)
    await copy.click()
    await p.getByLabel('仪表盘名称').fill(duplicate)
    await button(p, '保存').click()
    await expect(picker.locator('option:checked')).toHaveText(duplicate)
    expect(writes).toBe(1)
    const target = id(duplicate)
    expect(sql(`select count(*) from app_panels where dashboard_id=${target}`)).toBe('200')
    expect(
      sql(`select count(distinct a.id) from app_panels a join app_panels b
        on a.title=b.title and a.width=b.width and a.height=b.height
        and a.position_x=b.position_x and a.position_y=b.position_y
        and a.metric=b.metric and a.source=b.source and a.id<>b.id
        where a.dashboard_id=${original} and b.dashboard_id=${target}`),
    ).toBe('200')
  } finally {
    const selected = `tenant_id='A' and name in ('${title}','${duplicate}')`
    sql(
      `delete from app_panels where dashboard_id in (select id from app_dashboards where ${selected})`,
    )
    sql(`delete from app_dashboards where ${selected}`)
  }
})

test('持久化仪表盘聚合复用授权字段与单次请求', async ({ page: p }) => {
  await login(p)
  const sample = (
    await graphql(
      p,
      env.CMS_EDITOR_TOKEN!,
      'mutation{products(insert:{name:"分析样品",category:{connect:2},price:7,stock:4}){id}}',
    )
  ).data.products[0].id
  await p.getByRole('link', { name: '仪表盘' }).click()
  await button(p, '新建仪表盘').click()
  await p.getByLabel('仪表盘名称').fill('运营分析')
  await button(p, '保存').click()
  await button(p, '添加面板').click()
  await p.getByLabel('面板标题').fill('文章状态')
  await p.getByLabel('数据源').selectOption('articles')
  await p.getByLabel('分组').selectOption('status')
  await button(p, '保存').click()
  const drafts = sql("select count(*) from app_articles where tenant_id='A' and status='draft'")
  await expect(p.locator('div.line').filter({ hasText: '草稿' }).locator('strong')).toHaveText(
    drafts,
  )
  await button(p, '添加面板').click()
  await p.getByLabel('面板标题').fill('库存总计')
  await p.getByLabel('数据源').selectOption('products')
  await p.getByLabel('指标').selectOption('sumStock')
  await button(p, '保存').click()
  const stock = sql("select sum(stock) from app_products where tenant_id='A'")
  await expect(p.getByText(stock, { exact: true })).toBeVisible()
  await button(p, '添加面板').click()
  await p.getByLabel('面板标题').fill('库存金额')
  await p.getByLabel('数据源').selectOption('products')
  await p.getByLabel('指标').selectOption('mul')
  await p.getByLabel('第一个因子').selectOption('price')
  await p.getByLabel('第二个因子').selectOption('stock')
  await button(p, '保存').click()
  const total = String(Number(sql("select sum(price*stock) from app_products where tenant_id='A'")))
  const card = p
    .locator('section')
    .filter({ has: p.getByRole('heading', { name: '库存金额' }) })
    .last()
  await expect(card.locator('strong')).toHaveText(total)
  expect(sql("select metric from app_panels where title='库存金额'")).toBe('mul:price:stock')
  let fetches = 0
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch' && req.postDataJSON().query.startsWith('query Indicators'))
      fetches++
  })
  await p.reload()
  await expect(p.getByText(stock, { exact: true })).toBeVisible()
  await expect(card.locator('strong')).toHaveText(total)
  expect(fetches).toBe(1)
  const inventory = p
    .locator('section')
    .filter({ has: p.getByRole('heading', { name: '库存总计' }) })
    .last()
  await expect(inventory.locator('small')).toHaveText('总和')
  await expect(card.locator('small')).toHaveText('乘积总和')
  await inventory.getByRole('button', { name: '编辑面板' }).click()
  const indicator = p.getByLabel('指标')
  await expect(indicator.locator('option[value="countDistinctCategoryId"]')).toHaveText(/去重计数/)
  await indicator.selectOption('countDistinctCategoryId')
  await button(p, '保存').click()
  const categories = sql("select count(distinct category_id) from app_products where tenant_id='A'")
  await expect(inventory.locator('strong')).toHaveText(categories)
  await p.reload()
  await expect(inventory.locator('strong')).toHaveText(categories)
  await inventory.getByRole('button', { name: '编辑面板' }).click()
  await expect(indicator).toHaveValue('countDistinctCategoryId')
  const stockRows = "from app_products where tenant_id='A'"
  const fixtures = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    'mutation{products(insert:[{name:"未分类计数样品",price:0},{name:"同分类计数样品",price:0,category:{connect:2}}]){id categoryId}}',
  )
  expect(fixtures.data.products).toEqual([
    { id: expect.anything(), categoryId: null },
    { id: expect.anything(), categoryId: '2' },
  ])
  const [rows, known, unique] = sql(
    `select count(*), count(category_id), count(distinct category_id) ${stockRows}`,
  ).split('|')
  expect(Number(rows)).toBeGreaterThan(Number(known))
  expect(Number(known)).toBeGreaterThan(Number(unique))
  for (const [metric, label, expected] of [
    ['countRows', '记录数', rows],
    ['countCategoryId', '非空数', known],
    ['countDistinctCategoryId', '去重计数', unique],
  ]) {
    await indicator.selectOption(metric)
    await button(p, '保存').click()
    await expect(inventory.locator('strong')).toHaveText(expected)
    await expect(inventory.locator('small')).toHaveText(label)
    await inventory.getByRole('button', { name: '编辑面板' }).click()
    await expect(indicator).toHaveValue(metric)
  }
  const [{ id }, { id: same }] = fixtures.data.products
  const removed = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    `mutation{products(where:{id:{in:[${id},${same}]}},delete:true){id}}`,
  )
  expect(removed.data.products).toEqual([{ id }, { id: same }])
  expect(validate(schema, parse(conditionalValue))).toEqual([])
  const priced = await graphql(p, env.CMS_EDITOR_TOKEN!, conditionalValue)
  expect(priced.errors).toBeFalsy()
  expect(priced.data.products[0].amount).toBe(
    Number(sql(`select sum(stock*price) ${stockRows} and stock>=4`)),
  )
  expect(validate(schema, parse(inventorySpread))).toEqual([])
  const spread = await graphql(p, env.CMS_EDITOR_TOKEN!, inventorySpread)
  expect(spread.errors).toBeFalsy()
  const variance = sql(
    `select sum((stock*price-m)*(stock*price-m))/(count(stock*price)-1)
     from app_products cross join (select avg(stock*price) as m ${stockRows}) means where tenant_id='A'`,
  )
  expect(spread.data.products[0].spread).toBeCloseTo(Math.sqrt(Number(variance)), 4)
  const [n, squares] = sql(
    `select count(stock),sum((stock-m)*(stock-m)) from app_products cross join (select avg(stock) as m ${stockRows}) means where tenant_id='A'`,
  )
    .split('|')
    .map(Number)
  expect(n).toBeGreaterThan(1)
  for (const [metric, label, expected] of [
    ['sumDistinctStock', '去重求和', Number(sql(`select sum(distinct stock) ${stockRows}`))],
    ['avgDistinctStock', '去重平均值', Number(sql(`select avg(distinct stock) ${stockRows}`))],
    ['varPopStock', '总体方差', squares / n],
    ['varSampStock', '样本方差', squares / (n - 1)],
    ['stddevPopStock', '总体标准差', Math.sqrt(squares / n)],
    ['stddevSampStock', '样本标准差', Math.sqrt(squares / (n - 1))],
  ] as const) {
    await expect(indicator.locator(`option[value="${metric}"]`)).toContainText(label)
    await indicator.selectOption(metric)
    await button(p, '保存').click()
    await expect
      .poll(async () => Number(await inventory.locator('strong').textContent()))
      .toBeCloseTo(expected, 4)
    await inventory.getByRole('button', { name: '编辑面板' }).click()
    await expect(indicator).toHaveValue(metric)
  }
  await indicator.selectOption('sumStock')
  await button(p, '保存').click()
  await expect(inventory.locator('strong')).toHaveText(stock)
  await inventory.getByRole('button', { name: '编辑面板' }).click()
  await p.getByLabel('分组').selectOption('categoryId')
  await button(p, '保存').click()
  const ranked = sql(
    "select rank() over(order by sum(stock) desc),sum(stock) from app_products where tenant_id='A' group by category_id order by sum(stock) desc,category_id",
  )
    .split('\n')
    .map((line) => line.split('|'))
  expect(ranked.length).toBeGreaterThan(1)
  await expect(inventory.locator('[aria-label^="排名 "]')).toHaveText(ranked.map(([n]) => '#' + n))
  await expect(inventory.locator('strong')).toHaveText(ranked.map(([, n]) => n))
  await inventory.getByRole('button', { name: '编辑面板' }).click()
  await p.getByLabel('分组').selectOption('')
  await button(p, '保存').click()
  await expect(inventory.locator('strong')).toHaveText([stock])
  await card.getByRole('button', { name: '编辑面板' }).click()
  await expect(p.getByLabel('第一个因子')).toHaveValue('price')
  await expect(p.getByLabel('第二个因子')).toHaveValue('stock')
  await p.getByLabel('分组').selectOption('categoryId')
  await button(p, '保存').click()
  await expect(card.locator('strong').first()).toHaveText(
    String(
      Number(
        sql(
          "select sum(price*stock) from app_products where tenant_id='A' group by category_id order by sum(price*stock) desc limit 1",
        ),
      ),
    ),
  )
  await card.getByRole('button', { name: '复制面板' }).click()
  await expect(p.getByLabel('面板标题')).toHaveValue('副本 · 库存金额')
  await expect(p.getByLabel('分组')).toHaveValue('categoryId')
  await p.getByLabel('面板标题').fill('未分组金额')
  await p.getByLabel('分组').selectOption('')
  await button(p, '添加条件').click()
  const rule = p.locator('.rule')
  await rule.locator('select').first().selectOption('stock')
  await rule.locator('select').nth(1).selectOption('lt')
  await button(p, '保存').click()
  await expect(p.getByRole('alert')).toContainText('请补全')
  await rule.locator('input').fill('20')
  await button(p, '保存').click()
  const copy = p
    .locator('section')
    .filter({ has: p.getByRole('heading', { name: '未分组金额' }) })
    .last()
  const low = String(
    Number(sql("select sum(price*stock) from app_products where tenant_id='A' and stock<20")),
  )
  await expect(copy.locator('strong')).toHaveText(low)
  fetches = 0
  await p.reload()
  await expect(copy.locator('strong')).toHaveText(low)
  await expect(card).toBeVisible()
  expect(fetches).toBe(1)
  await copy.getByRole('button', { name: '编辑面板' }).click()
  await expect(rule.locator('input')).toHaveValue('20')
  await rule.locator('input').fill('0')
  await button(p, '保存').click()
  await expect(copy.locator('strong')).toHaveText('—')
  await copy.getByRole('button', { name: '编辑面板' }).click()
  await button(p, '移除条件').click()
  await button(p, '添加条件组').click()
  await rule.locator('select').first().selectOption('stock')
  await rule.locator('select').nth(1).selectOption('in')
  const input = rule.getByPlaceholder('输入后按回车添加')
  for (const n of ['4', '16']) {
    await input.fill(n)
    await input.press('Enter')
  }
  await button(p, '保存').click()
  const subset = sql(
    "select sum(price*stock) from app_products where tenant_id='A' and stock in (4,16)",
  )
  await expect(copy.locator('strong')).toHaveText(subset)
  await p.reload()
  await expect(copy.locator('strong')).toHaveText(subset)
  await copy.getByRole('button', { name: '编辑面板' }).click()
  await button(p, '移除条件').click()
  await button(p, '保存').click()
  await expect(p.getByRole('alert')).toContainText('请补全')
  await button(p, '移除条件组').click()
  await p.getByLabel('添加关联条件', { exact: true }).selectOption('category')
  await rule.locator('input').fill('旅行')
  await button(p, '保存').click()
  const travelTotal = sql(
    "select sum(p.price*p.stock) from app_products p join app_categories c on p.category_id=c.id and c.tenant_id=p.tenant_id where p.tenant_id='A' and c.name='旅行'",
  )
  await expect(copy.locator('strong')).toHaveText(travelTotal)
  await p.reload()
  await expect(copy.locator('strong')).toHaveText(travelTotal)
  await copy.getByRole('button', { name: '编辑面板' }).click()
  await expect(rule.locator('input')).toHaveValue('旅行')
  await button(p, '移除条件组').click()
  await button(p, '保存').click()
  await expect(copy.locator('strong')).toHaveText(total)
  expect(sql("select dimension from app_panels where title='库存金额'")).toBe('categoryId')
  await copy.getByRole('button', { name: '删除面板' }).click()
  await button(p, '确认删除').click()
  await expect(copy).toHaveCount(0)
  await expect(card).toBeVisible()
  const edit = button(p, '编辑布局')
  await edit.click()
  const handle = p.locator('.panel-handle').filter({ hasText: '库存金额' })
  const warned = () =>
    p.evaluate(() => !window.dispatchEvent(new Event('beforeunload', { cancelable: true })))
  expect(await warned()).toBe(false)
  await handle.press('ArrowRight')
  expect(await warned()).toBe(true)
  for (const leave of [p.getByRole('link', { name: '商品', exact: true }), button(p, '切换账号')]) {
    let warning = ''
    p.once('dialog', async (dialog) => {
      warning = dialog.message()
      await dialog.dismiss()
    })
    await leave.click()
    await expect.poll(() => warning).toContain('未保存的布局')
    await expect(handle).toBeVisible()
    expect(await warned()).toBe(true)
  }
  const corner = p.locator('.vgl-item').filter({ has: handle }).locator('.vgl-item__resizer')
  await expect(corner).toBeVisible()
  await corner.hover()
  const grip = (await corner.boundingBox())!
  const before = (await card.boundingBox())!
  await p.mouse.down()
  await p.mouse.move(grip.x + 95, grip.y + 55, { steps: 8 })
  await p.mouse.up()
  await expect.poll(async () => (await card.boundingBox())!.height).toBeGreaterThan(before.height)
  await button(p, '取消').click()
  expect(await warned()).toBe(false)
  expect(sql('select count(*) from app_panels where width is not null')).toBe('0')
  await edit.click()
  await handle.press('ArrowRight')
  p.once('dialog', (dialog) => dialog.accept())
  await button(p, '切换账号').click()
  await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  expect(await warned()).toBe(false)
  expect(sql('select count(*) from app_panels where width is not null')).toBe('0')
  await login(p)
  await p.getByRole('link', { name: '仪表盘' }).click()
  await edit.click()
  await handle.press('Shift+ArrowDown')
  await handle.press('Shift+ArrowRight')
  await handle.hover()
  const box = (await handle.boundingBox())!
  await p.mouse.move(box.x + 22, box.y + 8)
  await p.mouse.down()
  await p.mouse.move(box.x + 190, box.y + 58, { steps: 10 })
  await p.mouse.up()
  let writes = 0
  p.on('request', (req) => {
    if (
      req.resourceType() === 'fetch' &&
      req.postDataJSON().query.startsWith('mutation Edit(') &&
      req.postDataJSON().variables.changes
    )
      writes++
  })
  await button(p, '保存布局').click()
  await expect(edit).toBeVisible()
  expect(await warned()).toBe(false)
  expect(writes).toBe(1)
  expect(
    sql(
      "select count(*) from app_panels where title='库存金额' and width=7 and height=6 and position_x>0 and position_y>5",
    ),
  ).toBe('1')
  const pos = sql("select position_x from app_panels where title='库存金额'")
  await p.reload()
  await expect(card).toBeVisible()
  await edit.click()
  const compareLayout = p.getByRole('button', { name: /对比布局/ })
  const preview = p.getByRole('region', { name: '布局变更' })
  await compareLayout.click()
  await expect(preview).toContainText('位置和尺寸没有变化')
  await handle.press('ArrowLeft')
  await expect(preview.locator('figure')).toHaveCount(2)
  const delta = preview.getByRole('listitem').filter({ hasText: '库存金额' })
  await expect(delta).toContainText(`第 ${Number(pos) + 1} 列`)
  await expect(delta).toContainText(`→ 第 ${pos} 列`)
  await handle.press('Shift+ArrowUp')
  await expect(delta).toContainText('7 × 5')
  await handle.press('Shift+ArrowDown')
  await expect(delta.locator('span').last()).toContainText('7 × 6')
  expect(sql("select position_x from app_panels where title='库存金额'")).toBe(pos)
  await button(p, '保存布局').click()
  await expect(preview).toHaveCount(0)
  await expect(edit).toBeVisible()
  expect(Number(sql("select position_x from app_panels where title='库存金额'"))).toBe(
    Number(pos) - 1,
  )
  const panelId = sql("select id from app_panels where title='库存金额'")
  const otherId = sql("select id from app_panels where title='库存总计'")
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const policy = (await admin('mutation{policies(insert:{name:"PanelHeightLimit"}){id}}')).data
    .policies[0].id
  try {
    expect(
      (
        await admin(
          `mutation{validations(insert:{policy:{connect:${policy}},collection:"panels",fieldName:"height",operation:"update",rule:"maximum",threshold:6}){id} setAccountPolicies(changes:[{id:"editor",ids:[${policy}],expectedIds:[]}])}`,
        )
      ).errors,
    ).toBeUndefined()
    await edit.click()
    await handle.press('Shift+ArrowDown')
    await button(p, '保存布局').click()
    await expect(
      p.getByRole('alert').filter({
        hasText: `记录 #${panelId} · 高度 的数值或字符数不能大于 6。`,
      }),
    ).toBeVisible()
    await expect(p.locator('section[aria-invalid=true] .panel-handle')).toHaveText('库存金额')
    expect(sql(`select height from app_panels where id=${panelId}`)).toBe('6')
    expect(await warned()).toBe(true)
    await handle.press('Shift+ArrowUp')
    await handle.press('Shift+ArrowUp')
    await button(p, '保存布局').click()
    await expect(edit).toBeVisible()
    expect(sql(`select height from app_panels where id=${panelId}`)).toBe('5')
    await expect(p.locator('section[aria-invalid=true]')).toHaveCount(0)
  } finally {
    expect((await admin(`mutation{policies(id:${policy},delete:true){id}}`)).errors).toBeUndefined()
  }
  await edit.click()
  await handle.press('Shift+ArrowDown')
  const resize = (height: number) =>
    graphql(
      p,
      env.CMS_EDITOR_TOKEN!,
      `mutation{panels(id:${panelId},update:{height:${height}}){id}}`,
    )
  expect((await resize(8)).data.panels).toHaveLength(1)
  await button(p, '保存布局').click()
  await expect(p.getByText('面板已变更或不可用，请查看最新布局。')).toBeVisible()
  expect(sql(`select height from app_panels where id=${panelId}`)).toBe('8')
  const latestLayout = button(p, '查看最新布局')
  await latestLayout.click()
  await expect(preview.locator('figure')).toHaveCount(3)
  await expect(delta.locator('span')).toHaveText([/7 × 5/, /7 × 6/, /最新布局.*7 × 8/])
  expect(await warned()).toBe(true)
  await button(p, '保存布局').click()
  await expect(preview.locator('figure')).toHaveCount(2)
  await expect(p.getByText('面板已变更或不可用，请查看最新布局。')).toBeVisible()
  expect(sql(`select height from app_panels where id=${panelId}`)).toBe('8')
  const merge = button(p, '合并到草稿')
  const choice = preview.getByLabel(`选择布局 #${panelId}`)
  const boardId = sql(`select dashboard_id from app_panels where id=${panelId}`)
  const added = await admin(
    `mutation{panels(insert:{dashboard:{connect:${boardId}},title:"并发新增",source:"products",metric:"countRows"}){id}}`,
  )
  expect(added.errors).toBeUndefined()
  const addedId = added.data.panels[0].id
  try {
    await latestLayout.click()
    await expect(preview.getByRole('alert')).toContainText('面板列表已变化')
    await expect(
      preview.getByRole('listitem').filter({ hasText: `并发新增 #${addedId}` }),
    ).toContainText('不可见')
    await expect(merge).toHaveCount(0)
    expect(await warned()).toBe(true)
  } finally {
    expect((await admin(`mutation{panels(id:${addedId},delete:true){id}}`)).errors).toBeUndefined()
  }
  const otherHandle = p.locator('.panel-handle').filter({ hasText: '库存总计' })
  const oldHeight = sql(`select height from app_panels where id=${otherId}`)
  const resizeOther = (height: number) =>
    admin(`mutation{panels(id:${otherId},update:{height:${height}}){id}}`)
  await otherHandle.press('Shift+ArrowLeft')
  expect((await resizeOther(Number(oldHeight) - 1)).errors).toBeUndefined()
  await latestLayout.click()
  await expect(choice).toBeVisible()
  await expect(merge).toBeDisabled()
  await choice.selectOption('draft')
  await expect(merge).toBeDisabled()
  const otherChoice = preview.getByLabel(`选择布局 #${otherId}`)
  await otherChoice.selectOption('current')
  await expect(merge).toBeEnabled()
  await handle.press('Shift+ArrowDown')
  await expect(merge).toBeDisabled()
  await handle.press('Shift+ArrowUp')
  await choice.selectOption('draft')
  await otherChoice.selectOption('current')
  await expect(merge).toBeEnabled()
  await latestLayout.click()
  await expect(merge).toBeDisabled()
  await choice.selectOption('draft')
  await otherChoice.selectOption('current')
  await merge.click()
  await expect(preview.getByRole('listitem')).toHaveCount(1)
  await expect(delta.locator('span')).toHaveText([/7 × 8/, /7 × 6/])
  expect(sql(`select height from app_panels where id=${panelId}`)).toBe('8')
  expect(await warned()).toBe(true)
  expect((await resize(9)).data.panels).toHaveLength(1)
  const sent = p.waitForRequest(
    (req) =>
      req.resourceType() === 'fetch' && req.postDataJSON()?.query?.startsWith('mutation Edit('),
  )
  await button(p, '保存布局').click()
  const edits = (await sent).postDataJSON().variables.changes
  expect(edits).toHaveLength(1)
  expect(String(edits[0].id)).toBe(panelId)
  expect(edits[0].expected.height).toEqual({ eq: 8 })
  expect(edits[0].patch.height).toBe(6)
  await expect(p.getByText('面板已变更或不可用，请查看最新布局。')).toBeVisible()
  await latestLayout.click()
  await expect(merge).toBeDisabled()
  await choice.selectOption('current')
  await merge.click()
  await expect(preview).toContainText('位置和尺寸没有变化')
  expect(await warned()).toBe(false)
  const beforeAccept = writes
  await button(p, '保存布局').click()
  await expect(edit).toBeVisible()
  expect(writes).toBe(beforeAccept)
  expect(sql(`select height from app_panels where id=${panelId}`)).toBe('9')
  expect((await resizeOther(Number(oldHeight))).errors).toBeUndefined()
  expect((await resize(6)).data.panels).toHaveLength(1)
  await button(p, '刷新').click()
  await expect(card).toBeVisible()
  await edit.click()
  await handle.press('Shift+ArrowDown')
  const edge = sql(`select position_y+height from app_panels where id=${panelId}`)
  const [x, y, w, h] = sql(
    `select position_x,position_y,width,height from app_panels where id=${otherId}`,
  ).split('|')
  const relocate = (left: string, top: string, width: string, height: string) =>
    admin(
      `mutation{panels(id:${otherId},update:{positionX:${left},positionY:${top},width:${width},height:${height}}){id}}`,
    )
  expect((await relocate('0', edge, '12', '3')).errors).toBeUndefined()
  await button(p, '保存布局').click()
  await expect(p.getByRole('alert').filter({ hasText: '面板位置重叠' })).toBeVisible()
  await latestLayout.click()
  const otherDiff = preview.getByRole('listitem').filter({ hasText: `库存总计 #${otherId}` })
  await expect(otherDiff.locator('span').last()).toContainText(
    `最新布局 · 第 1 列，第 ${Number(edge) + 1} 行 · 12 × 3`,
  )
  await expect(delta.locator('span').last()).toContainText('7 × 6')
  expect(await warned()).toBe(true)
  expect(sql(`select height from app_panels where id=${panelId}`)).toBe('6')
  expect(sql(`select position_y from app_panels where id=${otherId}`)).toBe(edge)
  await merge.click()
  await expect(preview.getByRole('alert')).toContainText('重叠')
  await expect(preview.locator('figure')).toHaveCount(3)
  const shorter = String(Number(h) - 1)
  expect((await relocate(x, y, w, shorter)).errors).toBeUndefined()
  await latestLayout.click()
  await expect(otherDiff.locator('span').last()).toContainText(`${w} × ${shorter}`)
  await merge.click()
  await expect(otherDiff).toHaveCount(0)
  await expect(delta.locator('span').nth(1)).toContainText('7 × 7')
  await button(p, '保存布局').click()
  await expect(edit).toBeVisible()
  expect(sql(`select height from app_panels where id=${panelId}`)).toBe('7')
  expect(sql(`select height from app_panels where id=${otherId}`)).toBe(shorter)
  expect((await relocate(x, y, w, h)).errors).toBeUndefined()
  expect((await resize(6)).errors).toBeUndefined()
  await button(p, '刷新').click()
  await expect(card).toBeVisible()
  const invalid = `mutation{panels(changes:[{id:${panelId},patch:{height:4}},{id:${otherId},patch:{width:13}}]){id}}`
  expect((await graphql(p, env.CMS_EDITOR_TOKEN!, invalid)).errors).toBeTruthy()
  expect(sql("select height from app_panels where title='库存金额'")).toBe('6')
  const unauthorized = `mutation{panels(changes:[{id:${panelId},patch:{height:4}}]){id}}`
  for (const token of [env.CMS_OTHER_TOKEN!, env.CMS_READER_TOKEN!]) {
    expect((await graphql(p, token, unauthorized)).errors).toBeTruthy()
    expect(sql("select height from app_panels where title='库存金额'")).toBe('6')
  }
  await p.setViewportSize({ width: 390, height: 844 })
  await expect(edit).toBeHidden()
  await expect(card).toBeVisible()
  expect(await p.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(390)
  await p.setViewportSize({ width: 1360, height: 930 })
  expect((await graphql(p, env.CMS_OTHER_TOKEN!, '{panels{id} dashboards{id}}')).data).toEqual({
    panels: [],
    dashboards: [],
  })
  const original = await p.getByLabel('选择仪表盘').inputValue()
  let copies = 0
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch' && req.postDataJSON().query.startsWith('mutation Change'))
      copies++
  })
  await button(p, '复制仪表盘').click()
  await expect(p.getByLabel('仪表盘名称')).toHaveValue('副本 · 运营分析')
  await p.getByLabel('仪表盘名称').fill('分析副本')
  await button(p, '保存').click()
  await expect(p.getByLabel('选择仪表盘').locator('option:checked')).toHaveText('分析副本')
  await expect(card.locator('strong').first()).toBeVisible()
  expect(copies).toBe(1)
  const duplicate = await p.getByLabel('选择仪表盘').inputValue()
  expect(
    sql(
      `select count(*) from app_panels a join app_panels b on a.title=b.title and a.width=b.width and a.height=b.height and a.position_x=b.position_x and a.position_y=b.position_y and a.metric=b.metric and a.id<>b.id where a.dashboard_id=${original} and b.dashboard_id=${duplicate}`,
    ),
  ).toBe('3')
  await card.getByRole('button', { name: '编辑面板' }).click()
  await p.getByLabel('面板标题').fill('副本金额')
  await button(p, '保存').click()
  await expect(p.getByRole('heading', { name: '副本金额' })).toBeVisible()
  expect(
    sql(`select count(*) from app_panels where dashboard_id=${original} and title='库存金额'`),
  ).toBe('1')
  const moved = p
    .locator('section')
    .filter({ has: p.getByRole('heading', { name: '副本金额' }) })
    .last()
  const panelID = sql(
    `select id from app_panels where dashboard_id=${duplicate} and title='副本金额'`,
  )
  await moved.getByRole('button', { name: '编辑面板' }).click()
  await p.getByLabel('目标仪表盘').selectOption(original)
  const fill = Array.from(
    { length: 47 },
    (_, i) => `('A',${original},'容量样本${i}','products','countRows')`,
  )
  sql(`insert into app_panels(tenant_id,dashboard_id,title,source,metric) values ${fill.join(',')}`)
  await button(p, '保存').click()
  await expect(p.getByText('目标仪表盘已有 50 个面板，请选择其他仪表盘。')).toBeVisible()
  expect(sql(`select dashboard_id from app_panels where id=${panelID}`)).toBe(duplicate)
  sql(`delete from app_panels where dashboard_id=${original} and title like '容量样本%'`)
  await button(p, '保存').click()
  await expect(p.getByLabel('选择仪表盘')).toHaveValue(original)
  await expect(moved).toBeVisible()
  expect(
    sql(
      `select count(*) from app_panels where id=${panelID} and dashboard_id=${original} and position_x is null and width is null`,
    ),
  ).toBe('1')
  await p.getByLabel('选择仪表盘').selectOption(duplicate)
  await expect(moved).toHaveCount(0)
  await button(p, '删除仪表盘').click()
  await button(p, '确认删除').click()
  await expect(p.getByLabel('选择仪表盘')).toHaveValue(original)
  await expect(card).toBeVisible()
  expect(sql(`select count(*) from app_panels where dashboard_id=${duplicate}`)).toBe('0')
  await button(p, '删除仪表盘').click()
  await button(p, '确认删除').click()
  await expect(button(p, '添加面板')).toHaveCount(0)
  expect(sql('select count(*) from app_panels')).toBe('0')
  expect(
    (await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{products(id:${sample},delete:true){id}}`))
      .errors,
  ).toBeUndefined()
})
test('一次性邀请、密码登录、注销及停用时清退持久会话', async ({ page: p, request }) => {
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '账号管理' }).click()
  await button(p, '邀请用户').click()
  await p.getByLabel('姓名').fill('受邀读者')
  const email = 'test-reader@example.invalid'
  await p.getByLabel('邮箱').fill(email)
  const oldLink = await invitationLink(email, () => button(p, '发送邀请').click())
  await expect(p.getByText(/邀请已提交/)).toBeVisible()
  await button(p, '完成').click()
  const pending = p.locator('tbody tr').filter({ hasText: '受邀读者' })
  await expect(pending).toContainText('待激活')
  await pending.getByRole('button', { name: '重发邀请' }).click()
  await expect(p.getByLabel('邮箱')).toHaveAttribute('readonly', '')
  const link = await invitationLink(email, () => button(p, '发送邀请').click())
  const code = link.split('/').at(-1)!
  await button(p, '完成').click()
  const previous = await graphql(p, '', {
    query: 'mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}',
    variables: {
      code: oldLink.split('/').at(-1),
      password: crypto.randomUUID(),
    },
  })
  expect(previous.errors?.length).toBeGreaterThan(0)
  expect(sql("select status from app_accounts where email='test-reader@example.invalid'")).toBe(
    'invited',
  )
  await button(p, '切换账号').click()
  await p.goto(link)
  const password = crypto.randomUUID()
  await p.getByPlaceholder(/设置密码/).fill(password)
  await expect.poll(() => new URL(p.url()).hash.includes('~invite')).toBe(false)
  await button(p, '激活账号').click()
  await expect(p.getByText('账号已激活，请登录。')).toBeVisible()
  expect(sql("select status from app_accounts where email='test-reader@example.invalid'")).toBe(
    'active',
  )
  expect(sql('select count(*) from app_sessions')).toBe('0')
  await p.getByPlaceholder('邮箱').fill(email)
  await p.getByPlaceholder('密码').fill(password)
  await button(p, '进入工作台').click()
  await expect(p.getByText('实时同步')).toBeVisible()
  await expect(button(p, '新增')).toHaveCount(0)
  const repeat = await request.post('/graphql', {
    data: {
      query:
        'mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}',
      variables: { code, password },
    },
  })
  expect((await repeat.json()).errors?.length).toBeGreaterThan(0)
  await button(p, '切换账号').click()
  await button(p, '邮箱登录').click()
  expect(sql('select count(*) from app_sessions')).toBe('0')
  await p.getByPlaceholder('邮箱').fill(email)
  await p.getByPlaceholder('密码').fill(password)
  await button(p, '进入工作台').click()
  await expect(p.getByText('实时同步')).toBeVisible()
  const id = sql("select id from app_accounts where email='test-reader@example.invalid'")
  const old = await p.evaluate(() => sessionStorage.cmsToken)
  const set = (state: string) =>
    graphql(
      p,
      env.CMS_ADMIN_TOKEN!,
      'mutation{accounts(id:"' + id + '",update:{status:"' + state + '"}){id}}',
    )
  let credential = old
  for (const status of ['archived', 'draft', 'suspended']) {
    expect((await set(status)).errors).toBeUndefined()
    await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
    expect(sql("select count(*) from app_sessions where account_id='" + id + "'")).toBe('0')
    const signin = () =>
      graphql(p, '', {
        query: 'mutation($email:String!,$password:String!){login(email:$email,password:$password)}',
        variables: { email, password },
      })
    expect((await signin()).errors?.length).toBeGreaterThan(0)
    await set('active')
    expect((await graphql(p, credential, '{articles{id}}')).errors?.[0].message).toBe(
      'session expired',
    )
    if (status !== 'suspended') {
      credential = (await signin()).data.login
      await login(p, credential)
    }
  }
  expect((await graphql(p, env.CMS_ADMIN_TOKEN!, '{accounts{passwordHash}}')).errors).toBeTruthy()
  expect((await graphql(p, env.CMS_ADMIN_TOKEN!, '{sessions{digest}}')).errors).toBeTruthy()
  const guest = await request.post('/graphql', {
    data: { query: '{articles{id}}' },
  })
  expect((await guest.json()).errors).toBeTruthy()
})
test('管理员配置流程、条件失败全量回滚、暂停和执行记录', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const editor = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '自动化流程' }).click()
  await expect(p.locator('tbody')).toContainText('送审通知')
  expect((await editor('{flows{id}}')).errors).toBeTruthy()
  const flow = (
    await admin('mutation{flows(insert:{name:"送审检查",event:"submitReview",state:"active"}){id}}')
  ).data.flows[0].id
  const add = (kind: string, step: number, role?: string) =>
    `mutation{operations(insert:{flow:{connect:${flow}},kind:"${kind}",step:${step},resolveStep:${step === 1 ? 2 : 'null'},role:${role ? JSON.stringify(role) : 'null'}}){id}}`
  expect((await editor(add('notify', 1, 'reader'))).errors).toBeTruthy()
  expect((await admin(add('notify', 1))).errors).toBeTruthy()
  expect((await admin(add('requireBody', 1, 'reader'))).errors).toBeTruthy()
  expect((await admin(add('notify', 1, 'reader'))).errors).toBeFalsy()
  expect((await admin(add('requireBody', 2))).errors).toBeFalsy()
  const id = (await editor('mutation{articles(insert:{title:"流程回滚"}){id}}')).data.articles[0].id
  const submit = () => editor('mutation{submitReview(id:' + id + ')}')
  const count = (table: string) =>
    sql('select count(*) from app_'  + table + (table === 'runs' ? " WHERE collection='articles' AND item_id=" : ' WHERE article_id=') + id)
  expect((await submit()).errors).toBeTruthy()
  expect(count('notifications')).toBe('0')
  expect(count('runs')).toBe('0')
  expect(sql('select status from app_articles where id=' + id)).toBe('draft')
  await editor('mutation{articles(id:' + id + ',update:{body:"正文"}){id}}')
  expect((await submit()).data.submitReview).toBe(true)
  expect(count('runs')).toBe('2')
  expect(+count('notifications')).toBeGreaterThan(1)
  await p.getByRole('link', { name: '执行记录' }).click()
  await expect(p.locator('tbody')).toContainText('送审检查')
  expect(
    (await admin('mutation{flows(id:' + flow + ',update:{state:"paused"}){id}}')).errors,
  ).toBeFalsy()
  const next = (await editor('mutation{articles(insert:{title:"流程暂停"}){id}}')).data.articles[0]
    .id
  expect((await editor('mutation{submitReview(id:' + next + ')}')).data.submitReview).toBe(true)
  expect(sql('select count(*) from app_runs where item_id=' + next)).toBe('1')
})
test('会话轮换、错误密码保护和改密后清退其他设备的概览页', async ({
  page: p,
  browser,
  request,
}) => {
  const email = 'user-rotate@example.invalid',
    password = crypto.randomUUID(),
    next = crypto.randomUUID()
  const first = await inviteReader(p, email, '会话验证', password)
  await login(p, first)
  const other = await browser.newPage()
  async function signin(pass: string) {
    await other.goto('/')
    await button(other, '邮箱登录').click()
    await other.getByPlaceholder('邮箱').fill(email)
    await other.getByPlaceholder('密码').fill(pass)
    await button(other, '进入工作台').click()
  }
  try {
    await signin(password)
    await other.getByRole('link', { name: '数据概览' }).click()
    await expect(other.locator('a.card strong').first()).toHaveText(/^\d+$/)
    await button(p, '账号安全').click()
    await button(p, '续期当前会话').click()
    await expect(p.getByRole('dialog')).toBeHidden()
    await expect(p.getByText('实时同步')).toBeVisible()
    const expired = async (token: string) =>
      expect((await graphql(p, token, '{currentAccount}')).errors?.[0].message).toBe(
        'session expired',
      )
    await expired(first)
    const renewed = await p.evaluate(() => sessionStorage.cmsToken)
    await button(p, '账号安全').click()
    await p.getByLabel('当前密码').fill('wrong')
    await p.getByLabel('新密码').fill(next)
    await button(p, '修改密码').click()
    await expect(p.getByRole('alert')).toContainText('修改失败')
    expect((await graphql(p, renewed, '{currentAccount}')).data.currentAccount).toBeTruthy()
    await p.getByLabel('当前密码').fill(password)
    await button(p, '修改密码').click()
    await expect(p.getByText('实时同步')).toBeVisible()
    await expect(other.getByPlaceholder('访问令牌')).toBeVisible()
    await expired(renewed)
    await signin(password)
    await expect(other.getByRole('alert')).toContainText('登录失败')
    await signin(next)
    await expect(other.getByText('实时同步')).toBeVisible()
  } finally {
    await other.close()
  }
})

async function activated(p: Page, email: string) {
  const password = crypto.randomUUID()
  const token = await inviteReader(p, email, '账号验证', password)
  await login(p, token)
  return { password, token }
}
async function invitationLink(email: string, issue: () => Promise<void>) {
  const { smtp, messages } = await mailbox()
  try {
    await issue()
    await expect.poll(() => messages.length, { timeout: 9000 }).toBe(1)
    expect(messages[0].includes('To: ' + email)).toBe(true)
    const link = messages[0].match(/https?:\/\/[^\s]+/)![0]
    expect(link.startsWith(env.CMS_INVITE_URLS + '#/~invite/gqs.')).toBe(true)
    return link
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
  }
}

async function mailbox(rejectFirst = false) {
  const messages: string[] = []
  const smtp = new SMTPServer({
    disabledCommands: ['AUTH', 'STARTTLS'],
    onData(stream, _session, done) {
      let text = ''
      stream.on('data', (chunk) => (text += chunk))
      stream.on('end', () => {
        messages.push(text)
        if (rejectFirst && messages.length === 1) {
          return done(Object.assign(new Error('Temporary rejection'), { responseCode: 451 }))
        }
        done()
      })
    },
  })
  await new Promise<void>((resolve, reject) => {
    smtp.once('error', reject)
    smtp.listen(Number(env.CMS_SMTP_PORT), '127.0.0.1', resolve)
  })
  return { smtp, messages }
}

function plainMail(mail: string) {
  const first = mail.split('\r\n\r\n')[2].split('\r\n--')[0]
  return decodeURIComponent(first.replace(/=\r\n/g, '').replaceAll('%', '%25').replaceAll('=', '%'))
}

test('邮件通知按收件人偏好在事务提交后投递，取消时清理重试', async ({ page: p, baseURL }) => {
  test.setTimeout(60000)
  const first = 'notice-a@example.invalid'
  const second = 'notice-b@example.invalid'
  const token = await inviteReader(p, first, '邮件收件甲', crypto.randomUUID())
  const other = await inviteReader(p, second, '邮件收件乙', crypto.randomUUID())
  const id = (email: string) => sql("SELECT id FROM app_accounts WHERE email='" + email + "'")
  const a = id(first)
  const b = id(second)
  const targets = " WHERE recipient IN ('" + a + "','" + b + "')"
  const pending = () => sql('SELECT count(*) FROM app_notification_mail')
  const notices = () => sql('SELECT count(*) FROM app_notifications' + targets)
  const edit = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, 'mutation{' + doc + '}')
  const send = (subject: string) =>
    'sendNotification(requestId:"' + crypto.randomUUID() + '",recipients:["' + a + '","' + b + '"],subject:"' + subject + '",message:"Notice body **bold**")'
  const set = (who: string, value: boolean) =>
    graphql(p, who, 'mutation{setEmailNotifications(emailNotifications:' + value + ')}')
  expect((await set(env.CMS_EDITOR_TOKEN!, true)).errors).toHaveLength(1)
  await login(p, token)
  await p.goto('/#/notifications')
  const toggle = p.getByRole('switch', { name: '邮件通知' })
  await expect(toggle).not.toBeChecked()
  await toggle.click()
  await expect(toggle).toBeChecked()
  await p.reload()
  await expect(toggle).toBeChecked()
  expect((await set(token, true)).data.setEmailNotifications).toBe(true)
  expect(sql("SELECT email FROM app_accounts WHERE email_notifications")).toBe(first)
  const { smtp, messages } = await mailbox()
  try {
    const rollback = await edit('a:' + send('Rollback') + ' b:sendNotification(requestId:"stop",recipients:[],subject:"Stop")')
    expect(rollback.errors?.map((e: Error) => e.message)).toEqual(['operation failed'])
    expect(rollback.data).toBeNull()
    expect(notices()).toBe('0')
    expect(pending()).toBe('0')
    const firstSend = send('First')
    expect((await edit(firstSend)).data.sendNotification).toBe(true)
    await expect.poll(pending).toBe('0')
    expect((await edit(firstSend)).data.sendNotification).toBe(true)
    await expect.poll(pending).toBe('0')
    expect(notices()).toBe('2')
    expect(messages).toHaveLength(1)
    expect(messages[0]).toContain('To: ' + first)
    expect(messages[0]).toContain('Subject: First')
    expect(messages[0]).toContain('Notice body **bold**')
    const mail = messages[0].replace(/=\r\n/g, '')
    expect(mail).toContain('<strong>bold</strong>')
    const link = mail.match(/href=3D"([^"]+)"/)?.[1]
    expect(link).toBe(baseURL + '/#/notifications')
    await p.goto(link!)
    await expect(toggle).toBeChecked()
    expect(messages[0]).not.toContain(second)
    await button(p, 'English').click()
    const en = p.getByRole('switch', { name: 'Email notifications' })
    await en.click()
    await expect(en).not.toBeChecked()
    expect((await set(other, true)).data.setEmailNotifications).toBe(true)
    expect((await edit(send('Second'))).data.sendNotification).toBe(true)
    await expect.poll(pending).toBe('0')
    expect(notices()).toBe('4')
    expect(messages).toHaveLength(2)
    expect(messages[1]).toContain('To: ' + second)
    expect(messages[1]).toContain('Subject: Second')
    expect(messages[1]).not.toContain(first)
    const mention = await edit('comments(insert:{article:{connect:12},body:"Check @' + b + '"}){id}')
    expect(mention.errors).toBeFalsy()
    await expect.poll(pending).toBe('0')
    expect(messages).toHaveLength(3)
    expect(messages[2]).toContain('To: ' + second)
    expect(plainMail(messages[2]).split('\r\n')[0]).toBe('Check @未知用户')
    expect(messages[2]).not.toContain(b)
    expect((await edit('comments(id:' + mention.data.comments[0].id + ',delete:true){id}')).errors).toBeFalsy()
    const article = (await edit('articles(insert:{title:"通知邮件流程"}){id}')).data.articles[0].id
    const role = (name: string) => graphql(p, env.CMS_ADMIN_TOKEN!,
      'mutation{operations(id:1,update:{role:"' + name + '"}){id}}')
    try {
      expect((await role('reader')).errors).toBeFalsy()
      expect((await set(token, true)).data.setEmailNotifications).toBe(true)
      expect((await edit('submitReview(id:' + article + ')')).errors).toBeFalsy()
      await expect.poll(pending).toBe('0')
      expect(messages).toHaveLength(5)
      for (const email of [first, second]) {
        const deliveries = messages.slice(3).filter((msg) => msg.includes('To: ' + email))
        expect(deliveries).toHaveLength(1)
        expect(plainMail(deliveries[0]).split('\r\n')[0]).toBe(email === first ? 'Submitted for review' : '已提交审核')
        expect(deliveries[0]).toContain('Subject: ' + (email === first ? 'Submitted for review' : '=?UTF-8?b?' + Buffer.from('已提交审核').toString('base64') + '?='))
        expect(deliveries[0]).not.toContain(email === first ? second : first)
      }
      expect((await set(token, false)).data.setEmailNotifications).toBe(false)
    } finally {
      expect((await role('publisher')).errors).toBeFalsy()
      sql('DELETE FROM app_articles WHERE id=' + article)
      sql("DELETE FROM app_runs WHERE collection='articles' AND item_id=" + article)
    }
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
  }
  expect((await edit(send('Retry'))).data.sendNotification).toBe(true)
  await expect.poll(() => sql('SELECT account_id FROM app_notification_mail WHERE retry_at>0')).toBe(b)
  expect((await set(other, false)).data.setEmailNotifications).toBe(false)
  expect(pending()).toBe('0')
  expect(notices()).toBe('7')
  sql('DELETE FROM app_notifications' + targets)
  sql("DELETE FROM app_accounts WHERE email IN ('" + first + "','" + second + "')")
})

test('邮件投递前复核收件箱和目录权限，撤权取消，提及按当前权限显示', async ({ page: p, baseURL }) => {
  const email = 'notice-access@example.invalid'
  const token = await inviteReader(p, email, '邮件读者', crypto.randomUUID())
  const id = sql("SELECT id FROM app_accounts WHERE email='" + email + "'")
  const pending = () => sql("SELECT count(*) FROM app_notification_mail WHERE account_id='" + id + "'")
  const role = async (name: string | null) => {
    const result = await graphql(p, env.CMS_ADMIN_TOKEN!,
      'mutation{accounts(id:"' + id + '",update:{role:' + JSON.stringify(name) + '}){id role}}')
    expect(result.data.accounts).toEqual([{ id, role: name }])
  }
  const pref = await graphql(p, token, 'mutation{setEmailNotifications(emailNotifications:true)}')
  expect(pref.data.setEmailNotifications).toBe(true)
  const ids: string[] = []
  const { smtp, messages } = await mailbox()
  try {
    for (const next of [null, 'editor']) {
      await withPeer(p, baseURL!, {
        CMS_REGISTER_MODE:'direct', CMS_REGISTER_URLS:'', CMS_SMTP_PORT:'', CMS_INVITE_URLS:'',
      }, async (origin) => {
        const result = await graphql(p, env.CMS_EDITOR_TOKEN!,
          'mutation{comments(insert:{article:{connect:12},body:"Check @' + id + ' @editor @other @editor x@editor.test"}){id}}',
          origin + '/graphql')
        expect(result.errors).toBeFalsy()
        ids.push(result.data.comments[0].id)
        expect(pending()).toBe('1')
      })
      await role(next)
      await withPeer(p, baseURL!, { CMS_PUBLIC_URL: '' }, async () => {
        await expect.poll(pending).toBe('0')
      })
      expect(sql("SELECT count(*) FROM app_notifications WHERE recipient='" + id + "'")).toBe(String(ids.length))
      if (next === null) {
        expect(messages).toHaveLength(0)
        await role('reader')
      } else {
        expect(messages).toHaveLength(1)
        expect(plainMail(messages[0])).toBe('Check @邮件读者 @内容编辑 @未知用户 @内容编辑 x@editor.test')
        expect(messages[0]).not.toContain('#/notifications')
      }
    }
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
    for (const key of ids) {
      sql('DELETE FROM app_notifications WHERE comment_id=' + key)
      await graphql(p, env.CMS_EDITOR_TOKEN!, 'mutation{comments(id:' + key + ',delete:true){id}}')
    }
    sql("DELETE FROM app_accounts WHERE email='" + email + "'")
  }
})

test('通知邮件重试沿用消息编号，同内容的新通知使用独立编号', async ({ page: p, baseURL }) => {
  test.setTimeout(75000)
  const email = 'notice-retry@example.invalid'
  const token = await inviteReader(p, email, '通知回执', crypto.randomUUID())
  const pref = await graphql(p, token, 'mutation{setEmailNotifications(emailNotifications:true)}')
  expect(pref.data.setEmailNotifications).toBe(true)
  const id = sql("SELECT id FROM app_accounts WHERE email='" + email + "'")
  const pending = " FROM app_notification_mail WHERE account_id='" + id + "'"
  const send = async (origin: string) => {
    const result = await graphql(p, env.CMS_EDITOR_TOKEN!, {
      query: 'mutation($id:ID!,$key:ID!){sendNotification(requestId:$key,recipients:[$id],subject:"Retry notice",message:"Same")}',
      variables: { id, key: crypto.randomUUID() },
    }, origin + '/graphql')
    expect(result.errors).toBeFalsy()
    expect(result.data.sendNotification).toBe(true)
  }
  const { smtp, messages } = await mailbox(true)
  try {
    await withPeer(p, baseURL!, {}, async (origin) => {
      await send(origin)
      await expect.poll(() => messages.length).toBe(1)
    })
    const key = sql('SELECT message_id' + pending + ' AND retry_at>0')
    expect(key).toMatch(/^[a-f0-9-]{36}$/i)
    const header = 'Message-ID: <' + createHash('sha256').update(key).digest('hex') + '@localhost>\r\n'
    await withPeer(p, baseURL!, {}, async (origin) => {
      await expect.poll(() => sql('SELECT count(*)' + pending), {
        intervals: [1000], timeout: 40000,
      }).toBe('0')
      expect(messages).toHaveLength(2)
      await send(origin)
      await expect.poll(() => messages.length).toBe(3)
      await expect.poll(() => sql('SELECT count(*)' + pending)).toBe('0')
    })
    for (const [i, mail] of messages.entries()) {
      expect(mail).toContain('To: ' + email + '\r\n')
      expect(mail).toContain('Subject: Retry notice\r\n')
      const ids = mail.match(/^Message-ID: <[a-f0-9]{64}@localhost>\r\n/gm)
      expect(ids).toHaveLength(1)
      if (i < 2) expect(ids![0]).toBe(header)
      else expect(ids![0]).not.toBe(header)
    }
    expect(sql("SELECT count(*) FROM app_notifications WHERE recipient='" + id + "' AND subject='Retry notice'")).toBe('2')
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
  }
})

test('邮件投递重启恢复，两个实例同时到期只投递一次', async ({ page: p, baseURL }) => {
  test.setTimeout(75000)
  const email = 'notice-restart@example.invalid'
  const token = await inviteReader(p, email, '投递恢复', crypto.randomUUID())
  const pref = await graphql(p, token, 'mutation{setEmailNotifications(emailNotifications:true)}')
  expect(pref.data.setEmailNotifications).toBe(true)
  const id = sql("SELECT id FROM app_accounts WHERE email='" + email + "'")
  const pending = " FROM app_notification_mail WHERE account_id='" + id + "'"
  const send = async (origin: string, subject: string) => {
    const result = await graphql(p, env.CMS_EDITOR_TOKEN!, {
      query: 'mutation Mail($id:ID!,$subject:String!,$key:ID!){sendNotification(requestId:$key,recipients:[$id],subject:$subject,message:"**Restart**")}',
      variables: { id, subject, key: crypto.randomUUID() },
    }, origin + '/graphql')
    expect(result.errors).toBeFalsy()
    expect(result.data.sendNotification).toBe(true)
  }
  // Stop the originating host after it has scheduled real retries with SMTP down.
  await withPeer(p, baseURL!, {}, async (origin) => {
    await send(origin, 'Recovered A')
    await send(origin, 'Recovered B')
    await expect.poll(() => sql('SELECT count(*)' + pending + ' AND retry_at>0')).toBe('2')
  })
  const due = Number(sql('SELECT min(retry_at)' + pending))
  expect(due).toBeGreaterThan(Date.now() / 1000)
  const { smtp, messages } = await mailbox()
  try {
    await withPeer(p, baseURL!, {}, async (origin) => {
      // Wake both workers. Fresh mail must pass the two delayed jobs.
      await send(origin, 'Peer')
      await send(baseURL!, 'Main')
      await expect.poll(() => messages.length).toBe(2)
      expect(Date.now() / 1000).toBeLessThan(due)
      await expect.poll(() => sql('SELECT count(*)' + pending)).toBe('2')
      expect(sql('SELECT count(*)' + pending + ' AND retry_at>0')).toBe('2')
      await expect.poll(() => sql('SELECT count(*)' + pending), {
        intervals: [1000], timeout: 40000,
      }).toBe('0')
      expect(Date.now() / 1000).toBeGreaterThanOrEqual(due)
      expect(messages).toHaveLength(4)
      for (const subject of ['Peer', 'Main', 'Recovered A', 'Recovered B']) {
        const matching = messages.filter((m) => m.includes('Subject: ' + subject + '\r\n'))
        expect(matching).toHaveLength(1)
        expect(matching[0]).toContain('To: ' + email)
      }
    })
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
    sql("DELETE FROM app_notifications WHERE recipient='" + id + "'")
    sql("DELETE FROM app_accounts WHERE id='" + id + "'")
  }
})

test.describe('认证凭证', () => {
  test('双因素扫码、密钥隔离、旧码拒绝、邮箱登录和关闭', async ({ page: p }) => {
    const email = 'factor@example.invalid'
    const { password, token } = await activated(p, email)
    await button(p, '账号安全').click()
    await button(p, '启用双因素认证').click()
    await p.getByLabel('当前密码').fill(password)
    await button(p, '生成密钥').click()
    const secret = await p.getByLabel('手动密钥').inputValue()
    expect(
      await p
        .getByAltText('验证器二维码')
        .evaluate((img) => (img as HTMLImageElement).naturalWidth),
    ).toBe(256)
    const totp = new TOTP({ secret })
    const code = (shift = 0) => totp.generate({ timestamp: Date.now() + shift * 30000 })
    await p.getByLabel('动态码').fill(code(-3))
    await button(p, '确认启用').click()
    await expect(p.getByRole('alert')).toContainText('动态码')
    if (Date.now() % 30000 > 28900) await p.waitForTimeout(1150)
    const used = code(-1)
    await p.getByLabel('动态码').fill(used)
    await button(p, '确认启用').click()
    await expect(p.getByLabel('手动密钥')).toHaveCount(0)
    await expect(p.getByText('实时同步')).toBeVisible()
    expect((await graphql(p, token, '{currentAccount}')).errors[0].message).toBe('session expired')
    expect((await graphql(p, env.CMS_ADMIN_TOKEN!, '{accounts{otpSecret}}')).errors).toBeTruthy()
    expect(
      sql("select otp_secret from app_accounts where email='factor@example.invalid'") !== secret,
    ).toBe(true)
    await button(p, '切换账号').click()
    await button(p, '邮箱登录').click()
    await p.getByPlaceholder('邮箱').fill(email)
    async function enter(value: string) {
      await p.getByPlaceholder('密码', { exact: true }).fill(password)
      await p.getByPlaceholder(/动态码/).fill(value)
      await button(p, '进入工作台').click()
    }
    await enter('')
    await expect(p.getByRole('alert')).toContainText('登录失败')
    await enter(used)
    await expect(p.getByPlaceholder(/动态码/)).toHaveValue('')
    await expect(p.getByRole('alert')).toContainText('登录失败')
    const fresh = code()
    await enter(fresh)
    await expect(p.getByText('实时同步')).toBeVisible()
    await button(p, '账号安全').click()
    await button(p, '关闭双因素认证').click()
    await p.getByLabel('动态码').fill(fresh)
    await button(p, '确认关闭').click()
    await expect(p.getByRole('alert')).toContainText('动态码')
    await p.getByLabel('动态码').fill(code(1))
    await button(p, '确认关闭').click()
    await expect(p.getByLabel('动态码')).toHaveCount(0)
    await expect(p.getByText('实时同步')).toBeVisible()
    expect(
      sql(
        "select count(*) from app_accounts where email='factor@example.invalid' AND otp_secret IS NOT NULL",
      ),
    ).toBe('0')
  })
  test('管理员切换自助注册并修改邮箱规则，旧值冲突不覆盖', async ({ page: p, browser }) => {
    const admin = env.CMS_ADMIN_TOKEN!
    const guest = await browser.newPage()
    const read = '{registrationSettings(id:1){enabled emailFilter}}'
    const change = (enabled: number, pattern: object) => ({
      query:
        'mutation($open:Int!,$rule:TextFilter!){registrationSettings(id:1,update:{enabled:$open,emailFilter:$rule}){enabled}}',
      variables: { open: enabled, rule: pattern },
    })
    const original = JSON.parse(env.CMS_REGISTER_EMAIL_FILTER!)
    const state = () => sql('SELECT enabled,email_filter FROM app_registration_settings WHERE id=1')
    try {
      expect((await graphql(p, '', read)).errors).toBeTruthy()
      expect((await graphql(p, env.CMS_EDITOR_TOKEN!, change(0, {}))).errors).toBeTruthy()
      await login(p, admin)
      await p.getByRole('link', { name: '账号管理' }).click()
      await button(p, '注册设置').click()
      const dialog = p.getByRole('dialog')
      const pattern = dialog.getByLabel('匹配内容').first()
      await expect(pattern).toHaveValue(original.regex)
      const toggle = dialog.getByRole('checkbox', { name: '允许自助注册' })
      await toggle.click()
      await pattern.fill('[')
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog.getByRole('alert')).toContainText('保存失败')
      expect(state()).toBe('1|' + JSON.stringify(original))
      await pattern.fill('reader@example[.]invalid')
      await dialog.getByLabel('匹配方式').selectOption('and')
      await dialog.getByRole('button', { name: '添加条件' }).click()
      await dialog.getByLabel('匹配内容').last().fill('@example.invalid')
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog).toHaveCount(0)
      expect(state()).toBe(
        '0|' +
          JSON.stringify({
            and: [{ regex: 'reader@example[.]invalid' }, { endsWith: '@example.invalid' }],
          }),
      )
      const attempt = {
        query:
          'mutation($password:String!){registerUser(email:"reader@example.invalid",password:$password)}',
        variables: { password: crypto.randomUUID() },
      }
      expect((await graphql(p, '', attempt)).errors).toBeTruthy()
      await guest.goto('/')
      const loaded = guest.waitForResponse(
        (r) =>
          r.url().endsWith('/graphql') &&
          !!r.request().postData()?.includes('registrationSettings'),
      )
      await button(guest, '邮箱登录').click()
      expect((await (await loaded).json()).data.registrationSettings).toEqual([
        { enabled: 0, verifyEmail: 1 },
      ])
      await expect(button(guest, '注册账号')).toHaveCount(0)
      await button(p, '注册设置').click()
      await expect(pattern).toHaveValue('reader@example[.]invalid')
      expect(
        (await graphql(p, admin, change(1, { eq: 'other@example.invalid' }))).errors,
      ).toBeUndefined()
      await toggle.click()
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog.getByRole('alert')).toContainText('设置已变更')
      expect(state()).toBe('1|' + JSON.stringify({ eq: 'other@example.invalid' }))
      expect((await graphql(p, '', attempt)).errors).toBeTruthy()
      await button(guest, '令牌').click()
      await button(guest, '邮箱登录').click()
      await expect(button(guest, '注册账号')).toBeVisible()
      await dialog.getByRole('button', { name: '取消' }).click()
      await button(p, 'English').click()
      await button(p, 'Registration settings').click()
      const rules = dialog.getByLabel('Match rule')
      await expect(dialog.getByLabel('Match value')).toHaveValue('other@example.invalid')
      await rules.first().selectOption('or')
      await dialog.getByRole('button', { name: 'Add rule' }).click()
      await rules.last().selectOption('not')
      await dialog.getByLabel('Match value').last().fill('@example.invalid')
      await dialog.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(dialog).toHaveCount(0)
      expect(state()).toBe(
        '1|' +
          JSON.stringify({
            or: [{ eq: 'other@example.invalid' }, { not: { endsWith: '@example.invalid' } }],
          }),
      )
      expect((await graphql(p, '', attempt)).errors).toBeTruthy()
    } finally {
      await guest.close()
      expect((await graphql(p, admin, change(1, original))).errors).toBeUndefined()
    }
  })
  test('邮箱列表与忽略大小写的条件在保存后仍可组合和排除', async ({ page: p }) => {
    const admin = env.CMS_ADMIN_TOKEN!
    const { smtp, messages } = await mailbox()
    const list = ['allowed@example.invalid', 'second@example.invalid']
    const attempt = (email: string) =>
      graphql(p, '', {
        query:
          'mutation($email:String!,$password:String!){registerUser(email:$email,password:$password)}',
        variables: { email, password: crypto.randomUUID() },
      })
    try {
      await login(p, admin)
      await p.getByRole('link', { name: '账号管理' }).click()
      await button(p, '注册设置').click()
      const dialog = p.getByRole('dialog')
      const rules = dialog.getByLabel('匹配方式')
      await rules.first().selectOption('in')
      await dialog.getByLabel('每行一个值').fill(list.join('\n'))
      await rules.first().selectOption('and')
      await dialog.getByRole('button', { name: '添加条件' }).click()
      await rules.last().selectOption('not')
      await rules.last().selectOption('iStartsWith')
      await dialog.getByLabel('匹配内容').fill('SECOND')
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog).toHaveCount(0)
      await button(p, '注册设置').click()
      await expect(dialog.getByLabel('每行一个值')).toHaveValue(list.join('\n'))
      await expect(rules.last()).toHaveValue('iStartsWith')
      expect((await attempt(list[1])).errors).toBeTruthy()
      expect((await attempt('outside@example.invalid')).errors).toBeTruthy()
      expect((await attempt(list[0])).data.registerUser).toBe(true)
      expect(sql("SELECT status FROM app_accounts WHERE email='allowed@example.invalid'")).toBe(
        'unverified',
      )
      await expect.poll(() => messages.length, { timeout: 9000 }).toBe(1)
    } finally {
      smtp.close()
      expect(
        (
          await graphql(p, admin, {
            query:
              'mutation($filter:TextFilter!){registrationSettings(id:1,update:{emailFilter:$filter}){id}}',
            variables: { filter: JSON.parse(env.CMS_REGISTER_EMAIL_FILTER!) },
          })
        ).errors,
      ).toBeUndefined()
    }
  })
  test('在线切换邮箱验证，旧设置冲突且仅新账号免验证', async ({ page: p, browser }) => {
    const admin = env.CMS_ADMIN_TOKEN!
    const guest = await browser.newPage()
    const change = (value: number) =>
      `mutation{registrationSettings(id:1,update:{verifyEmail:${value}}){verifyEmail}}`
    const saved = () => sql('SELECT verify_email FROM app_registration_settings WHERE id=1')
    try {
      expect(saved()).toBe('1')
      expect((await graphql(p, env.CMS_EDITOR_TOKEN!, change(0))).errors).toBeTruthy()
      await login(p, admin)
      await p.getByRole('link', { name: '账号管理' }).click()
      const dialog = p.getByRole('dialog')
      const verify = dialog.getByRole('checkbox', { name: '注册时验证邮箱' })
      const save = dialog.getByRole('button', { name: '保存' })
      await button(p, '注册设置').click()
      await expect(verify).toBeChecked()
      await verify.click()
      await save.click()
      await expect(dialog).toHaveCount(0)
      expect(saved()).toBe('0')
      await guest.goto('/')
      await button(guest, '邮箱登录').click()
      await button(guest, '注册账号').click()
      await guest.getByPlaceholder('邮箱').fill('online-mode@example.invalid')
      await guest.getByPlaceholder(/设置密码/).fill(crypto.randomUUID())
      await button(guest, '创建账号').click()
      await expect(guest.getByText(/请使用刚设置的密码登录/)).toBeVisible()
      expect(
        sql(
          "SELECT a.status,count(s.digest) FROM app_accounts a LEFT JOIN app_sessions s ON a.id=s.account_id WHERE a.email='online-mode@example.invalid' GROUP BY a.status",
        ),
      ).toBe('active|0')
      await button(p, '注册设置').click()
      await expect(verify).not.toBeChecked()
      expect((await graphql(p, admin, change(1))).errors).toBeUndefined()
      await save.click()
      await expect(dialog.getByRole('alert')).toContainText('设置已变更')
      expect(saved()).toBe('1')
    } finally {
      await guest.close()
      expect((await graphql(p, admin, change(1))).errors).toBeUndefined()
    }
  })
  test('不分配角色时仅允许账号自助，授予和清空角色即时生效', async ({ page: p }) => {
    const admin = env.CMS_ADMIN_TOKEN!
    const email = 'unassigned@example.invalid'
    const variables = { email, password: crypto.randomUUID() }
    await login(p, admin)
    await p.getByRole('link', { name: '账号管理' }).click()
    const dialog = p.getByRole('dialog')
    async function configure(label: string) {
      await button(p, '注册设置').click()
      await dialog.getByLabel('默认注册角色').selectOption({ label })
      await dialog.getByRole('checkbox', { name: '注册时验证邮箱' }).click()
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog).toHaveCount(0)
    }
    try {
      await configure('不分配角色')
      expect(
        sql(
          'SELECT count(*) FROM app_registration_settings WHERE default_role IS NULL AND verify_email=0',
        ),
      ).toBe('1')
      expect(
        (
          await graphql(p, '', {
            query:
              'mutation($email:String!,$password:String!){registerUser(email:$email,password:$password)}',
            variables,
          })
        ).data.registerUser,
      ).toBe(true)
      await button(p, '注册设置').click()
      await expect(dialog.getByLabel('默认注册角色').locator('option:checked')).toHaveText(
        '不分配角色',
      )
      await dialog.getByRole('button', { name: '取消' }).click()
      await configure('读者')
      const id = sql(
        "SELECT id FROM app_accounts WHERE email='unassigned@example.invalid' AND role IS NULL AND status='active'",
      )
      expect(id).toBeTruthy()
      const token = (
        await graphql(p, '', {
          query:
            'mutation($email:String!,$password:String!){login(email:$email,password:$password)}',
          variables,
        })
      ).data.login
      const run = (query: string) => graphql(p, token, query)
      expect((await run('{currentAccount}')).data.currentAccount).toBeTruthy()
      expect((await run('{cms{name}}')).data.cms).toEqual([])
      expect((await run('{products{id}}')).errors).toBeTruthy()
      await button(p, '切换账号').click()
      await p.getByPlaceholder('访问令牌').fill(token)
      await button(p, '进入工作台').click()
      await expect(p.getByText('暂未分配内容权限，请联系管理员。')).toBeVisible()
      await button(p, 'English').click()
      await expect(p.getByText(/No content access/)).toBeVisible()
      const assign = (role: string | null) =>
        graphql(p, admin, {
          query: 'mutation($id:ID!,$role:String){accounts(id:$id,update:{role:$role}){role}}',
          variables: { id, role },
        })
      expect((await assign('publisher')).data.accounts[0].role).toBe('publisher')
      expect((await run('{products(id:1){id}}')).data.products).toHaveLength(1)
      const share = (
        await run(
          'mutation{saveShare(collection:"products",item:1,name:"test",starts:0,ends:0,limit:0)}',
        )
      ).data.saveShare
      expect(share).toBeTruthy()
      expect((await assign(null)).data.accounts[0].role).toBeNull()
      expect(sql("SELECT count(*) FROM app_shares WHERE owner_id='" + id + "'")).toBe('0')
      expect((await run('{products{id}}')).errors).toBeTruthy()
      await button(p, '简体中文').click()
      await button(p, '切换账号').click()
      await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
    } finally {
      await graphql(
        p,
        admin,
        'mutation{registrationSettings(id:1,update:{defaultRole:"reader",verifyEmail:1}){id}}',
      )
    }
  })
  test('默认注册角色只影响新账号，切换角色后旧链接仍可激活', async ({ page: p }) => {
    const admin = env.CMS_ADMIN_TOKEN!
    const { smtp, messages } = await mailbox()
    const change = (role: string) => ({
      query:
        'mutation($role:String!){registrationSettings(id:1,update:{defaultRole:$role}){defaultRole}}',
      variables: { role },
    })
    const saved = () => sql('SELECT default_role FROM app_registration_settings WHERE id=1')
    const status = () =>
      sql("SELECT role,status FROM app_accounts WHERE email='role-change@example.invalid'")
    try {
      expect(saved()).toBe('reader')
      expect((await graphql(p, admin, change('admin'))).errors).toBeTruthy()
      expect((await graphql(p, env.CMS_EDITOR_TOKEN!, change('publisher'))).errors).toBeTruthy()
      expect(
        (await graphql(p, '', '{registrationSettings(id:1){defaultRole}}')).errors,
      ).toBeTruthy()
      await login(p, admin)
      await p.getByRole('link', { name: '账号管理' }).click()
      const dialog = p.getByRole('dialog')
      const select = dialog.getByLabel('默认注册角色')
      await button(p, '注册设置').click()
      await expect(select).toHaveValue('reader')
      await select.selectOption('editor')
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog).toHaveCount(0)
      expect(saved()).toBe('editor')
      const request = {
        query:
          'mutation($password:String!){registerUser(email:"role-change@example.invalid",password:$password)}',
        variables: { password: crypto.randomUUID() },
      }
      expect((await graphql(p, '', request)).data.registerUser).toBe(true)
      await expect.poll(() => messages.length, { timeout: 9000 }).toBe(1)
      expect(status()).toBe('editor|unverified')
      await button(p, '注册设置').click()
      await expect(select).toHaveValue('editor')
      expect((await graphql(p, admin, change('publisher'))).errors).toBeUndefined()
      await select.selectOption('reader')
      await dialog.getByRole('button', { name: '保存' }).click()
      await expect(dialog.getByRole('alert')).toContainText('设置已变更')
      expect(saved()).toBe('publisher')
      const link = messages[0].match(/https?:\/\/[^\s]+/)![0]
      await p.goto(link)
      await button(p, '确认注册').click()
      await expect.poll(status).toBe('editor|active')
    } finally {
      smtp.close()
      expect((await graphql(p, admin, change('reader'))).errors).toBeUndefined()
    }
  })
  test('自助注册验证邮箱、重复申请、单次激活和默认角色', async ({ page: p }) => {
    const { smtp, messages } = await mailbox()
    const email = 'signup@example.invalid'
    const password = crypto.randomUUID()
    const count = () =>
      sql("SELECT count(*) FROM app_accounts WHERE email='signup@example.invalid'")
    const pending = () =>
      sql(
        "SELECT count(*) FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE s.kind='register' AND a.email='signup@example.invalid'",
      )
    try {
      for (const doc of [
        '{registrations{digest}}',
        'mutation{registerUser(email:"a",password:"b",role:"publisher")}',
      ])
        expect(validate(schema, parse(doc))).not.toHaveLength(0)
      await p.goto('/')
      await button(p, '邮箱登录').click()
      await button(p, '注册账号').click()
      await p.getByPlaceholder('姓（选填）').fill(' 张 ')
      await p.getByPlaceholder('名（选填）').fill(' 读者 ')
      await p.getByPlaceholder(/设置密码/).fill(password)
      await p.getByPlaceholder('邮箱').fill(email + '.other')
      await button(p, '发送验证邮件').click()
      await expect(p.getByText('注册失败，请检查邮箱、姓名和密码。')).toBeVisible()
      expect(
        sql("SELECT count(*) FROM app_accounts WHERE email='signup@example.invalid.other'"),
      ).toBe('0')
      await p.getByPlaceholder('邮箱').fill(email.toUpperCase())
      await p.getByPlaceholder(/设置密码/).fill(password)
      await button(p, '发送验证邮件').click()
      await expect(p.getByRole('status').filter({ hasText: '若邮箱可注册' })).toBeVisible()
      await expect.poll(() => messages.length, { timeout: 9000 }).toBe(1)
      expect(messages[0].includes('To: ' + email)).toBe(true)
      expect(count()).toBe('1')
      expect(pending()).toBe('1')
      const account = await graphql(
        p,
        env.CMS_ADMIN_TOKEN!,
        '{accounts(where:{email:{eq:"signup@example.invalid"}}){name firstName lastName status}}',
      )
      expect(account.data.accounts).toEqual([
        {
          name: '张 读者',
          firstName: '读者',
          lastName: '张',
          status: 'unverified',
        },
      ])
      const loginDoc = {
        query: 'mutation($email:String!,$password:String!){login(email:$email,password:$password)}',
        variables: { email, password },
      }
      expect((await graphql(p, '', loginDoc)).errors).toBeTruthy()
      const link = messages[0].match(/https?:\/\/[^\s]+/)![0]
      expect(link.startsWith(env.CMS_REGISTER_URLS!.split(' ')[0] + '#/~verify/gqs.')).toBe(true)
      await p.goto(link)
      await expect(button(p, '确认注册')).toBeVisible()
      expect(p.url().includes('gqs.')).toBe(false)
      expect(count()).toBe('1')
      await button(p, 'English').click()
      await button(p, 'Confirm registration').click()
      await expect(p.getByText('Email verified. Sign in.')).toBeVisible()
      expect(pending()).toBe('0')
      expect(
        sql("SELECT tenant_id,role,name FROM app_accounts WHERE email='signup@example.invalid'"),
      ).toBe('A|reader|张 读者')
      const code = link.split('/').at(-1)
      expect(
        (
          await graphql(p, '', {
            query: 'mutation($code:String!){registerUserVerify(code:$code)}',
            variables: { code },
          })
        ).errors,
      ).toBeTruthy()
      const duplicate = await graphql(p, '', {
        query:
          'mutation($email:String!,$password:String!){registerUser(email:$email,password:$password)}',
        variables: { email, password: crypto.randomUUID() },
      })
      expect(duplicate.data.registerUser).toBe(true)
      expect(pending()).toBe('0')
      expect(count()).toBe('1')
      await p.getByPlaceholder('Email', { exact: true }).fill(email)
      await p.getByPlaceholder('Password', { exact: true }).fill(password)
      await button(p, 'Sign in').click()
      await expect(p.getByText('实时同步')).toBeVisible()
      await expect(button(p, '新增')).toHaveCount(0)
      expect(messages.length).toBe(1)
    } finally {
      smtp.close()
    }
  })
  test('本机 SMTP 找回密码、未知邮箱隐藏、重置码单次使用和撤销旧会话', async ({
    page: p,
    browser,
  }) => {
    const email = 'recover@example.invalid'
    const { token } = await activated(p, email)
    const { smtp, messages } = await mailbox()
    const other = await browser.newPage()
    try {
      const unknown = await p.request.post('/graphql', {
        data: {
          query: 'mutation{passwordRequest(email:"missing@example.invalid")}',
        },
      })
      expect((await unknown.json()).data.passwordRequest).toBe(true)
      await other.goto('/')
      await button(other, '邮箱登录').click()
      await button(other, '忘记密码').click()
      await other.getByPlaceholder('邮箱').fill(email)
      await button(other, '发送重置码').click()
      await expect(other.getByPlaceholder('重置码')).toBeVisible()
      await expect.poll(() => messages.length, { timeout: 9000 }).toBe(1)
      expect(messages[0].includes('To: ' + email)).toBe(true)
      const code = messages[0].match(/gqs\.[A-Za-z0-9]+/)![0]
      const password = crypto.randomUUID()
      await other.getByPlaceholder('重置码').fill(code)
      await other.getByPlaceholder(/设置密码/).fill(password)
      await button(other, '重置密码').click()
      await expect(other.getByText(/密码已重置/)).toBeVisible()
      await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
      expect((await graphql(p, token, '{currentAccount}')).errors[0].message).toBe(
        'session expired',
      )
      const replay = await p.request.post('/graphql', {
        data: {
          query:
            'mutation($code:String!,$password:String!){passwordReset(code:$code,password:$password)}',
          variables: { code, password: crypto.randomUUID() },
        },
      })
      expect((await replay.json()).errors).toBeTruthy()
      await other.getByPlaceholder('邮箱').fill(email)
      await other.getByPlaceholder('密码', { exact: true }).fill(password)
      await button(other, '进入工作台').click()
      await expect(other.getByText('实时同步')).toBeVisible()
      expect(sql("select count(*) from app_sessions where kind='reset'")).toBe('0')
    } finally {
      await other.close()
      smtp.close()
    }
  })
})

test('单例集合按租户直达详情，取消、保存和只读权限', async ({ page: p, browser }) => {
  const other = await browser.newPage()
  const read = '{siteSettings{name tagline}}'
  const original = "SELECT name FROM app_site_settings WHERE tenant_id='A'"
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    const meta = await graphql(p, env.CMS_ADMIN_TOKEN!, '{cms{name singleton canCreate canDelete}}')
    expect(meta.data.cms.filter((c: any) => c.singleton)).toEqual([
      { name: 'siteSettings', singleton: true, canCreate: true, canDelete: false },
    ])
    await p.getByRole('link', { name: '站点设置' }).click()
    const name = p.getByLabel('站点名称')
    await expect(name).toHaveValue(sql(original))
    await expect(p.getByRole('table')).toHaveCount(0)
    await expect(button(p, '新增')).toHaveCount(0)
    await name.fill('尚未提交')
    await button(p, '取消').click()
    await expect(name).toHaveValue('设计手记')
    await name.fill('设计周刊')
    await p.getByLabel('站点简介').fill('每周精选')
    await button(p, '保存').click()
    await expect(p.getByRole('heading', { name: '设计周刊' })).toBeVisible()
    expect(sql(original)).toBe('设计周刊')
    await p.reload()
    await expect(name).toHaveValue('设计周刊')
    await expect(p.getByLabel('站点简介')).toHaveValue('每周精选')
    const rows = [{ name: '设计周刊', tagline: '每周精选' }]
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, read)).data.siteSettings).toEqual(rows)
    expect((await graphql(p, env.CMS_OTHER_TOKEN!, read)).data.siteSettings).toEqual([
      { name: '摄影手记', tagline: null },
    ])
    for (const arg of ['insert:{name:"新增"}', 'id:1,delete:true', 'id:1,update:{name:"被修改"}']) {
      const result = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{siteSettings(${arg}){id}}`)
      expect(result.errors?.length).toBeGreaterThan(0)
    }
    expect(sql(original)).toBe('设计周刊')
    await login(other)
    await other.goto('/#/siteSettings/~new')
    await expect(other).toHaveURL(/#\/siteSettings$/)
    await expect(other.getByText('设计周刊').first()).toBeVisible()
    await expect(button(other, '保存')).toHaveCount(0)
  } finally {
    await other.close()
    sql("UPDATE app_site_settings SET name='设计手记',tagline=NULL WHERE tenant_id='A'")
  }
})
test('空单例首次保存只创建一行，过期表单不能覆盖', async ({ page: p, browser }) => {
  const other = await browser.newPage()
  const scope = " FROM app_site_settings WHERE tenant_id='A'"
  const read = '{siteSettings{name tagline}}'
  try {
    sql('DELETE' + scope)
    expect(await graphql(p, env.CMS_ADMIN_TOKEN!, read)).toEqual({ data: { siteSettings: [] } })
    const denied = await graphql(p, env.CMS_EDITOR_TOKEN!, 'mutation{siteSettings(insert:{name:"越权"}){id}}')
    expect(denied.errors).toHaveLength(1)
    for (const page of [p, other]) {
      await login(page, env.CMS_ADMIN_TOKEN)
      await page.getByRole('link', { name: '站点设置' }).click()
      await expect(page.getByLabel('站点名称')).toHaveValue('')
      await expect(button(page, '新增')).toHaveCount(0)
    }
    await p.getByLabel('站点名称').fill('草稿')
    await button(p, '取消').click()
    await expect(p.getByLabel('站点名称')).toHaveValue('')
    expect(sql('SELECT count(*)' + scope)).toBe('0')
    await other.getByLabel('站点名称').fill('另一份草稿')
    const invalid = await graphql(
      p, env.CMS_ADMIN_TOKEN!,
      'mutation{siteSettings(insert:{name:"无效",themeOverrides:{darkPrimary:"red"}}){name}}',
    )
    expect(invalid.errors?.map((e: { message: string }) => e.message)).toEqual(['invalid theme color'])
    expect(sql('SELECT count(*)' + scope)).toBe('0')
    await p.getByLabel('站点名称').fill('初始站点')
    await button(p, '保存').click()
    await expect(p.getByRole('heading', { name: '初始站点' })).toBeVisible()
    await button(other, '保存').click()
    await expect(other.locator('.panel [role=alert]')).toBeVisible()
    await expect(other.getByLabel('站点名称')).toHaveValue('另一份草稿')
    expect(sql('SELECT count(*)' + scope)).toBe('1')
    expect(sql('SELECT name' + scope)).toBe('初始站点')
    await button(other, '取消').click()
    await expect(other.getByLabel('站点名称')).toHaveValue('初始站点')
    await p.getByLabel('站点名称').fill('更新站点')
    await button(p, '保存').click()
    await expect(p.getByRole('heading', { name: '更新站点' })).toBeVisible()
    expect(await graphql(p, env.CMS_ADMIN_TOKEN!, read)).toEqual({
      data: { siteSettings: [{ name: '更新站点', tagline: null }] },
    })
    expect(sql("SELECT name FROM app_site_settings WHERE tenant_id='B'")).toBe('摄影手记')
  } finally {
    await other.close()
    sql('DELETE' + scope)
    sql("INSERT INTO app_site_settings(id,tenant_id,name) VALUES(1,'A','设计手记')")
  }
})
test('登录页仅展示已公开的本站信息，撤回后恢复默认标题', async ({ page: p, browser }) => {
  const guest = await browser.newPage()
  const query =
    '{loginProjects{name tagline publicNote defaultAppearance lightPrimary darkPrimary lightBackground darkBackground projectColor projectLogo publicForeground publicBackground publicFavicon}}'
  const anonymous = async (query: string) =>
    (await guest.request.post('/graphql', { data: { query } })).json()
  const scope = " FROM app_site_settings WHERE tenant_id='A'"
  const assets: [string, string][] = []
  try {
    sql("UPDATE app_site_settings SET login_visibility='public' WHERE tenant_id='B'")
    expect(await anonymous(query)).toEqual({ data: { loginProjects: [] } })
    await login(p, env.CMS_ADMIN_TOKEN)
    const icon = await p.locator('.brand').screenshot()
    const upload = async (label: string, buffer: Buffer) => {
      const id = await addAsset(p, env.CMS_ADMIN_TOKEN!, label, buffer)
      assets.push([env.CMS_ADMIN_TOKEN!, id])
      return id
    }
    const logo = await upload('站点图案', icon)
    const foreground = await upload(
      '站点前景',
      Buffer.from((await twoTone(p)).split(',')[1], 'base64'),
    )
    const background = await upload('站点背景', await p.locator('aside').first().screenshot())
    const favicon = await upload('站点图标', await p.locator('.brand .logo').screenshot())
    const foreign = await addAsset(p, env.CMS_OTHER_TOKEN!, '外站图案', icon)
    assets.push([env.CMS_OTHER_TOKEN!, foreign])
    const file = await upload('普通文档', Buffer.from('plain'))
    const sources = [
      ['站点标志', '站点图案', logo, 'logo_id'],
      ['登录前景图', '站点前景', foreground, 'foreground_id'],
      ['登录背景图', '站点背景', background, 'background_id'],
      ['浏览器图标', '站点图标', favicon, 'favicon_id'],
    ] as const
    for (const [, , , column] of sources) {
      const field = column.replace('_id', 'Id')
      for (const id of [foreign, file]) {
        const result = await graphql(
          p,
          env.CMS_ADMIN_TOKEN!,
          `mutation{siteSettings(id:1,update:{${field}:${id}}){id}}`,
        )
        expect(result.errors).toHaveLength(1)
        expect(sql('SELECT count(' + column + ')' + scope)).toBe('0')
      }
    }
    const choices: string[] = []
    p.on('request', (req) => {
      if (req.url().endsWith('/graphql') && req.postData()?.includes('query Choices'))
        choices.push(req.postDataJSON().query)
    })
    await p.getByRole('link', { name: '站点设置' }).click()
    for (const [field, label] of sources) {
      const picker = p.getByRole('combobox', { name: field })
      await expect(picker).not.toContainText('外站图案')
      await expect(picker).not.toContainText('普通文档')
      await picker.selectOption({ label })
    }
    expect(choices).toHaveLength(1)
    expect(choices[0].match(/:assets\(/g)).toHaveLength(1)
    await p.getByLabel('站点简介').fill('春季特刊')
    await p.getByRole('textbox', { name: '登录提示' }).fill('<b>仅限成员</b>')
    await p.getByLabel('登录页展示').selectOption('public')
    const appearance = p.getByLabel('登录页外观')
    await expect(appearance).toHaveValue('auto')
    await appearance.selectOption('dark')
    await p.getByLabel('浅色主题主色').fill('#125499')
    await p.getByLabel('深色主题主色').fill('#77ccff')
    await p.getByLabel('浅色页面背景').fill('#f9ffee')
    await p.getByLabel('深色页面背景').fill('#142233')
    await p.getByLabel('标志颜色').fill('#1246ab')
    await button(p, '保存').click()
    await expect(p.getByText('操作成功', { exact: true })).toBeVisible()
    expect(sql('SELECT login_visibility' + scope)).toBe('public')
    expect(sql('SELECT default_appearance' + scope)).toBe('dark')
    const colors = () => JSON.parse(sql('SELECT theme_overrides' + scope))
    const initial = { light_primary: '#125499', dark_primary: '#77ccff', light_background: '#f9ffee', dark_background: '#142233' }
    expect(colors()).toEqual(initial)
    expect(sql('SELECT project_color' + scope)).toBe('#1246ab')
    const [preview, publicForeground, publicBackground, publicFavicon] = sources.map(
      ([, , id, column]) => {
        expect(sql('SELECT ' + column + scope)).toBe(String(id))
        const src = sql("SELECT preview FROM app_assets WHERE tenant_id='A' AND id=" + id)
        expect(src).toMatch(/^data:image\//)
        return src
      },
    )
    expect(new Set([preview, publicForeground, publicBackground, publicFavicon]).size).toBe(4)
    const published = {
      data: {
        loginProjects: [
          {
            name: '设计手记',
            tagline: '春季特刊',
            publicNote: '<b>仅限成员</b>',
            defaultAppearance: 'dark',
            lightPrimary: '#125499', darkPrimary: '#77ccff',
            lightBackground: '#f9ffee', darkBackground: '#142233',
            projectColor: '#1246ab',
            projectLogo: preview,
            publicForeground,
            publicBackground,
            publicFavicon,
          },
        ],
      },
    }
    expect(await anonymous(query)).toEqual(published)
    for (const doc of [
      '{loginProjects{id}}',
      '{loginProjects{lightPrimary themeOverrides}}',
      '{loginProjects(where:{id:{eq:1}}){name}}',
      '{siteSettings{name}}',
      '{siteSettings{logoId}}',
      '{assets{fileData}}',
      '{siteSettings{id}}',
      '{siteSettings{loginVisibility}}',
      '{siteSettings(id:2){name}}',
      '{siteSettings(where:{id:{eq:1}}){name}}',
      'mutation{siteSettings(id:1,update:{name:"改名"}){name}}',
    ]) {
      expect((await anonymous(doc)).errors, doc).toHaveLength(1)
    }
    const bad = await graphql(
      p,
      env.CMS_ADMIN_TOKEN!,
      'mutation{siteSettings(id:1,update:{name:"无效",projectColor:"#Z23456"}){name}}',
    )
    expect(bad.errors?.map((e: { message: string }) => e.message)).toEqual([
      'invalid project color',
    ])
    const invalid = await graphql(
      p,
      env.CMS_ADMIN_TOKEN!,
      'mutation{siteSettings(id:1,update:{name:"无效",defaultAppearance:"DARK"}){name}}',
    )
    expect(invalid.errors?.map((e: { message: string }) => e.message)).toEqual([
      'invalid login appearance',
    ])
    const badTheme = await graphql(
      p, env.CMS_ADMIN_TOKEN!,
      'mutation{siteSettings(id:1,update:{name:"无效",mergeThemeOverrides:{darkPrimary:"red"}}){name}}',
    )
    expect(badTheme.errors?.map((e: { message: string }) => e.message)).toEqual(['invalid theme color'])
    expect(await anonymous(query)).toEqual(published)
    await guest.goto('/')
    const form = guest.locator('form.login')
    await expect(form.getByRole('heading')).toHaveText('设计手记')
    await expect(form).toHaveCSS('background-color', 'rgb(32, 39, 57)')
    const screen = guest.locator('.login-page')
    const submit = form.locator('button[type=submit]')
    await expect(submit).toHaveCSS('background-color', 'rgb(119, 204, 255)')
    await expect(screen).toHaveCSS('background-color', 'rgb(20, 34, 51)')
    await expect(form).toContainText('春季特刊')
    await expect(form).toContainText('<b>仅限成员</b>')
    await expect(form.locator('b')).toHaveCount(0)
    await expect(form.locator('.logo img')).toHaveAttribute('src', preview)
    const art = guest.locator('.login-art')
    const iconLink = guest.locator('head link[rel=icon]')
    await expect(iconLink).toHaveAttribute('href', publicFavicon)
    await expect(art).toBeVisible()
    await expect(art.locator('img').first()).toHaveAttribute('src', publicBackground)
    await expect(art.locator('img').last()).toHaveAttribute('src', publicForeground)
    await expect
      .poll(() =>
        art
          .locator('img')
          .evaluateAll((images) =>
            images.every((img) => (img as HTMLImageElement).naturalWidth > 0),
          ),
      )
      .toBe(true)
    await guest.setViewportSize({ width: 390, height: 844 })
    await expect(art).toBeHidden()
    await expect(form).toBeVisible()
    await expect(form.locator('.logo')).toHaveCSS('background-color', 'rgb(18, 70, 171)')
    sql("UPDATE app_site_settings SET logo_id=NULL WHERE tenant_id='A'")
    expect(await anonymous(query)).toEqual({
      data: { loginProjects: [{ ...published.data.loginProjects[0], projectLogo: null }] },
    })
    sql('UPDATE app_site_settings SET logo_id=' + logo + " WHERE tenant_id='A'")
    for (const mode of ['auto', 'light']) {
      if (mode === 'auto') await p.getByLabel('浅色页面背景').fill('#fafafa')
      await appearance.selectOption(mode)
      await button(p, '保存').click()
      await expect.poll(() => sql('SELECT default_appearance' + scope)).toBe(mode)
      await guest.emulateMedia({ colorScheme: 'dark' })
      await guest.reload()
      await expect(guest.locator('.login-page')).toHaveAttribute('data-appearance', mode)
      await expect(form).toHaveCSS('background-color', mode === 'auto' ? 'rgb(32, 39, 57)' : 'rgb(255, 255, 255)')
      expect(colors()).toEqual({ ...initial, light_background: '#fafafa' })
      await expect(screen).toHaveCSS('background-color', mode === 'auto' ? 'rgb(20, 34, 51)' : 'rgb(250, 250, 250)')
      await guest.emulateMedia({ colorScheme: 'light' })
      await expect(screen).toHaveCSS('background-color', 'rgb(250, 250, 250)')
      await expect(submit).toHaveCSS('background-color', 'rgb(18, 84, 153)')
      await expect(form).toHaveCSS('background-color', 'rgb(255, 255, 255)')
    }
    await p.getByLabel('登录页展示').selectOption('private')
    const saved = p.waitForResponse(
      (r) =>
        (r.request().postData()?.includes('siteSettings(') &&
          r.request().postData()?.includes('mutation')) ||
        false,
    )
    await button(p, '保存').click()
    expect((await (await saved).json()).errors).toBeUndefined()
    expect(await anonymous(query)).toEqual({ data: { loginProjects: [] } })
    await guest.reload()
    await expect(form.getByRole('heading')).toHaveText('内容工作台')
    await expect(form).not.toContainText('春季特刊')
    await expect(form.locator('.logo img')).toHaveCount(0)
    await expect(art).toHaveCount(0)
    await expect(iconLink).toHaveCount(0)
  } finally {
    await guest.close()
    sql(
      "UPDATE app_site_settings SET login_visibility='private',default_appearance='auto',theme_overrides=NULL,tagline=NULL,public_note=NULL,project_color=NULL,logo_id=NULL,foreground_id=NULL,background_id=NULL,favicon_id=NULL",
    )
    for (const [token, id] of assets)
      expect(
        (await graphql(p, token, `mutation{assets(id:${id},delete:true){id}}`)).data.assets,
      ).toEqual([{ id }])
  }
})
test('卡片保存关联封面、标题、适配与宽度，拒绝不可用字段', async ({ page: p }) => {
  const filter = " WHERE tenant_id='A' AND collection='products' AND name='商品图册'"
  const run = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  await login(p)
  const id = await addAsset(
    p,
    env.CMS_EDITOR_TOKEN!,
    '图册图片',
    await p.locator('.brand').screenshot(),
  )
  await run(`mutation{assets(id:${id},update:{description:"<b>青瓷</b>"}){id}}`)
  const products = await run(
    `mutation{products(insert:[{name:"图册茶杯",price:89,asset:{connect:${id}}},{name:"图册无图",price:12}]){id}}`,
  )
  expect(products.data.products).toHaveLength(2)
  try {
    const caption = sql(
      `SELECT a.description FROM app_products p JOIN app_assets a ON a.id=p.asset_id AND a.tenant_id=p.tenant_id WHERE p.tenant_id='A' AND a.id=${id}`,
    )
    expect(caption).toBe('<b>青瓷</b>')
    const preview = sql(`select preview from app_assets where id=${id} and tenant_id='A'`)
    expect(preview).toMatch(/^data:image\//)
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await p.getByPlaceholder('搜索 商品').fill('图册')
    await expect(p.locator('tbody tr')).toHaveCount(2)
    await button(p, '卡片').click()
    const card = p.locator('article.card').filter({ hasText: '图册茶杯' })
    const img = card.locator('img.preview')
    await expect(img).toHaveAttribute('src', preview)
    await button(p, '字段').click()
    const width = p.getByRole('slider', { name: '卡片宽度' })
    await width.press('End')
    await width.press('ArrowLeft')
    await expect(width).toHaveValue('599')
    const subtitle = p.getByLabel('卡片副标题', { exact: true })
    for (const text of ['{{asset.fileData}}', '{{privateField}}', '{{name']) {
      await subtitle.fill(text)
      await expect(button(p, '完成')).toBeDisabled()
      await expect(p.getByText('模板无效，请从列表插入可用字段。')).toBeVisible()
    }
    await p.getByLabel('卡片标题', { exact: true }).fill('{{name}} · ')
    await p.getByLabel('插入标题字段').selectOption('asset.description')
    await subtitle.fill('¥{{ price }} / {{price}}')
    await p.getByRole('checkbox', { name: '价格', exact: true }).uncheck()
    await p.getByLabel('图片适配').selectOption('cover')
    const icon = await button(p, '商品').locator('svg').innerHTML()
    await button(p, '商品').click()
    await button(p, '完成').click()
    const verify = async () => {
      await expect(card.locator('h2')).toHaveText('图册茶杯 · ' + caption)
      await expect(card.locator('h2 b')).toHaveCount(0)
      await expect(p.locator('article.card h2').filter({ hasText: '图册无图' })).toHaveText(
        '图册无图 · —',
      )
      await expect(card.locator('small')).toHaveText('¥89 / 89')
      await expect(img).toHaveAttribute('src', preview)
      await expect(img).toHaveCSS('object-fit', 'cover')
      await expect(p.locator('.cards').filter({ has: card })).toHaveCSS('--card-width', '599px')
      const fallback = p.locator('article.card').filter({ hasText: '图册无图' }).locator('svg')
      await expect(fallback).toBeVisible()
      await expect(fallback).toHaveJSProperty('innerHTML', icon)
    }
    await verify()
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('商品图册')
    await p.getByLabel('设为该范围的默认视图').check()
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    const saved = JSON.parse(sql('SELECT settings FROM app_bookmarks' + filter))
    expect(saved.card).toEqual({
      width: 599,
      title: '{{name}} · {{asset.description}}',
      subtitle: '¥{{ price }} / {{price}}',
      image: 'assetId',
      fit: 'cover',
      icon: 'i-lucide-package',
    })
    await p.reload()
    await verify()
    await button(p, '字段').click()
    await p.getByLabel('卡片图片').selectOption('')
    await button(p, '完成').click()
    await expect(img).toHaveCount(0)
    await expect(card.locator('h2')).toHaveText('图册茶杯 · ' + caption)
    for (const invalid of [
      { image: 'fileData' },
      { title: '{{asset.fileData}}' },
      { width: 601 },
    ]) {
      const bad = { ...saved, card: { ...saved.card, ...invalid } }
      sql(
        "UPDATE app_bookmarks SET settings='" +
          JSON.stringify(bad).replaceAll("'", "''") +
          "'" +
          filter,
      )
      await openViews(p)
      await button(p, '商品图册').click()
      await expect(p.getByText('视图与当前字段不匹配。')).toBeVisible()
      await expect(img).toHaveCount(0)
      await button(p, '关闭').last().click()
    }
  } finally {
    sql('DELETE FROM app_bookmarks' + filter)
    for (const row of products.data.products)
      await run(`mutation{products(id:${row.id},delete:true){id}}`)
    await run(`mutation{assets(id:${id},delete:true){id}}`)
  }
})
test('列宽拖动、键盘调整、换列、保存和重置', async ({ page: p }) => {
  const filter = " WHERE tenant_id='A' AND collection='articles' AND name='自定义列宽'"
  try {
    await login(p)
    await p.getByRole('link', { name: '文章', exact: true }).click()
    const handles = p.getByRole('separator', { name: /^列宽 / })
    const handle = handles.first()
    await expect(handle).toBeVisible()
    const name = (await handle.getAttribute('aria-description'))!
    const box = (await handle.boundingBox())!
    const header = p.locator('thead th').filter({ has: p.getByRole('button', { name, exact: true }) })
    const initial = await header.evaluate((el) => el.offsetWidth)
    const drag = async (delta: number) => {
      await p.mouse.move(box.x + 4, box.y + 10)
      await p.mouse.down()
      await p.mouse.move(box.x + 4 + delta, box.y + 10, { steps: 5 })
      await expect(header).toHaveJSProperty('offsetWidth', initial)
      await p.mouse.up()
    }
    await drag(350 - initial)
    await expect(header).toHaveJSProperty('offsetWidth', 350)
    await handle.press('ArrowRight')
    await expect(header).toHaveJSProperty('offsetWidth', 360)
    await header.click({ button: 'right' })
    await p.getByText('右对齐', { exact: true }).click()
    await expect(header).toHaveCSS('text-align', 'right')
    await header.dragTo(handles.nth(1).locator('..'))
    await expect(handles.nth(1)).toHaveAttribute('aria-description', name)
    await expect(header).toHaveJSProperty('offsetWidth', 360)
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('自定义列宽')
    await p.getByLabel('设为该范围的默认视图').check()
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    const saved = JSON.parse(sql('SELECT settings FROM app_bookmarks' + filter))
    expect(saved.align).toEqual({ [saved.visible[1]]: 'right' })
    expect(saved.widths).toEqual({ [saved.visible[1]]: 360 })
    await p.reload()
    await expect(header).toHaveJSProperty('offsetWidth', 360)
    const index = await header.evaluate((el) => (el as HTMLTableCellElement).cellIndex)
    await expect(p.locator('tbody tr').first().locator('td').nth(index)).toHaveJSProperty('offsetWidth', 360)
    await expect(p.locator('tbody tr').first().locator('td').nth(index)).toHaveCSS('text-align', 'right')
    await handles.nth(1).press('Delete')
    await expect(header).toHaveJSProperty('offsetWidth', initial)
    for (const invalid of [
      { widths: { unknown: 250 } },
      { widths: { [saved.visible[1]]: 801 } },
      { widths: { [saved.visible[1]]: '350' } },
      { widths: [] },
      { align: { [saved.visible[1]]: 'invalid' } },
    ]) {
      const settings = JSON.stringify({ ...saved, ...invalid }).replaceAll("'", "''")
      sql("UPDATE app_bookmarks SET settings='" + settings + "'" + filter)
      await openViews(p)
      await button(p, '自定义列宽').click()
      await expect(p.getByText('视图与当前字段不匹配。')).toBeVisible()
      await expect(p.locator('thead th').nth(index)).toHaveJSProperty('offsetWidth', initial)
      await expect(handles).toHaveCount(0)
      await button(p, '关闭').last().click()
    }
    const count = await handles.count()
    await handles.first().locator('..').click({ button: 'right' })
    await p.getByText('隐藏字段', { exact: true }).click()
    await expect(handles).toHaveCount(count - 1)
    await expect(handles.first()).toHaveAttribute('aria-description', name)
  } finally {
    sql('DELETE FROM app_bookmarks' + filter)
  }
})
test('表格预设恢复列顺序、行高和每页条数，拒绝越界配置', async ({ page: p }) => {
  const filter = " WHERE tenant_id='A' AND collection='articles' AND name='表格预设'"
  const headers = p.locator('thead th button')
  const size = p.getByLabel('每页条数')
  try {
    await login(p)
    await p.getByRole('link', { name: '文章', exact: true }).click()
    await size.selectOption('50')
    const initial = await headers.allTextContents()
    expect(initial.length).toBeGreaterThan(1)
    await button(p, '字段').click()
    await p.getByLabel('表格行高').selectOption('72')
    await p.getByRole('button', { name: /^后移 / }).first().click()
    await button(p, '完成').click()
    const reordered = [initial[1], initial[0], ...initial.slice(2)]
    await expect(headers).toHaveText(reordered)
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('表格预设')
    await p.getByLabel('设为该范围的默认视图').check()
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    const saved = JSON.parse(sql('SELECT settings FROM app_bookmarks' + filter))
    expect(saved).toMatchObject({ size: 50, rowHeight: 72, layout: 'list' })
    await p.evaluate(() => sessionStorage.removeItem('cms:articles:columns'))
    await p.reload()
    await expect(headers).toHaveText(reordered)
    await expect(size).toHaveValue('50')
    await expect(p.locator('tbody td').first()).toHaveCSS('height', '72px')
    await size.selectOption('10')
    for (const bad of [{ size: 99999 }, { rowHeight: -1 }, { visible: [saved.visible[0], saved.visible[0]] }]) {
      const settings = JSON.stringify({ ...saved, ...bad }).replaceAll("'", "''")
      sql("UPDATE app_bookmarks SET settings='" + settings + "'" + filter)
      await openViews(p)
      await button(p, '表格预设').click()
      await expect(p.getByText('视图与当前字段不匹配。')).toBeVisible()
      await expect(size).toHaveValue('10')
      await expect(headers).toHaveText(reordered)
      await button(p, '关闭').last().click()
    }
  } finally {
    sql('DELETE FROM app_bookmarks' + filter)
  }
})
test('默认视图按个人、角色、团队生效，越权拒绝与删除回退', async ({ page: p, browser }) => {
  const save = async (page: Page, name: string, layout: string, scope: string) => {
    await button(page, layout).click()
    await openViews(page)
    if (scope !== 'private') await page.getByLabel('共享范围').selectOption(scope)
    await page.getByPlaceholder('视图名称').fill(name)
    await page.getByLabel('设为该范围的默认视图').check()
    await button(page, '保存当前视图').click()
    await expect(page.getByPlaceholder('视图名称')).toHaveCount(0)
  }
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '文章', exact: true }).click()
    await save(p, '团队卡片', '卡片', 'team')
    await save(p, '读者看板', '看板', 'reader')
    const query = '{cms{name defaultView}}'
    const layout = async (token: string) => {
      const rows = (await graphql(p, token, query)).data.cms
      return JSON.parse(rows.find((r: { name: string }) => r.name === 'articles').defaultView)
        ?.layout
    }
    expect(await layout(env.CMS_EDITOR_TOKEN!)).toBe('cards')
    expect(await layout(env.CMS_OTHER_TOKEN!)).toBeUndefined()
    expect(
      (
        await graphql(
          p,
          env.CMS_EDITOR_TOKEN!,
          'mutation{saveBookmarks(collection:"articles",items:[{isDefault:true,name:"越权",audience:"team",settings:"{}"}])}',
        )
      ).errors,
    ).toBeTruthy()
    const reader = await browser.newPage()
    try {
      await login(reader, env.CMS_READER_TOKEN)
      await expect(reader.locator('.lane')).toHaveCount(3)
      await save(reader, '我的列表', '列表', 'private')
      await reader.reload()
      await expect(reader.locator('tbody')).toBeVisible()
      await openViews(reader)
      await button(reader, '删除视图 我的列表').click()
      await expect(button(reader, '我的列表')).toHaveCount(0)
      await reader.reload()
      await expect(reader.locator('.lane')).toHaveCount(3)
      await openViews(p)
      await button(p, '删除视图 读者看板').click()
      await expect(button(p, '读者看板')).toHaveCount(0)
      await reader.reload()
      await expect(button(reader, '卡片')).toHaveClass(/active/)
      await button(p, '删除视图 团队卡片').click()
      await expect(button(p, '团队卡片')).toHaveCount(0)
      expect(sql('select count(*) from app_bookmarks where default_scope is not null')).toBe('0')
    } finally {
      await reader.close()
    }
  } finally {
    // Keep a failed layout test from changing the initial layout of later tests.
    sql(
      "delete from app_bookmarks where tenant_id='A' and collection='articles' and name in ('团队卡片','读者看板','我的列表')",
    )
  }
})
test('受限分享只读一条、密码次数、到期和撤销时清空访客页面', async ({ page: p, browser }) => {
  const publisher = env.CMS_PUBLISHER_TOKEN!
  const created = await graphql(
    p,
    publisher,
    'mutation{articles(insert:{title:"分享验证用草稿",body:"受限正文"}){id}}',
  )
  const item = created.data.articles[0].id
  await login(p, publisher)
  await p.getByRole('link', { name: '文章', exact: true }).click()
  await p.getByText('分享验证用草稿', { exact: true }).click()
  await button(p, '分享链接').click()
  await p.getByLabel('分享名称', { exact: true }).fill('审稿链接')
  const password = crypto.randomUUID()
  await p.getByLabel('分享密码', { exact: true }).fill(password)
  await p.getByLabel(/次数上限/).fill('2')
  await button(p, '创建链接').click()
  const url = await p.getByLabel('分享地址').inputValue()
  const id = url.split('/').pop()!
  const guest = await browser.newPage()
  const access = async (pass: string) => {
    const response = await guest.request.post('/graphql', {
      data: {
        query: 'mutation Open($id:ID!,$password:String!){accessShare(id:$id,password:$password)}',
        variables: { id, password: pass },
      },
    })
    return response.json()
  }
  try {
    await guest.goto(url)
    await expect(guest.getByText('审稿链接')).toBeVisible()
    await guest.getByPlaceholder('分享密码').fill('wrong')
    await button(guest, '查看内容').click()
    await expect(guest.getByRole('alert')).toContainText('无法打开')
    expect(sql('select sum(uses) from app_shares')).toBe('0')
    await guest.getByPlaceholder('分享密码').fill(password)
    await button(guest, '查看内容').click()
    await expect(guest.getByText('受限正文')).toBeVisible()
    expect(await guest.evaluate(() => !sessionStorage.cmsToken)).toBe(true)
    const attempts = await Promise.all([access(password), access(password)])
    expect(attempts.filter((v) => v.data?.accessShare).length).toBe(1)
    const token = attempts.find((v) => v.data?.accessShare).data.accessShare
    const run = (q: string) => graphql(guest, token, q)
    expect(
      (await run('{articles{id}}')).data.articles.map((v: { id: string }) => String(v.id)),
    ).toEqual([String(item)])
    expect((await run('{articles(id:1){id}}')).data.articles).toEqual([])
    for (const q of [
      '{products{id}}',
      '{articles{countRows}}',
      '{accounts{id}}',
      'mutation{articles(id:' + item + ',update:{title:"越权"}){id}}',
      '{articles{category{name}}}',
    ]) {
      expect((await run(q)).errors?.length).toBeGreaterThan(0)
    }
    expect(sql('select sum(uses) from app_shares')).toBe('2')
    await button(p, '撤销链接').click()
    await button(p, '确认撤销').click()
    await expect(guest.getByRole('alert')).toContainText('链接不可用')
    await expect(guest.getByText('受限正文')).toHaveCount(0)
    expect((await run('{articles{id}}')).errors[0].message).toBe('session expired')
    expect(sql('select count(*) from app_share_sessions')).toBe('0')
  } finally {
    await guest.close()
  }
  const save = (item: string, ends: number) =>
    'mutation{saveShare(collection:"articles",item:' +
    item +
    ',name:"时限",starts:0,ends:' +
    ends +
    ',limit:0)}'
  expect((await graphql(p, env.CMS_EDITOR_TOKEN!, save(item, 0))).errors).toBeTruthy()
  expect((await graphql(p, publisher, save('13', 0))).errors).toBeTruthy()
  const expired = (await graphql(p, publisher, save(item, 1))).data.saveShare
  expect(
    (await graphql(p, publisher, '{shareInfo(id:"' + expired + '"){name}}')).data.shareInfo,
  ).toBeNull()
  await graphql(p, publisher, 'mutation{articles(id:' + item + ',delete:true){id}}')
  expect(sql('select count(*) from app_shares')).toBe('0')
})
test('商品与图片分享不串用，编辑权限或停用创建人立即撤销', async ({ page: p }) => {
  await login(p, env.CMS_PUBLISHER_TOKEN)
  const run = (query: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, query)
  const buffer = await p.locator('.brand').screenshot()
  const image = 'data:image/png;base64,' + buffer.toString('base64')
  const asset = await addAsset(p, env.CMS_PUBLISHER_TOKEN!, '分享图片', buffer)
  const set = (status: string) =>
    graphql(
      p,
      env.CMS_ADMIN_TOKEN!,
      'mutation{accounts(id:"publisher",update:{status:"' + status + '"}){id}}',
    )
  const save = (target: string, item: string, id?: string) =>
    run(
      'mutation{saveShare(' +
        (id ? 'id:"' + id + '",' : '') +
        'collection:"' +
        target +
        '",item:' +
        item +
        ',name:"公开访问",starts:0,ends:0,limit:0)}',
    )
  const read = async (id: string) =>
    (await run('mutation{accessShare(id:"' + id + '")}')).data.accessShare
  const product = (await save('products', '1')).data.saveShare
  const media = (await save('assets', asset)).data.saveShare
  const first = await read(product)
  const second = await read(media)
  expect((await graphql(p, first, '{products{id}}')).data.products).toHaveLength(1)
  expect((await graphql(p, first, '{assets{id}}')).errors).toBeTruthy()
  expect((await graphql(p, second, '{assets{fileData}}')).data.assets[0].fileData === image).toBe(
    true,
  )
  expect((await save('products', '1', product)).errors).toBeFalsy()
  expect((await graphql(p, first, '{products{id}}')).errors[0].message).toBe('session expired')
  try {
    await set('suspended')
    await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  } finally {
    await set('active')
  }
  expect((await graphql(p, second, '{assets{id}}')).errors[0].message).toBe('session expired')
  expect(sql("select count(*) from app_shares where owner_id='publisher'")).toBe('0')
})
test('多级文件夹路径、换上级、防环、旧值和跨租户限制', async ({ page: p }) => {
  const add = async (name: string, parent?: string) => {
    const query =
      'mutation{folders(insert:{name:"' +
      name +
      '"' +
      (parent ? ',parentId:' + parent : '') +
      '}){id}}'
    return (await graphql(p, env.CMS_EDITOR_TOKEN!, query)).data.folders[0].id
  }
  const top = await add('摄影项目')
  const child = await add('冬季', top)
  const other = await add('已归档')
  const foreign = (
    await graphql(p, env.CMS_OTHER_TOKEN!, 'mutation{folders(insert:{name:"其他工作区"}){id}}')
  ).data.folders[0].id
  await login(p)
  await p.getByRole('link', { name: '文件夹' }).click()
  await p.getByText('冬季', { exact: true }).click()
  await p.getByRole('link', { name: '新建下级文件夹' }).click()
  await p.getByLabel('文件夹名称').fill('底片')
  await button(p, '保存').click()
  await p.getByText('底片', { exact: true }).click()
  const path = p.getByLabel('文件夹路径')
  await expect(path).toContainText('摄影项目冬季底片')
  await path.getByText('摄影项目').click()
  await p.getByRole('combobox', { name: '上级文件夹' }).selectOption({ label: '底片' })
  await button(p, '移动文件夹').click()
  await expect(p.getByRole('alert')).toContainText('移动失败')
  expect(sql('select count(*) from app_folders where id=' + top + ' and parent_id is null')).toBe(
    '1',
  )
  await p.getByRole('combobox', { name: '上级文件夹' }).selectOption({ label: '已归档' })
  await button(p, '移动文件夹').click()
  await expect(path).toContainText('已归档摄影项目')
  const denied = async (doc: string) =>
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, doc)).errors?.length).toBeGreaterThan(0)
  const items = `[{id:${top},previous:${other}}]`
  await denied(`mutation{moveFolders(items:${items},parent:${child})}`)
  await denied(`mutation{moveFolders(items:${items},parent:${foreign})}`)
  await denied(`mutation{moveFolders(items:[{id:${top},previous:null}])}`)
  await denied('mutation{folders(id:' + top + ',update:{parentId:' + child + '}){id}}')
  expect(sql('select parent_id from app_folders where id=' + top)).toBe(String(other))
})

test('文件夹批量改名并移动，目标成环时名称与原位置一起回滚', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const run = async (doc: string) => {
    const result = await graphql(p, token, `mutation{${doc}}`)
    expect(result.errors).toBeFalsy()
    return result.data
  }
  const names = ['同批目录甲', '同批目录乙', '同批归档']
  const { folders } = await run(
    `folders(insert:[${names.map((name) => `{name:"${name}"}`)}]){id name}`,
  )
  const [a, b, dest] = names.map(
    (name) => folders.find((row: { name: string }) => row.name === name).id,
  )
  const leaf = (await run(`folders(insert:{name:"同批子目录",parentId:${a}}){id}`)).folders[0].id
  const count = (where: string) =>
    sql(`select count(*) from app_folders where tenant_id='A' AND (${where})`)
  try {
    await login(p)
    await p.getByRole('link', { name: '文件夹' }).click()
    await p.getByPlaceholder('搜索 文件夹').fill('同批')
    for (const name of names.slice(0, 2))
      await p.getByRole('checkbox', { name, exact: true }).check()
    await button(p, '批量编辑').click()
    const dialog = p.getByRole('dialog')
    await dialog.locator('select').first().selectOption('parentId')
    const parent = dialog.getByRole('combobox', { name: '上级文件夹' })
    const input = dialog.getByLabel('同时重命名为（可选）')
    await parent.selectOption({ label: '同批子目录' })
    await input.fill('已归档目录')
    await button(p, '保存').click()
    await expect(dialog.getByRole('alert')).toBeVisible()
    await expect(input).toHaveValue('已归档目录')
    expect(
      count(
        `parent_id is null AND ((id=${a} AND name='同批目录甲') OR (id=${b} AND name='同批目录乙'))`,
      ),
    ).toBe('2')
    await parent.selectOption({ label: '同批归档' })
    const sent = p.waitForRequest(
      (req) => req.method() === 'POST' && req.postDataJSON().query?.includes('mutation Move('),
    )
    await button(p, '保存').click()
    await expect(dialog).toHaveCount(0)
    const doc = (await sent).postDataJSON()
    expect(doc.query).toContain('moveFolders(')
    expect(doc.variables.patch).toEqual({ name: '已归档目录' })
    expect(doc.variables.expectedCount).toBe(2)
    expect(count(`id in (${a},${b}) AND parent_id=${dest} AND name='已归档目录'`)).toBe('2')
    expect(count(`id=${leaf} AND parent_id=${a} AND name='同批子目录'`)).toBe('1')
  } finally {
    await run(`removeFolders(where:{id:{in:[${a},${b},${dest},${leaf}]}},expectedCount:4)`)
  }
})
test('文件夹 CSV 批量新增按父子依赖排序，错误目标整批拒绝', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const foreign = (
    await graphql(p, env.CMS_OTHER_TOKEN!, 'mutation{folders(insert:{name:"导入外部"}){id}}')
  ).data.folders[0].id
  const count = (condition: string) =>
    sql(
      `SELECT count(*) FROM app_folders WHERE tenant_id='A' AND id IN (-815,-816) AND (${condition})`,
    )
  const upload = async (parent: string) => {
    const pending = p.waitForResponse(
      (res) =>
        res.request().method() === 'POST' &&
        !!res.request().postDataJSON().query?.includes('mutation Change'),
    )
    await p.locator('input[accept=".csv"]').setInputFiles({
      name: 'folders.csv',
      mimeType: 'text/csv',
      buffer: Buffer.from(`id,name,parentId\n-816,导入子目录,${parent}\n-815,导入父目录,`),
    })
    const response = await pending
    expect(response.request().postDataJSON().variables.data).toHaveLength(2)
    return response.json()
  }
  try {
    await login(p)
    await p.getByRole('link', { name: '文件夹' }).click()
    const bad = await upload(foreign)
    expect(bad.errors?.[0].message).toBe('relation target unavailable')
    expect(count('1=1')).toBe('0')
    const ok = await upload('-815')
    expect(ok.errors).toBeFalsy()
    expect(ok.data.rows).toEqual([{ id: '-816' }, { id: '-815' }])
    expect(
      count(
        "(id=-815 AND parent_id IS NULL AND name='导入父目录') OR (id=-816 AND parent_id=-815 AND name='导入子目录')",
      ),
    ).toBe('2')
    await expect(p.getByText('导入父目录', { exact: true }).first()).toBeVisible()
  } finally {
    for (const [who, where] of [
      [token, 'id:{in:[-815,-816]}'],
      [env.CMS_OTHER_TOKEN!, `id:{eq:${foreign}}`],
    ] as const) {
      const res = await graphql(p, who, `mutation{removeFolders(where:{${where}})}`)
      expect(res.errors).toBeFalsy()
    }
  }
})
test('文件夹逐项改名核对原上级、保留草稿且只写变化项', async ({ page: p }) => {
  const run = async (doc: string) => {
    const result = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{${doc}}`)
    expect(result.errors).toBeFalsy()
    return result.data
  }
  const names = ['逐项目录甲', '逐项目录乙', '逐项目录丙']
  const result = await run(`folders(insert:[${names.map((name) => `{name:"${name}"}`)}]){id name}`)
  const ids = names.map(
    (name) => result.folders.find((row: { name: string }) => row.name === name).id,
  )
  const current = () =>
    ids.map((id) => sql(`SELECT name FROM app_folders WHERE tenant_id='A' AND id=${id}`))
  const dialog = p.getByRole('dialog')
  const field = (i: number) => dialog.getByLabel(names[i] + ' · #' + ids[i], { exact: true })
  const save = dialog.getByRole('button', { name: '保存', exact: true })
  const edit = async () => {
    await p.getByPlaceholder('搜索 文件夹').fill('逐项目录')
    for (const name of names) await p.getByRole('checkbox', { name, exact: true }).check()
    await button(p, '逐项改名').click()
    await expect(save).toBeDisabled()
    await field(0).fill('   ')
    await expect(save).toBeDisabled()
    await field(0).fill('逐项目录档案')
    await field(1).fill('逐项目录周报')
  }
  try {
    await login(p)
    await p.getByRole('link', { name: '文件夹' }).click()
    await edit()
    await run(`moveFolders(items:[{id:${ids[1]}}],parent:${ids[2]})`)
    await save.click()
    await expect(dialog.getByRole('alert')).toContainText('记录已变更或不可用')
    await expect(field(0)).toHaveValue('逐项目录档案')
    await expect(field(1)).toHaveValue('逐项目录周报')
    expect(current()).toEqual(names)
    await dialog.getByRole('button', { name: '取消', exact: true }).click()
    await p.reload()
    await edit()
    const sent = p.waitForRequest(
      (req) => req.method() === 'POST' && !!req.postDataJSON()?.variables?.changes,
    )
    await save.click()
    await expect(dialog).toHaveCount(0)
    const changes = (await sent).postDataJSON().variables.changes
    expect(changes).toHaveLength(2)
    for (const [index, name] of ['逐项目录档案', '逐项目录周报'].entries()) {
      expect(changes).toContainEqual({
        id: ids[index],
        patch: { name },
        expected: {
          name: { eq: names[index] },
          parentId: index ? { eq: ids[2] } : { isNull: true },
        },
      })
    }
    expect(current()).toEqual(['逐项目录档案', '逐项目录周报', names[2]])
    expect(sql(`SELECT parent_id FROM app_folders WHERE id=${ids[1]}`)).toBe(String(ids[2]))
  } finally {
    await run(`removeFolders(where:{id:{in:[${ids}]}},expectedCount:3)`)
  }
})
test('文件夹跨页重命名校验数量并隔离租户', async ({ page: p }) => {
  const editor = env.CMS_EDITOR_TOKEN!
  const other = env.CMS_OTHER_TOKEN!
  const prefix = '条件改名样例'
  const add = async (n: number, token = editor) => {
    const input = Array.from({ length: n }, (_, i) => `{name:"${prefix}${i}"}`)
    const result = await graphql(p, token, `mutation{folders(insert:[${input}]){id}}`)
    expect(result.errors).toBeFalsy()
    expect(result.data.folders).toHaveLength(n)
    return result.data.folders[0].id
  }
  const where = `where:{name:{startsWith:"${prefix}"}}`
  const count = (tenant: string, condition: string) =>
    sql(
      `SELECT count(*) FROM app_folders WHERE tenant_id='${tenant}' AND name LIKE '${prefix}%' AND ${condition}`,
    )
  try {
    const dest = await graphql(p, editor, 'mutation{folders(insert:{name:"组合移动归属"}){id}}')
    expect(dest.errors).toBeFalsy()
    const parent = dest.data.folders[0].id
    await add(200)
    await add(1, other)
    const denied = await graphql(
      p,
      env.CMS_READER_TOKEN!,
      `mutation{folders(${where},update:{name:"越权"},expectedCount:200,returnRows:false){id}}`,
    )
    expect(denied.errors?.[0].message).toBe('access denied')
    await login(p)
    await p.getByRole('link', { name: '文件夹' }).click()
    await p.getByPlaceholder('搜索 文件夹').fill(prefix)
    const dialog = p.getByRole('dialog')
    const name = dialog.getByLabel('文件夹名称')
    const save = dialog.getByRole('button', { name: '保存', exact: true })
    await button(p, '重命名筛选结果').click()
    await expect(dialog).toContainText('全部匹配的文件夹 (200)')
    await name.fill('   ')
    await expect(save).toBeDisabled()
    const final = prefix + '归档'
    await name.fill(final)
    await add(1)
    await save.click()
    await expect(dialog.getByRole('alert')).toContainText('记录已变更或不可用')
    await expect(name).toHaveValue(final)
    expect(count('A', `name<>'${final}'`)).toBe('201')
    await dialog.getByRole('button', { name: '取消', exact: true }).click()
    await expect(p.getByText('全部筛选结果 (201)', { exact: true })).toBeVisible()
    await button(p, '重命名筛选结果').click()
    await expect(dialog).toContainText('全部匹配的文件夹 (201)')
    await name.fill(final)
    const pending = p.waitForRequest(
      (req) =>
        req.method() === 'POST' && req.postDataJSON().query?.includes('mutation UpdateMatches'),
    )
    await save.click()
    await expect(dialog).toHaveCount(0)
    const sent = (await pending).postDataJSON()
    expect(sent.variables.expectedCount).toBe(201)
    expect(sent.variables.patch).toEqual({ name: final })
    expect(sent.query).toContain('returnRows:false')
    expect(count('A', `name='${final}' AND parent_id IS NULL`)).toBe('201')
    expect(count('B', `name='${prefix}0'`)).toBe('1')
    await p.getByPlaceholder('搜索 文件夹').fill(final)
    await expect(p.getByText('全部筛选结果 (201)', { exact: true })).toBeVisible()
    await button(p, '移动筛选结果').click()
    await dialog.getByRole('combobox', { name: '上级文件夹' }).selectOption({ label: '组合移动归属' })
    await dialog.getByLabel('同时重命名为（可选）').fill(prefix + '完成')
    const moving = p.waitForRequest(
      (req) => req.method() === 'POST' && req.postDataJSON().query?.includes('mutation Move('),
    )
    await save.click()
    await expect(dialog).toHaveCount(0)
    const move = (await moving).postDataJSON()
    expect(move.variables.expectedCount).toBe(201)
    expect(move.variables.patch).toEqual({ name: prefix + '完成' })
    expect(move.query).toContain('moveFolders(')
    expect(move.query).not.toContain('folders(')
    expect(count('A', `name='${prefix}完成' AND parent_id=${parent}`)).toBe('201')
    expect(count('B', `name='${prefix}0' AND parent_id IS NULL`)).toBe('1')
  } finally {
    for (const [tenant, token] of [['A', editor], ['B', other]] as const) {
      const n = count(tenant, '1=1')
      if (n !== '0') {
        const res = await graphql(p, token, `mutation{removeFolders(${where},expectedCount:${n})}`)
        expect(res.errors).toBeFalsy()
      }
      expect(count(tenant, '1=1')).toBe('0')
    }
    const clean = await graphql(
      p,
      editor,
      'mutation{removeFolders(where:{name:{eq:"组合移动归属"}},expectedCount:1)}',
    )
    expect(clean.errors).toBeFalsy()
  }
})
test('文件夹筛选结果跨页移动与删除，数量冲突和撤权不写入', async ({ page: p }) => {
  const run = async (doc: string, token = env.CMS_EDITOR_TOKEN!) =>
    graphql(p, token, 'mutation{' + doc + '}')
  const create = async (
    name: string,
    parent: string | null = null,
    token = env.CMS_EDITOR_TOKEN!,
  ) =>
    (await run(`folders(insert:{name:"${name}",parentId:${parent}}){id}`, token)).data.folders[0].id
  const parent = await create('保留归档位置')
  const foreign = await create('跨页目录外部', null, env.CMS_OTHER_TOKEN!)
  const data = Array.from({ length: 12 }, (_, i) => `{name:"跨页目录${i}"}`).join(',')
  const rows = (await run(`folders(insert:[${data}]){id}`)).data.folders
  expect(rows).toHaveLength(12)
  const ids = rows.map((r: { id: string }) => r.id).join(',')
  const check = (cond: string) =>
    sql(`select count(*) from app_folders where tenant_id='A' and id in (${ids}) and ${cond}`)
  const select = 'where:{id:{in:[' + ids + ']}}'
  for (const [doc, token] of [
    [`removeFolders(${select},expectedCount:11)`, env.CMS_EDITOR_TOKEN!],
    [`moveFolders(${select},expectedCount:12,parent:${parent})`, env.CMS_READER_TOKEN!],
    [`removeFolders(${select},expectedCount:12)`, env.CMS_READER_TOKEN!],
    [`moveFolders(${select},expectedCount:12,parent:${foreign})`, env.CMS_EDITOR_TOKEN!],
    [
      `moveFolders(${select},expectedCount:12,parent:${parent}) removeFolders(${select},expectedCount:13)`,
      env.CMS_EDITOR_TOKEN!,
    ],
  ]) {
    expect((await run(doc, token)).errors?.length).toBeGreaterThan(0)
    expect(check('parent_id is null')).toBe('12')
  }
  await login(p)
  await p.getByRole('link', { name: '文件夹' }).click()
  await p.getByPlaceholder('搜索 文件夹').fill('跨页目录')
  await button(p, '移动筛选结果').click()
  const dialog = p.getByRole('dialog')
  await expect(dialog).toContainText('将移动全部筛选结果 (12)')
  await dialog.getByRole('combobox', { name: '上级文件夹' }).selectOption({ label: '保留归档位置' })
  await button(p, '保存').click()
  await expect(dialog).toHaveCount(0)
  expect(check('parent_id=' + parent)).toBe('12')
  const leaf = await create('保留子项', rows[11].id)
  await button(p, '删除筛选结果').click()
  await expect(dialog).toContainText('确认永久删除全部筛选结果？ (12)')
  await expect(dialog.getByLabel('将内容移到上级目录')).toBeChecked()
  await button(p, '确认删除').click()
  await expect(dialog).toHaveCount(0)
  expect(check('1=1')).toBe('0')
  expect(sql('select parent_id from app_folders where id=' + leaf)).toBe(String(parent))
  expect(
    sql('select count(*) from app_folders where id=' + foreign + ' and parent_id is null'),
  ).toBe('1')
})
test('批量移动不同上级的目录，旧位置和环路整批拒绝', async ({ page: p }) => {
  const run = (query: string, token = env.CMS_EDITOR_TOKEN!) => graphql(p, token, query)
  const create = async (name: string, parent: string | null = null) =>
    (await run(`mutation{folders(insert:{name:"${name}",parentId:${parent}}){id}}`)).data.folders[0]
      .id
  const dest = await create('批量归档')
  const first = await create('归档甲')
  const second = await create('归档乙', first)
  const leaf = await create('归档子项', second)
  const batch = `[{id:${first}},{id:${second},previous:${first}}]`
  const move = (items: string, parent: string | null = dest) =>
    `mutation{moveFolders(items:${items},parent:${parent})}`
  for (const doc of [
    move('[]'),
    move(`[{id:${first}},{id:${first}}]`),
    move(batch, leaf),
    move(`[{id:${first}},{id:${second}}]`),
    move(batch, second),
  ])
    expect((await run(doc)).errors?.length).toBeGreaterThan(0)
  expect((await run(move(batch), env.CMS_READER_TOKEN!)).errors?.length).toBeGreaterThan(0)
  const count = (where: string) => sql('select count(*) from app_folders where ' + where)
  expect(
    count(`(id=${first} and parent_id is null) or (id=${second} and parent_id=${first})`),
  ).toBe('2')
  await login(p)
  await p.getByRole('link', { name: '文件夹' }).click()
  for (const name of ['归档甲', '归档乙']) await p.getByRole('checkbox', { name }).check()
  await button(p, '批量编辑').click()
  await p.locator('form select').first().selectOption('parentId')
  await p.getByRole('combobox', { name: '上级文件夹' }).selectOption({ label: '批量归档' })
  await button(p, '保存').click()
  await expect(p.getByRole('dialog')).toHaveCount(0)
  expect(count(`id in (${first},${second}) and parent_id=${dest}`)).toBe('2')
  expect(count(`id=${leaf} and parent_id=${second}`)).toBe('1')
  expect((await run(move(batch, null))).errors?.length).toBeGreaterThan(0)
  expect(
    (await run(move(`[{id:${first},previous:${dest}},{id:${second},previous:${dest}}]`, null))).data
      .moveFolders,
  ).toBe(true)
  expect(count(`id in (${first},${second}) and parent_id is null`)).toBe('2')
})
test('批量删除重叠目录按最近保留上级安置内容，递归模式合并子树', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const run = async (query: string) => {
    const res = await graphql(p, token, query)
    expect(res.errors).toBeUndefined()
    return res.data
  }
  const add = async (name: string, parent: string | null = null) =>
    (await run(`mutation{folders(insert:{name:"多选${name}",parentId:${parent}}){id}}`)).folders[0]
      .id
  const keep = await add('留存')
  const a = await add('甲', keep)
  const b = await add('乙', a)
  const leaf = await add('末级', b)
  const other = await add('丙')
  const top = await add('顶级', other)
  const files = []
  for (const folder of [b, other]) {
    const id = await addAsset(p, token, '多选内容' + folder, Buffer.from('folder ' + folder))
    await run(`mutation{assets(id:${id},update:{folder:{connect:${folder}}}){id}}`)
    files.push(id)
  }
  const item = `{id:${a},name:"多选甲",previous:${keep}}`
  for (const bad of [item, `{id:${b},name:"多选乙",previous:null}`, `{id:${other},name:"旧名"}`]) {
    expect(
      (await graphql(p, token, `mutation{removeFolders(items:[${item},${bad}],recursive:true)}`))
        .errors,
    ).toBeTruthy()
  }
  const folders = [keep, a, b, leaf, other, top].join(',')
  const count = () => sql(`select count(*) from app_folders where id in (${folders})`)
  expect(count()).toBe('6')
  await login(p)
  await p.getByRole('link', { name: '文件夹' }).click()
  await p.getByPlaceholder(/搜索 文件夹/).fill('多选')
  const remove = async (names: string[], recursive = false) => {
    for (const name of names) await p.getByRole('checkbox', { name: '多选' + name }).check()
    await button(p, '删除').click()
    const dialog = p.getByRole('dialog')
    await expect(dialog).toContainText('(' + names.length + ')')
    await expect(dialog.getByLabel('将内容移到上级目录')).toBeChecked()
    if (recursive) await dialog.getByLabel('同时删除所有文件和下级目录').check()
    await button(p, '确认删除').click()
    await expect(dialog).toHaveCount(0)
  }
  await remove(['乙', '甲', '丙'])
  expect(count()).toBe('3')
  expect(
    sql(
      `select count(*) from app_folders where (id=${leaf} and parent_id=${keep}) or (id=${top} and parent_id is null)`,
    ),
  ).toBe('2')
  expect(
    sql(
      `select count(*) from app_assets where (id=${files[0]} and folder_id=${keep}) or (id=${files[1]} and folder_id is null)`,
    ),
  ).toBe('2')
  await run(`mutation{assets(id:${files[1]},update:{folder:{connect:${top}}}){id}}`)
  await remove(['留存', '末级', '顶级'], true)
  expect(count()).toBe('0')
  expect(sql(`select count(*) from app_assets where id in (${files.join(',')})`)).toBe('0')
})
test('商品封面限制租户，解除引用后才可删除', async ({ page: p }) => {
  await login(p)
  const run = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const buffer = await p.locator('.brand').screenshot()
  const id = await addAsset(p, env.CMS_EDITOR_TOKEN!, '茶杯特写', buffer)
  await run(`mutation{assets(id:${id},update:{description:"青瓷茶杯正面"}){id}}`)
  const foreign = await addAsset(p, env.CMS_OTHER_TOKEN!, '其他租户封面', buffer)
  const remove = () => run(`mutation{assets(id:${id},delete:true){id}}`)
  const product = (await run('mutation{products(insert:{name:"封面茶杯",price:88}){id}}')).data
    .products[0].id
  const cover = () => sql(`select asset_id from app_products where id=${product}`)
  await p.getByRole('link', { name: '商品' }).click()
  await p.getByText('封面茶杯', { exact: true }).click()
  const select = p.getByRole('combobox', { name: '商品封面' })
  await expect(select).not.toContainText('其他租户封面')
  await select.selectOption({ label: '茶杯特写' })
  await button(p, '保存').click()
  await expect(p.locator('tbody')).toContainText('茶杯特写')
  expect(cover()).toBe(String(id))
  const computed = await graphql(p, env.CMS_EDITOR_TOKEN!, {
    query: `query($p:Int!){products(id:${product}){
      coverDescription
      hidden:coverDescription(where:{price:{lt:1}})
      sale:discounted(percent:$p,where:{price:{gt:1}})
      excluded:discounted(percent:$p,where:{price:{lt:1}})
    }}`,
    variables: { p: 20 },
  })
  expect(computed.data.products).toEqual([
    {
      coverDescription: '青瓷茶杯正面',
      hidden: null,
      sale: 70,
      excluded: null,
    },
  ])
  await button(p, '字段').click()
  await p.getByLabel('封面描述').check()
  await button(p, '完成').click()
  await expect(p.locator('tbody')).toContainText('青瓷茶杯正面')
  expect(
    sql(
      `select a.description from app_products p join app_assets a on p.asset_id=a.id and a.tenant_id=p.tenant_id where p.id=${product}`,
    ),
  ).toBe('青瓷茶杯正面')
  await run(`mutation{assets(id:${id},update:{description:"青瓷茶杯细节"}){id}}`)
  await expect(p.locator('tbody')).toContainText('青瓷茶杯细节')
  expect(
    (await run(`mutation{products(id:${product},update:{coverDescription:"越权"}){id}}`)).errors,
  ).toBeTruthy()
  expect((await remove()).errors).toBeTruthy()
  expect(
    (
      await run(
        `mutation{products(changes:[{id:${product},patch:{asset:{connect:${foreign}}}}]){id}}`,
      )
    ).errors,
  ).toBeTruthy()
  expect(cover()).toBe(String(id))
  await p.getByRole('link', { name: '媒体库' }).click()
  await p.getByRole('heading', { name: '茶杯特写' }).click()
  await p.getByRole('button', { name: /查看引用.*商品封面/ }).click()
  await p.getByRole('link', { name: '封面茶杯' }).click()
  await expect(select).toHaveValue(String(id))
  await expect(p.locator('form')).toContainText('青瓷茶杯细节')
  await select.selectOption({ label: '—' })
  await button(p, '保存').click()
  await expect(p.locator('tbody')).not.toContainText('茶杯特写')
  await expect(p.locator('tbody')).not.toContainText('青瓷茶杯细节')
  expect((await remove()).data.assets).toHaveLength(1)
  expect(sql(`select count(*) from app_assets where id=${id}`)).toBe('0')
})

test('分片响应丢失后续传，原图字节一致且临时数据清理', async ({ page: p }) => {
  await login(p)
  const url = await p.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 320
    const ctx = canvas.getContext('2d')!
    const pixels = ctx.createImageData(320, 320)
    for (let i = 0; i < pixels.data.length; i += 65536)
      crypto.getRandomValues(pixels.data.subarray(i, i + 65536))
    ctx.putImageData(pixels, 0, 0)
    return canvas.toDataURL()
  })
  const buffer = Buffer.from(url.split(',')[1], 'base64')
  const offsets: number[] = []
  await p.route('**/graphql', async (route) => {
    const req = route.request()
    if (req.method() !== 'POST' || !req.postDataJSON().query.includes('mutation Chunk('))
      return route.continue()
    offsets.push(req.postDataJSON().variables.offset)
    if (offsets.length === 1) {
      const result = await route.fetch()
      expect((await result.json()).data.uploadChunk).toBe(chunkSize)
      return route.abort('connectionreset')
    }
    return route.continue()
  })
  await p.getByRole('link', { name: '媒体库' }).click()
  await button(p, '新增').click()
  await p.getByLabel('名称').fill('续传样张')
  await p
    .locator('input[data-asset]')
    .setInputFiles({ name: 'random.png', mimeType: 'image/png', buffer })
  await expect(p.locator('form img.preview')).toBeVisible()
  await button(p, '保存').click()
  await expect(p.getByText('上传中断，重新保存可续传。')).toBeVisible()
  expect(sql('select received from app_uploads')).toBe(String(chunkSize))
  expect(sql("select count(*) from app_assets where name='续传样张'")).toBe('0')
  await button(p, '保存').click()
  await expect(p.getByRole('heading', { name: '续传样张' })).toBeVisible()
  expect(offsets).toEqual(
    Array.from({ length: Math.ceil(buffer.length / chunkSize) }, (_, i) => i * chunkSize),
  )
  expect(sql("select file_data from app_assets where name='续传样张'") === storedFile(url)).toBe(
    true,
  )
  for (const table of ['uploads', 'parts'])
    expect(sql('select count(*) from app_' + table)).toBe('0')
})
test('分片偏移、账号隔离、提交回滚、摘要校验与取消', async ({ page: p }) => {
  await login(p)
  const token = env.CMS_EDITOR_TOKEN!
  const run = (query: Operation, t = token) => graphql(p, t, query)
  const buffer = await p.locator('.brand').screenshot()
  const hash = createHash('sha256').update(buffer).digest('hex')
  const chunk = uploadDoc(buffer)
  const status = `{uploadStatus(sha256:"${hash}"){offset chunkSize maxSize}}`
  const save = `assets(insert:{name:"事务图片",fileData:"${hash}"}){id}`
  const cancel = `mutation{cancelUpload(sha256:"${hash}")}`
  for (const query of [
    uploadDoc(buffer, 0, fileLimit + 1),
    uploadDoc(buffer, 1),
    uploadDoc(buffer, 0, buffer.length + 1),
    '{uploads{uploadKey}}',
    '{parts{payload}}',
  ])
    expect((await run(query)).errors).toBeTruthy()
  expect((await run(chunk, env.CMS_READER_TOKEN)).errors).toBeTruthy()
  const race = await Promise.all([run(chunk), run(chunk)])
  expect(race.filter((x) => x.data?.uploadChunk === buffer.length)).toHaveLength(1)
  expect(race.filter((x) => x.errors)).toHaveLength(1)
  for (const t of [env.CMS_OTHER_TOKEN!, env.CMS_ADMIN_TOKEN!]) {
    expect((await run(status, t)).data.uploadStatus.offset).toBe(0)
    expect((await run('mutation{' + save + '}', t)).errors).toBeTruthy()
    await run(cancel, t)
  }
  expect((await run(`mutation{${save} products(id:1,update:{stock:-1}){id}}`)).errors).toBeTruthy()
  expect(sql("select count(*) from app_assets where name='事务图片'")).toBe('0')
  expect((await run(status)).data.uploadStatus).toEqual({
    offset: buffer.length,
    chunkSize,
    maxSize: fileLimit,
  })
  const saved = (await run('mutation{' + save + '}')).data.assets
  expect(saved).toHaveLength(1)
  expect((await run('mutation{' + save + '}')).errors).toBeTruthy()
  expect((await run(chunk)).data.uploadChunk).toBe(buffer.length)
  const existing = await run(
    `mutation{assets(insert:{id:${saved[0].id},name:"不能覆盖",fileData:"${hash}"},onConflict:get){name}}`,
  )
  expect(existing.data.assets).toEqual([{ name: '事务图片' }])
  expect((await run(status)).data.uploadStatus.offset).toBe(buffer.length)
  await run(cancel)
  const bad = Buffer.from(buffer)
  bad[bad.length - 1] ^= 1
  expect((await run(uploadDoc(bad, 0, bad.length, hash))).data.uploadChunk).toBe(buffer.length)
  expect((await run('mutation{' + save + '}')).errors).toBeTruthy()
  expect((await run(cancel)).data.cancelUpload).toBe(true)
  expect(sql('select count(*) from app_parts')).toBe('0')
  expect((await run(status)).data.uploadStatus.offset).toBe(0)
})

test('分片不完整禁止保存，过期后从零续传并释放配额', async ({ page: p }) => {
  const run = (query: Operation) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const buffer = Buffer.alloc(chunkSize + 1, 1)
  const hash = createHash('sha256').update(buffer).digest('hex')
  const status = `{uploadStatus(sha256:"${hash}"){offset}}`
  const first = uploadDoc(buffer)
  const next = uploadDoc(buffer, chunkSize)
  const save = `mutation{assets(insert:{name:"无效字节",fileData:"${hash}"}){id}}`
  expect((await run(next)).errors).toBeTruthy()
  const attempt = await run(first)
  expect(attempt.errors).toBeUndefined()
  expect(attempt.data.uploadChunk).toBe(chunkSize)
  expect((await run(save)).errors).toBeTruthy()
  expect((await run(next)).data.uploadChunk).toBe(buffer.length)
  expect((await run(next)).errors).toBeTruthy()
  expect((await run(save)).errors).toBeTruthy()
  expect(sql("select count(*) from app_assets where name='无效字节'")).toBe('0')
  for (let i = 1; i < 8; i++)
    expect((await run(uploadDoc(Buffer.from([i])))).data.uploadChunk).toBe(1)
  expect((await run(uploadDoc(Buffer.from([8])))).errors).toBeTruthy()
  expect(sql('select count(*) from app_uploads')).toBe('8')
  sql('update app_uploads set expires=0')
  expect((await run(status)).data.uploadStatus.offset).toBe(0)
  expect((await run(first)).data.uploadChunk).toBe(chunkSize)
  expect(sql('select count(*) from app_parts')).toBe('1')
  expect((await run(`mutation{cancelUpload(sha256:"${hash}")}`)).data.cancelUpload).toBe(true)
  expect(sql('select count(*) from app_parts')).toBe('0')
})

function twoTone(p: Page) {
  return p.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 120
    canvas.height = 80
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = 'red'
    ctx.fillRect(0, 0, 60, 80)
    ctx.fillStyle = 'blue'
    ctx.fillRect(60, 0, 60, 80)
    return canvas.toDataURL()
  })
}
test('通用文件上传、原件下载、替换、封面限制与回滚', async ({ page: p }) => {
  await login(p)
  const run = (doc: Operation) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const raw = Buffer.from('内容工作台\nPlain text file.\n')
  const expected = 'data:text/plain;base64,' + raw.toString('base64')
  const files = p.getByRole('link', { name: '媒体库' })
  await files.click()
  await button(p, '新增').click()
  await p
    .locator('input[data-asset]')
    .setInputFiles({ name: '说明.txt', mimeType: 'text/plain', buffer: raw })
  await expect(p.getByLabel('名称')).toHaveValue('说明')
  await button(p, '保存').click()
  const open = () => p.getByRole('heading', { name: '说明', exact: true }).click()
  await open()
  await expect(p.locator('form')).toContainText('text/plain')
  await expect(button(p, '编辑图片')).toHaveCount(0)
  await expect(p.getByText('图片焦点与变体')).toHaveCount(0)
  const downloading = p.waitForEvent('download')
  await p.getByRole('link', { name: '下载文件', exact: true }).click()
  const file = await downloading
  const { readFileSync } = await import('node:fs')
  expect(file.suggestedFilename()).toBe('说明.txt')
  expect(readFileSync(await file.path())).toEqual(raw)
  const doc =
    '{assets(where:{name:{eq:"说明"}}){id fileData mimeType width height fileSize preview}}'
  const data = (await run(doc)).data.assets
  const id = data[0].id
  expect(data).toEqual([
    {
      id,
      fileData: expected,
      mimeType: 'text/plain',
      width: null,
      height: null,
      fileSize: raw.length,
      preview: null,
    },
  ])
  const read = `{assets(id:${id}){fileData}assetVariant(id:${id},width:16,height:16)}`
  expect((await graphql(p, env.CMS_OTHER_TOKEN!, read)).data).toEqual({
    assets: [],
    assetVariant: null,
  })
  expect((await graphql(p, env.CMS_READER_TOKEN!, read)).data).toEqual({
    assets: [{ fileData: expected }],
    assetVariant: null,
  })
  await button(p, '取消').click()
  const product = (await run('mutation{products(insert:{name:"封面校验",price:3}){id}}')).data
    .products[0].id
  const set = `mutation{products(id:${product},update:{asset:{connect:${id}}}){id}}`
  expect((await run(set)).errors).toBeTruthy()
  await p.getByRole('link', { name: '商品' }).click()
  await p.getByText('封面校验', { exact: true }).click()
  const select = p.getByRole('combobox', { name: '商品封面' })
  await expect(select).toBeVisible()
  await expect(select).not.toContainText('说明')
  await button(p, '取消').click()
  await files.click()
  await open()
  const png = Buffer.from((await twoTone(p)).split(',')[1], 'base64')
  await p
    .locator('input[data-asset]')
    .setInputFiles({ name: '替换.png', mimeType: 'image/png', buffer: png })
  await expect(button(p, '编辑图片')).toBeVisible()
  await button(p, '保存').click()
  await expect(p.getByRole('dialog')).toBeHidden()
  expect(
    sql(
      `select count(*) from app_assets where id=${id} and width=120 and height=80 and image_flag=1`,
    ),
  ).toBe('1')
  expect((await run(set)).data.products).toHaveLength(1)
  const hash = createHash('sha256').update(raw).digest('hex')
  expect((await run(uploadDoc(raw))).data.uploadChunk).toBe(raw.length)
  const replace = `mutation{assets(id:${id},update:{fileData:"${hash}"}){width height preview}}`
  expect((await run(replace)).errors).toBeTruthy()
  expect(sql(`select file_data from app_assets where id=${id}`)).toBe(
    storedFile('data:image/png;base64,' + png.toString('base64')),
  )
  expect((await run(`{uploadStatus(sha256:"${hash}"){offset}}`)).data.uploadStatus.offset).toBe(
    raw.length,
  )
  await run(`mutation{products(id:${product},delete:true){id}}`)
  expect((await run(replace)).data.assets).toEqual([{ width: null, height: null, preview: null }])
  expect(
    sql(
      `select count(*) from app_assets where id=${id} and image_flag=0 and file_size=${raw.length} and width is null and height is null and preview is null`,
    ),
  ).toBe('1')
  expect((await run(`mutation{assets(id:${id},delete:true){id}}`)).data.assets).toHaveLength(1)
})
test('媒体库移入新文件夹，同步核对原目录和租户', async ({ page: p }) => {
  await login(p)
  const editor = env.CMS_EDITOR_TOKEN!
  const ids = []
  for (const name of ['归档甲', '归档乙'])
    ids.push(await addAsset(p, editor, name, Buffer.from(name)))
  const foreign = await addAsset(p, env.CMS_OTHER_TOKEN!, '归档丙', Buffer.from('other'))
  const run = (q: string) => graphql(p, editor, q)
  const move = (list: string, guard: string) =>
    run(
      'mutation{folders(insert:{name:"未提交"},attach:{assets:{ids:[' +
        list +
        '],expected:{folderId:{' +
        guard +
        '}}}}){id}}',
    )
  expect((await move([ids[0], foreign].join(','), 'isNull:true')).errors).toBeTruthy()
  expect(
    (await run('mutation{folders(insert:{name:"未提交"},attach:{folders:{ids:[1]}}){id}}')).errors,
  ).toBeTruthy()
  await p.getByRole('link', { name: '媒体库' }).click()
  for (const name of ['归档甲', '归档乙'])
    await p.getByRole('checkbox', { name, exact: true }).check()
  await button(p, '移入新文件夹').click()
  const dialog = p.getByRole('dialog')
  await expect(button(p, '创建并移入')).toBeDisabled()
  await dialog.getByLabel('文件夹名称').fill('双文件归档')
  await button(p, '创建并移入').click()
  await expect(dialog).toHaveCount(0)
  expect(
    sql(
      "SELECT count(*) FROM app_assets a JOIN app_folders f ON a.folder_id=f.id AND a.tenant_id=f.tenant_id WHERE f.name='双文件归档' AND a.id IN (" +
        ids.join(',') +
        ')',
    ),
  ).toBe('2')
  expect((await move(ids.join(','), 'isNull:true')).errors).toBeTruthy()
  expect(sql("SELECT count(*) FROM app_folders WHERE name='未提交'")).toBe('0')
})
test('打包下载原图和多级文件夹，拒绝越权、重复和混合选择', async ({ page: p }) => {
  await login(p)
  const run = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const folder = async (name: string, parent?: string) =>
    (
      await run(
        `mutation{folders(insert:{name:"${name}"${parent ? ',parentId:' + parent : ''}}){id}}`,
      )
    ).data.folders[0].id
  const root = await folder('pack')
  const child = await folder('sub', root)
  await folder('empty', root)
  const buffer = Buffer.from((await twoTone(p)).split(',')[1], 'base64')
  const ids = []
  for (const [i, dir] of [root, child].entries()) {
    const id = await addAsset(p, env.CMS_EDITOR_TOKEN!, 'ZIP' + i, buffer)
    ids.push(id)
    expect(
      (
        await run(
          `mutation{assets(id:${id},update:{folder:{connect:${dir}},filenameDownload:"../same.png"}){id}}`,
        )
      ).data.assets,
    ).toHaveLength(1)
  }
  const foreign = await addAsset(p, env.CMS_OTHER_TOKEN!, 'private', buffer)
  for (const args of [
    'ids:[]',
    `ids:[${ids[0]},${foreign}]`,
    `ids:[${ids[0]},${ids[0]}]`,
    `ids:[${ids[0]}],folder:${root}`,
  ]) {
    expect((await run(`{assetArchive(${args})}`)).errors).toBeTruthy()
  }
  expect(
    (await graphql(p, env.CMS_OTHER_TOKEN!, `{assetArchive(folder:${root})}`)).errors,
  ).toBeTruthy()
  const download = async (name: string) => {
    const wait = p.waitForEvent('download')
    await button(p, name).click()
    const file = await (await wait).path()
    const paths = execFileSync('unzip', ['-Z1', file], { encoding: 'utf8' }).trim().split('\n')
    for (const entry of paths.filter((n) => !n.endsWith('/'))) {
      expect(execFileSync('unzip', ['-p', file, entry]).equals(buffer)).toBe(true)
    }
    return paths.sort()
  }
  await p.getByRole('link', { name: '媒体库' }).click()
  for (const name of ['ZIP0', 'ZIP1']) await p.getByRole('checkbox', { name, exact: true }).check()
  expect(await download('打包下载')).toEqual(['same.png', 'same.png (1)'])
  await p.getByRole('link', { name: '文件夹' }).click()
  await p.getByRole('checkbox', { name: 'pack', exact: true }).check()
  expect(await download('下载文件夹')).toEqual(
    ['pack/', 'pack/sub/', 'pack/empty/', 'pack/same.png', 'pack/sub/same.png'].sort(),
  )
})
test('图片焦点控制变体裁剪、下载和租户隔离', async ({ page: p }) => {
  await login(p)
  const src = await twoTone(p)
  const id = await addAsset(
    p,
    env.CMS_EDITOR_TOKEN!,
    '双色焦点',
    Buffer.from(src.split(',')[1], 'base64'),
  )
  const variant = `{assetVariant(id:${id},width:20,height:80)}`
  expect((await graphql(p, env.CMS_OTHER_TOKEN!, variant)).data.assetVariant).toBeNull()
  expect((await graphql(p, env.CMS_READER_TOKEN!, variant)).data.assetVariant).toMatch(
    /^data:image\/png;/,
  )
  for (const doc of [
    variant.replace('width:20', 'width:1025'),
    variant.replace('height:80', 'height:0'),
    `mutation{assets(id:${id},update:{focalX:10001}){id}}`,
  ]) {
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, doc)).errors).toBeTruthy()
  }
  expect(
    (await graphql(p, env.CMS_READER_TOKEN!, `mutation{assets(id:${id},update:{focalY:0}){id}}`))
      .errors,
  ).toBeTruthy()
  await p.getByRole('link', { name: '媒体库' }).click()
  const open = async () => {
    await p.getByRole('heading', { name: '双色焦点' }).click()
    await p.getByText('图片焦点与变体').click()
  }
  await open()
  const point = button(p, '设置图片焦点')
  await point.click({ position: { x: 105, y: 40 } })
  await expect(p.getByText('保存后可生成图片变体。')).toBeVisible()
  await button(p, '保存').click()
  const focus = () =>
    sql(`select count(*) from app_assets where id=${id} and focal_x>8000 and focal_y=5000`)
  await expect.poll(focus).toBe('1')
  await open()
  await p.getByLabel('变体宽度').fill('20')
  await p.getByLabel('变体高度').fill('80')
  await button(p, '生成变体').click()
  const result = await p.getByAltText('裁剪预览').evaluate(async (node) => {
    const img = node as HTMLImageElement
    await img.decode()
    const ctx = document.createElement('canvas').getContext('2d')!
    ctx.drawImage(img, 0, 0)
    return [img.naturalWidth, img.naturalHeight, ...ctx.getImageData(1, 1, 1, 1).data]
  })
  expect(result).toEqual([20, 80, 0, 0, 255, 255])
  const download = p.waitForEvent('download')
  await p.getByRole('link', { name: '下载变体' }).click()
  expect((await download).suggestedFilename()).toBe(`asset-${id}-20x80.png`)
  await button(p, '焦点居中').click()
  await expect(p.getByAltText('裁剪预览')).toHaveCount(0)
  await button(p, '取消').click()
  expect(focus()).toBe('1')
  expect(sql('select file_data from app_assets where id=' + id) === storedFile(src)).toBe(true)
})
test('文件分享与混合打包按内容识别格式，撤销后访客失效', async ({ page: p, browser }) => {
  await login(p, env.CMS_PUBLISHER_TOKEN!)
  const run = (doc: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, doc)
  const png = Buffer.from((await twoTone(p)).split(',')[1], 'base64')
  const raw = Buffer.from('{"title":"下载验证","id":23}')
  const file = await addAsset(p, env.CMS_PUBLISHER_TOKEN!, 'metadata.png', raw)
  const image = await addAsset(p, env.CMS_PUBLISHER_TOKEN!, 'photo', png)
  const result = (
    await run(`{assets(id:${file}){mimeType fileSize} assetArchive(ids:[${file},${image}])}`)
  ).data
  expect(result.assets).toEqual([{ mimeType: 'application/json', fileSize: raw.length }])
  const { writeFileSync, readFileSync } = await import('node:fs')
  const zip = test.info().outputPath('mixed.zip')
  writeFileSync(zip, Buffer.from(result.assetArchive.split(',')[1], 'base64'))
  for (const [path, expected] of [
    ['metadata.json', raw],
    ['photo.png', png],
  ] as const) {
    expect(execFileSync('unzip', ['-p', zip, path]).equals(expected)).toBe(true)
  }
  const share = (
    await run(
      `mutation{saveShare(collection:"assets",item:${file},name:"文件访问",starts:0,ends:0,limit:0)}`,
    )
  ).data.saveShare
  const guest = await browser.newPage()
  try {
    await guest.goto('/#/~share/' + share)
    await button(guest, '查看内容').click()
    const d = guest.waitForEvent('download')
    await guest.getByRole('link', { name: '下载文件' }).click()
    expect(readFileSync(await (await d).path())).toEqual(raw)
    expect((await run(`mutation{shares(id:"${share}",delete:true){id}}`)).errors).toBeFalsy()
    await expect(guest.getByRole('link', { name: '下载文件' })).toHaveCount(0, {
      timeout: 6500,
    })
  } finally {
    await guest.close()
  }
  await run(`mutation{assets(where:{id:{in:[${file},${image}]}},delete:true){id}}`)
})
test('管理员变体预设、JPEG 留边、行权限和失效', async ({ page: p }) => {
  await login(p, env.CMS_ADMIN_TOKEN!)
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const id = await addAsset(
    p,
    env.CMS_ADMIN_TOKEN!,
    '画册横图',
    Buffer.from((await twoTone(p)).split(',')[1], 'base64'),
  )
  await p.getByRole('link', { name: '变体预设' }).click()
  await button(p, '新增').click()
  await p.getByLabel('预设名称').fill('方形画册')
  await p.getByLabel('输出宽度').fill('72')
  await p.getByLabel('输出高度').fill('72')
  await p.getByLabel('缩放方式').selectOption('contain')
  await p.getByLabel('输出格式').selectOption('jpeg')
  await p.getByLabel('JPEG 质量').fill('93')
  await button(p, '保存').click()
  await expect(p.getByRole('dialog')).toBeHidden()
  const preset = sql(
    "select id from app_asset_presets where name='方形画册' and width=72 and height=72 and quality=93 and fit='contain' and format='jpeg'",
  )
  expect(preset).toMatch(/^\d+$/)
  const doc = `{assetVariant(id:${id},preset:${preset})}`
  const remove = `mutation{assetPresets(id:${preset},delete:true){id}}`
  expect((await graphql(p, env.CMS_EDITOR_TOKEN!, remove)).errors).toBeTruthy()
  for (const invalid of ['quality:101', 'fit:"Cover"', 'format:"JPEG"', 'format:"png "']) {
    expect(
      (await admin(`mutation{assetPresets(id:${preset},update:{${invalid}}){id}}`)).errors,
    ).toBeTruthy()
  }
  expect((await admin(`{assetVariant(id:${id},preset:${preset},width:5)}`)).errors).toBeTruthy()
  expect((await admin(`{assetVariant(id:${id})}`)).errors).toBeTruthy()
  const foreign = await addAsset(
    p,
    env.CMS_OTHER_TOKEN!,
    'foreign',
    Buffer.from((await twoTone(p)).split(',')[1], 'base64'),
  )
  expect(
    (await graphql(p, env.CMS_OTHER_TOKEN!, `{assetVariant(id:${foreign},preset:${preset})}`)).data
      .assetVariant,
  ).toBeNull()
  await button(p, '切换账号').click()
  await login(p, env.CMS_READER_TOKEN!)
  await p.getByRole('link', { name: '媒体库' }).click()
  await p.getByRole('heading', { name: '画册横图' }).click()
  await p.getByText('图片焦点与变体').click()
  await p.getByLabel('使用预设').selectOption({ label: '方形画册' })
  await expect(p.getByLabel('变体宽度')).toHaveCount(0)
  await button(p, '生成变体').click()
  const result = await p.getByAltText('裁剪预览').evaluate(async (node) => {
    const img = node as HTMLImageElement
    await img.decode()
    const ctx = document.createElement('canvas').getContext('2d')!
    ctx.drawImage(img, 0, 0)
    return [img.naturalWidth, img.naturalHeight, ...ctx.getImageData(8, 2, 1, 1).data]
  })
  expect(result.slice(0, 2)).toEqual([72, 72])
  // JPEG chroma subsampling can slightly tint a white border.
  expect(Math.min(...result.slice(2, 5))).toBeGreaterThanOrEqual(250)
  expect(result[5]).toBe(255)
  const link = p.getByRole('link', { name: '下载变体' })
  await expect(link).toHaveAttribute('download', /\.jpg$/)
  await expect(link).toHaveAttribute('href', /^data:image\/jpeg;/)
  expect((await admin(remove)).data.assetPresets).toHaveLength(1)
  expect((await admin(doc)).data.assetVariant).toBeNull()
  await button(p, '生成变体').click()
  await expect(p.getByRole('alert').filter({ hasText: '预设不可用' })).toBeVisible()
  await expect(link).toHaveCount(0)
})
test('图片编辑旋转、翻转、裁剪、另存与覆盖', async ({ page: p }) => {
  await login(p)
  const original = await twoTone(p)
  const id = await addAsset(
    p,
    env.CMS_EDITOR_TOKEN!,
    '旋转原图',
    Buffer.from(original.split(',')[1], 'base64'),
  )
  await p.getByRole('link', { name: '媒体库' }).click()
  await p.getByRole('heading', { name: '旋转原图' }).click()
  await button(p, '编辑图片').click()
  await button(p, '向右旋转').click()
  await button(p, '垂直翻转').click()
  await button(p, '应用编辑').click()
  const inspect = () =>
    p.locator('form img.preview').evaluate(async (node) => {
      const image = node as HTMLImageElement
      await image.decode()
      const ctx = document.createElement('canvas').getContext('2d')!
      ctx.drawImage(image, 0, 0)
      return [image.naturalWidth, image.naturalHeight, ...ctx.getImageData(10, 10, 1, 1).data]
    })
  await expect.poll(inspect).toEqual([80, 120, 0, 0, 255, 255])
  await p.getByLabel('名称').fill('旋转副本')
  await button(p, '另存为新图片').click()
  await p.getByRole('heading', { name: '旋转副本' }).click()
  expect(sql('select file_data from app_assets where id=' + id) === storedFile(original)).toBe(true)
  expect(
    sql("select count(*) from app_assets where name='旋转副本' and width=80 and height=120"),
  ).toBe('1')
  expect(sql(`select count(*) from app_assets where id=${id} and width=120 and height=80`)).toBe(
    '1',
  )
  await expect.poll(inspect).toEqual([80, 120, 0, 0, 255, 255])
  await button(p, '编辑图片').click()
  await p.getByLabel('裁剪比例').selectOption({ label: '1:1' })
  await button(p, '应用编辑').click()
  await expect.poll(inspect).toEqual([80, 80, 0, 0, 255, 255])
  await button(p, '保存').click()
  await expect(p.locator('dialog')).toBeHidden()
  await p.getByRole('heading', { name: '旋转副本' }).click()
  await expect.poll(inspect).toEqual([80, 80, 0, 0, 255, 255])
  expect(
    sql("select count(*) from app_assets where name='旋转副本' and width=80 and height=80"),
  ).toBe('1')
})
test('取消正在传输的图片后清空临时分片', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const buffer = await p.locator('.brand').screenshot()
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  await p.route('**/graphql', async (route) => {
    if (!route.request().postDataJSON()?.query?.includes('mutation Chunk(')) return route.continue()
    const result = await route.fetch()
    await held
    await route.fulfill({ response: result })
  })
  await button(p, '新增').click()
  await p
    .locator('input[data-asset]')
    .setInputFiles({ name: '临时样张.png', mimeType: 'image/png', buffer })
  await expect(p.getByLabel('名称')).toHaveValue('临时样张')
  await button(p, '保存').click()
  try {
    await expect.poll(() => sql('select count(*) from app_parts')).toBe('1')
    await button(p, '取消上传').click()
    await expect(p.getByText('上传已取消。')).toBeVisible()
    expect(sql('select count(*) from app_parts')).toBe('0')
    expect(sql("select count(*) from app_assets where name='临时样张'")).toBe('0')
  } finally {
    release()
  }
})
test('商品规格按键创建、搜索、更新和跨租户隔离', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '商品' }).click()
  await button(p, '新增').click()
  await p.getByLabel('商品名').fill('旅行水壶')
  await p.getByLabel('价格').fill('95')
  await p.getByLabel('材质').fill('钛合金')
  await p.getByLabel('重量（克）').fill('180')
  await p.getByLabel('可回收').selectOption('false')
  await button(p, '保存').click()
  await expect(p.getByText('旅行水壶')).toBeVisible()
  const id = sql("select id from app_products where name='旅行水壶'")
  const specs = () => JSON.parse(sql('select specs from app_products where id=' + id))
  expect(specs()).toEqual({
    material: '钛合金',
    weight_grams: 180,
    recyclable: false,
  })
  const bySpec = `query{products(search:"180",where:{id:{eq:${id}}}){id material weightGrams}}`
  expect(validate(schema, parse(bySpec))).toEqual([])
  expect((await graphql(p, env.CMS_EDITOR_TOKEN!, bySpec)).data.products).toEqual([
    { id, material: '钛合金', weightGrams: 180 },
  ])
  await p.getByPlaceholder('搜索 商品').fill('钛合金')
  await expect(p.locator('tbody tr')).toHaveCount(1)
  await p.getByText('旅行水壶').click()
  await expect(p.getByLabel('可回收')).toHaveValue('false')
  await p.getByLabel('可回收').selectOption('true')
  await p.getByLabel('重量（克）').fill('165')
  const sent = p.waitForRequest(
    (r) => r.resourceType() === 'fetch' && !!r.postDataJSON()?.variables?.data?.mergeSpecs,
  )
  await button(p, '保存').click()
  const { data, where } = (await sent).postDataJSON().variables
  expect(data).toEqual({ mergeSpecs: { weightGrams: 165, recyclable: true } })
  expect(where.specs).toEqual({
    weightGrams: { eq: 180 },
    recyclable: { eq: false },
  })
  await expect(p.getByLabel('重量（克）')).toHaveCount(0)
  expect(
    (
      await graphql(
        p,
        env.CMS_OTHER_TOKEN!,
        `mutation{products(id:${id},update:{mergeSpecs:{material:"x"}}){id}}`,
      )
    ).data.products,
  ).toEqual([])
  expect(specs()).toEqual({
    material: '钛合金',
    weight_grams: 165,
    recyclable: true,
  })
  expect(
    (await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{products(id:${id},delete:true){id}}`))
      .errors,
  ).toBeUndefined()
})
test('只读补货清单按库存变化实时进出，租户隔离且无写入入口', async ({ page: p }) => {
  const name = '便携滤杯'
  const write = async (args: string) => {
    const answer = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{products(${args}){id}}`)
    expect(answer.errors).toBeUndefined()
    return answer.data.products[0].id
  }
  const id = await write(`insert:{name:"${name}",price:35,stock:19}`)
  const count = () =>
    sql(`SELECT count(*) FROM app_products WHERE id=${id} AND tenant_id='A' AND stock<20`)
  expect(count()).toBe('1')
  const query = schema.getQueryType()!.getFields().lowStock
  expect(query.args.map((a) => a.name)).toContain('id')
  expect(schema.getSubscriptionType()!.getFields().lowStock).toBeDefined()
  expect(schema.getMutationType()!.getFields().lowStock).toBeUndefined()
  expect(
    (await graphql(p, env.CMS_OTHER_TOKEN!, `{lowStock(id:${id}){id}}`)).data.lowStock,
  ).toEqual([])
  await login(p)
  await p.getByRole('link', { name: '补货清单' }).click()
  await expect(button(p, '新增')).toHaveCount(0)
  await p.getByText(name).click()
  await expect(p.locator('.control').filter({ hasText: '库存' })).toContainText('19')
  await expect(button(p, '保存')).toHaveCount(0)
  await p.goBack()
  const row = p.locator('tbody tr').filter({ hasText: name })
  await expect(row).toHaveCount(1)
  await write(`id:${id},update:{stock:20}`)
  await expect(row).toHaveCount(0)
  expect(count()).toBe('0')
  await write(`id:${id},update:{stock:3}`)
  await expect(row).toHaveCount(1)
  expect(count()).toBe('1')
  await write(`id:${id},delete:true`)
  await expect(row).toHaveCount(0)
})
test('活动流断线续读跳过其他租户的记录', async ({ page, baseURL }) => {
  const query =
    'subscription Activity($after:ID){events(follow:true,after:$after,limit:1){id cursor}}'
  expect(validate(schema, parse(query))).toEqual([])
  const client = createClient({
    url: baseURL + '/graphql',
    headers: { Authorization: 'Bearer ' + env.CMS_PUBLISHER_TOKEN },
    retryAttempts: 0,
  })
  const last = () => sql("select max(id) from app_events where tenant_id='A'") || '0'
  let after = last()
  try {
    for (const name of ['续读一', '续读二']) {
      for (const token of [env.CMS_OTHER_TOKEN!, env.CMS_EDITOR_TOKEN!]) {
        const result = await graphql(
          page,
          token,
          `mutation{products(insert:{name:"${name}",price:1}){id}}`,
        )
        expect(result.errors).toBeUndefined()
      }
      const stream = client.iterate<{
        events: { id: string; cursor: string }[]
      }>({
        query,
        variables: { after },
      })
      try {
        const { value } = await stream.next()
        expect(value.errors).toBeUndefined()
        expect(value.data.events).toEqual([{ id: last(), cursor: expect.any(String) }])
        after = value.data.events[0].cursor
      } finally {
        await stream.return?.()
      }
    }
  } finally {
    client.dispose()
  }
})

test('活动按多态目标筛选、保存视图并跟随当前记录变化', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const item = schema.getType('EventsItemWhere')
  if (!isInputObjectType(item)) throw new Error('Missing event target filters')
  expect(String(item.getFields().products.type)).toBe('ProductsWhere')
  expect(String(item.getFields().articles.type)).toBe('ArticlesWhere')
  const product = await admin('mutation{products(insert:{name:"多态目标样品",price:37}){id}}')
  const id = product.data.products[0].id
  const count = () =>
    Number(
      sql(
        "select count(*) from app_events e join app_products p on e.item_id=p.id and e.tenant_id=p.tenant_id where e.tenant_id='A' and e.collection='products' and p.name='多态目标样品'",
      ),
    )
  try {
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await button(p, '筛选').click()
    const choose = p.getByLabel('添加关联条件', { exact: true }).last()
    await expect(choose.locator('option[value="item.products"]')).toContainText('商品')
    await choose.selectOption('item.products')
    await p.locator('.rule input').fill('多态目标样品')
    await button(p, '完成').click()
    const rows = p.locator('tbody tr')
    expect(count()).toBe(1)
    await expect(rows).toHaveCount(count())
    await expect(rows.first()).toContainText('多态目标样品')
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('活动商品分支')
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    await p.reload()
    await openViews(p)
    await button(p, '活动商品分支').click()
    await expect(rows).toHaveCount(count())
    for (const name of ['多态目标改名', '多态目标样品']) {
      expect(
        (await admin(`mutation{products(id:${id},update:{name:"${name}"}){id}}`)).errors,
      ).toBeUndefined()
      await expect(rows).toHaveCount(count())
    }
    expect(count()).toBe(3)
    expect((await admin(`mutation{products(id:${id},delete:true){id}}`)).errors).toBeUndefined()
    await expect(rows).toHaveCount(0)
    expect(
      sql(
        `select count(*) from app_events where tenant_id='A' and collection='products' and item_id=${id}`,
      ),
    ).toBe('4')
    await openViews(p)
    await button(p, '删除视图 活动商品分支').click()
    await expect(button(p, '活动商品分支')).toHaveCount(0)
  } finally {
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})
test('活动详情按当前权限过滤字段，订阅撤权和恢复', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const publisher = (doc: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, doc)
  const history =
    '{events(where:{label:{eq:"变更对照"}},orderBy:{id:asc}){id event changes{field before after}}}'
  expect(validate(schema, parse(history))).toEqual([])
  expect(validate(schema, parse('{events{changeData}}'))).not.toHaveLength(0)
  const result = await admin(
    'mutation{products(insert:{name:"变更对照",price:121,stock:5,specs:{material:"麻",recyclable:false}}){id}}',
  )
  expect(result.errors).toBeUndefined()
  const id = result.data.products[0].id
  let rule = ''
  try {
    const changed = await admin(
      `mutation{products(id:${id},update:{price:222,mergeSpecs:{material:"棉",recyclable:true}}){id}}`,
    )
    expect(changed.errors).toBeUndefined()
    const data = await publisher(history)
    expect(data.errors).toBeUndefined()
    const [created, updated] = data.data.events
    expect(created.changes).toContainEqual({
      field: 'price',
      before: null,
      after: '121',
    })
    expect(updated.changes).toEqual([
      { field: 'material', before: '麻', after: '棉' },
      { field: 'price', before: '121', after: '222' },
      { field: 'recyclable', before: 'false', after: 'true' },
    ])
    const raw = JSON.parse(sql(`select change_data from app_events where id=${updated.id}`))
    expect([raw.before.price, raw.after.price]).toEqual([121, 222])
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '变更对照' }).first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    await expect(panel).toContainText('121')
    await expect(panel).toContainText('222')
    const blocked = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"access",fieldName:"price"}){id}}',
    )
    expect(blocked.errors).toBeUndefined()
    rule = blocked.data.restrictions[0].id
    await expect(panel).not.toContainText('222')
    await expect(panel).toContainText('棉')
    const hidden = await publisher(history)
    expect(hidden.errors).toBeUndefined()
    expect(JSON.stringify(hidden.data)).not.toContain('price')
    expect((await admin(history)).data.events[1]).toEqual(updated)
    expect(
      (await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)).errors,
    ).toBeUndefined()
    rule = ''
    await expect(panel).toContainText('222')
    expect((await admin(`mutation{products(id:${id},delete:true){id}}`)).errors).toBeUndefined()
    expect((await publisher(history)).data.events[2].changes).toContainEqual({
      field: 'price',
      before: '222',
      after: null,
    })
    sql(`update app_events set change_data=null where id=${updated.id}`)
    await expect(panel).toContainText('没有可查看的变更')
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})
function eventItemId(id: string) {
  const where = schema.getType('EventsWhere')
  if (!isInputObjectType(where)) throw new Error('Missing events filter')
  return String(where.getFields().itemId.type) === 'StringComparison'
    ? JSON.stringify(String(id))
    : id
}

test('外部关联改绑实时显示单个标签变更并按当前权限过滤', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const created = await admin(
    'mutation{products(insert:{name:"外部改绑",category:{connect:3},price:19}){id}}',
  )
  const id = created.data.products[0].id
  const doc = `{events(where:{collection:{eq:"products"},itemId:{eq:${eventItemId(id)}},event:{eq:"UPDATE"}},orderBy:{id:asc}){actor operationId changes{field before after reversible}}}`
  expect(validate(schema, parse(doc))).toEqual([])
  const history = async () => (await graphql(p, env.CMS_PUBLISHER_TOKEN!, doc)).data.events
  const delta = (before: string | null, after: string | null) => ({
    actor: null,
    operationId: null,
    changes: [{ field: 'tagId', before, after, reversible: false }],
  })
  let rule = ''
  try {
    sql(`INSERT INTO app_product_tags(product_id,tag_id,tenant_id) VALUES(${id},1,'A')`)
    expect(await history()).toEqual([delta(null, '1')])
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    const rows = p.getByRole('row').filter({ hasText: '外部改绑' })
    await expect(rows).toHaveCount(2)
    sql(`UPDATE app_product_tags SET tag_id=2 WHERE product_id=${id}`)
    await expect(rows).toHaveCount(3)
    await rows.first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    await expect(panel).toContainText('变更的标签编号')
    await expect(panel.locator('span')).toHaveText(['变更前', '变更后', '1', '2'])
    await expect(panel.getByRole('button')).toHaveCount(0)
    const denied = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"access",fieldName:"tags"}){id}}',
    )
    rule = denied.data.restrictions[0].id
    await expect(panel).toContainText('没有可查看的变更')
    expect((await history()).map((event: { changes: unknown[] }) => event.changes)).toEqual([
      [],
      [],
    ])
    await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    rule = ''
    await expect(panel).toContainText('变更的标签编号')
    await button(p, '关闭').click()
    await button(p, 'English').click()
    await rows.first().click()
    await expect(p.getByRole('region', { name: 'Field changes' })).toContainText('Changed tag ID')
    sql(`DELETE FROM app_product_tags WHERE product_id=${id}`)
    const expected = [delta(null, '1'), delta('1', '2'), delta('2', null)]
    expect(await history()).toEqual(expected)
    const saved = await admin(
      `mutation{setProductTags(changes:[{id:${id},expectedIds:[],ids:[2,1]}])}`,
    )
    expect(saved.data.setProductTags).toBe(2)
    const events = await history()
    expect(events.slice(0, 3)).toEqual(expected)
    expect(events).toHaveLength(4)
    expect(events[3].changes).toEqual([
      { field: 'tags', before: '[]', after: '["1","2"]', reversible: true },
    ])
    expect(events[3].actor).toBe('admin')
    expect(events[3].operationId).toBeTruthy()
    for (const [restriction, visible] of [
      [
        'collection:"tags",operation:"access"',
        events.map((event: object) => ({ ...event, changes: [] })),
      ],
      ['collection:"products",operation:"scope",category:{connect:2}', []],
    ] as const) {
      const result = await admin(
        `mutation{restrictions(insert:{role:"publisher",${restriction}}){id}}`,
      )
      rule = result.data.restrictions[0].id
      expect(await history()).toEqual(visible)
      expect(
        (await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)).errors,
      ).toBeUndefined()
      rule = ''
    }
    await admin(`mutation{products(id:${id},delete:true){id}}`)
    expect(await history()).toEqual(events)
    expect(sql(`select count(*) from app_product_tags where product_id=${id}`)).toBe('0')
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('商品删除前保存标签快照，级联回滚与历史读取服从当前权限', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const product = await admin(
    'mutation{products(insert:{name:"级联快照",price:15,category:{connect:3}}){id}}',
  )
  const id = product.data.products[0].id
  const remove = `products(id:${id},delete:true){id}`
  const count = () => sql(`select count(*) from app_product_tags where product_id=${id}`)
  const history = `{events(where:{collection:{eq:"products"},itemId:{eq:${eventItemId(id)}},event:{eq:"DELETE"}},orderBy:{id:desc},limit:1){actor changes{field before after reversible}}}`
  const read = async () => {
    const result = await graphql(p, env.CMS_PUBLISHER_TOKEN!, history)
    expect(result.errors).toBeUndefined()
    return result.data.events[0]
  }
  let rule = ''
  try {
    expect(
      (await admin(`mutation{setProductTags(changes:[{id:${id},ids:[2,1]}])}`)).data.setProductTags,
    ).toBe(2)
    const prior = await read()
    expect(
      (await admin(`mutation{${remove} setProductTags(changes:[{id:${id},ids:[1]}])}`)).errors,
    ).toBeTruthy()
    expect(count()).toBe('2')
    expect(await read()).toEqual(prior)
    expect((await admin(`mutation{${remove}}`)).errors).toBeUndefined()
    expect(count()).toBe('0')
    const reused = await admin(
      `mutation{products(insert:{id:${id},name:"同号新商品",price:15}){id}}`,
    )
    expect(reused.errors).toBeTruthy()
    expect(sql(`select count(*) from app_products where id=${id}`)).toBe('0')
    expect(
      sql(`select count(*) from app_item_ids where collection='products' and item_id=${id}`),
    ).toBe('1')
    const deleted = await read()
    expect(deleted.actor).toBe('admin')
    expect(deleted.changes).toContainEqual({
      field: 'tags',
      before: '["1","2"]',
      after: null,
      reversible: false,
    })
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '级联快照' }).first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    await expect(panel).toContainText('["1","2"]')
    await expect(panel.getByRole('button')).toHaveCount(0)
    const deny = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"tags",operation:"access"}){id}}',
    )
    rule = deny.data.restrictions[0].id
    await expect(panel).not.toContainText('标签编号')
    await expect(panel).toContainText('级联快照')
    expect((await read()).changes).toEqual(
      deleted.changes.filter((c: { field: string }) => c.field !== 'tags'),
    )
    expect((await admin(history)).data.events[0]).toEqual(deleted)
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{${remove}}`)
  }
})

test('删除标签记录商品编号，按历史分类和当前关系权限过滤', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const read = (doc: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, doc)
  const created = await admin(`mutation{
    a:products(insert:{name:"反向甲",price:8,category:{connect:3}}){id}
    b:products(insert:{name:"反向乙",price:9,category:{connect:2}}){id}
    tags(insert:{name:"反向快照"}){id}
  }`)
  expect(created.errors).toBeUndefined()
  const a = created.data.a[0].id,
    b = created.data.b[0].id,
    tag = created.data.tags[0].id
  const del = `tags(id:${tag},delete:true){id}`
  const history = `{events(where:{collection:{eq:"tags"},itemId:{eq:${eventItemId(tag)}},event:{eq:"DELETE"}}){actor changes{field before after reversible}}}`
  const linked = () =>
    sql(`select product_id from app_product_tags where tag_id=${tag} order by product_id`)
  const ids = JSON.stringify([a, b].sort())
  const visible = JSON.stringify([a])
  const rules: string[] = []
  const restrict = async (input: string) => {
    const result = await admin(
      `mutation{restrictions(insert:{role:"publisher",collection:"products",${input}}){id}}`,
    )
    expect(result.errors).toBeUndefined()
    rules.push(result.data.restrictions[0].id)
  }
  const undoRule = async () => {
    const result = await admin(`mutation{restrictions(id:${rules.at(-1)},delete:true){id}}`)
    expect(result.errors).toBeUndefined()
    rules.pop()
  }
  try {
    expect(
      (
        await admin(
          `mutation{x:setProductTags(changes:[{id:${a},ids:[${tag}]}]) y:setProductTags(changes:[{id:${b},ids:[${tag}]}])}`,
        )
      ).errors,
    ).toBeUndefined()
    expect(linked()).toBe([a, b].join('\n'))
    expect(
      (await admin(`mutation{${del} setProductTags(changes:[{id:${a},ids:[${tag}]}])}`)).errors,
    ).toBeTruthy()
    expect(linked()).toBe([a, b].join('\n'))
    expect((await read(history)).data.events).toEqual([])
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    const rows = p.getByRole('row').filter({ hasText: '反向快照' })
    await expect(rows).toHaveCount(1)
    expect((await admin(`mutation{${del}}`)).errors).toBeUndefined()
    expect(linked()).toBe('')
    await expect(rows).toHaveCount(2)
    await rows.first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    await expect(panel).toContainText('商品编号')
    await expect(panel).toContainText(ids)
    await expect(panel.getByRole('button')).toHaveCount(0)
    const event = (await read(history)).data.events[0]
    expect(event.actor).toBe('admin')
    expect(event.changes).toContainEqual({
      field: 'products',
      before: ids,
      after: null,
      reversible: false,
    })
    // Moving both records later must not swap their visibility in the snapshot.
    expect(
      (
        await admin(
          `mutation{x:products(id:${a},update:{category:{connect:2}}){id} y:products(id:${b},update:{category:{connect:3}}){id}}`,
        )
      ).errors,
    ).toBeUndefined()
    await restrict('operation:"scope",category:{connect:3}')
    await expect(panel).toContainText(visible)
    await expect(panel).not.toContainText(ids)
    await restrict('operation:"access",fieldName:"tags"')
    await expect(panel).not.toContainText('商品编号')
    await expect(panel).toContainText('反向快照')
    const hidden = event.changes.filter((c: { field: string }) => c.field !== 'products')
    expect((await read(history)).data.events[0].changes).toEqual(hidden)
    for (const doc of [
      '{products{id tags{id}}}',
      '{tags{id products{id}}}',
      `mutation{setProductTags(changes:[{id:${b},ids:[1]}])}`,
    ])
      expect((await read(doc)).errors, doc).toBeTruthy()
    expect((await admin(history)).data.events[0]).toEqual(event)
    await undoRule()
    await expect(panel).toContainText(visible)
    await button(p, '关闭').click()
    await button(p, 'English').click()
    await p.reload()
    await p.getByRole('link', { name: 'Activity', exact: true }).click()
    await rows.first().click()
    const english = p.getByRole('region', { name: 'Field changes' })
    await expect(english).toContainText('Product IDs')
    await expect(english).toContainText(visible)
    await restrict('operation:"access"')
    expect((await read(history)).data.events[0].changes).toEqual(hidden)
  } finally {
    while (rules.length) await undoRule()
    await admin(`mutation{products(where:{id:{in:[${a},${b}]}},delete:true){id} ${del}}`)
  }
})

test('标签集合只在实际改变后记录一次，冲突和回滚不留活动', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const edit = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const result = await edit(
    'mutation{products(insert:{name:"标签审计",price:12,category:{connect:3}}){id}}',
  )
  const id = result.data.products[0].id
  const change = (before: string, after: string) =>
    `setProductTags(changes:[{id:${id},expectedIds:[${before}],ids:[${after}]}])`
  const history = `{events(where:{collection:{eq:"products"},itemId:{eq:${eventItemId(id)}},event:{eq:"UPDATE"}},orderBy:{id:asc}){actor changes{field before after}}}`
  const visible = async () => (await graphql(p, env.CMS_PUBLISHER_TOKEN!, history)).data.events
  const stored = () =>
    sql(
      `select count(*) from app_events where collection='products' and item_id=${id} and event='UPDATE'`,
    )
  const expected = (before: string, after: string) => ({
    actor: 'editor',
    changes: [{ field: 'tags', before, after }],
  })
  const rules: string[] = []
  try {
    expect((await edit(`mutation{${change('', '2,1,1')}}`)).data.setProductTags).toBe(2)
    expect((await edit(`mutation{${change('2,1', '1,2')}}`)).data.setProductTags).toBe(2)
    expect((await edit(`mutation{${change('2', '')}}`)).errors).toBeTruthy()
    expect(
      (await edit(`mutation{a:${change('1,2', '')} b:${change('', '3')}}`)).errors,
    ).toBeTruthy()
    expect(stored()).toBe('1')
    expect(sql(`select count(*) from app_product_tags where product_id=${id}`)).toBe('2')
    expect((await edit(`mutation{${change('1,2', '2')}}`)).data.setProductTags).toBe(1)
    expect(stored()).toBe('2')
    expect(await visible()).toEqual([expected('[]', '["1","2"]'), expected('["1","2"]', '["2"]')])
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '标签审计' }).first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    await expect(panel).toContainText('标签编号')
    await expect(panel).toContainText('["1","2"]')
    const deny = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"tags",operation:"access"}){id}}',
    )
    rules.push(deny.data.restrictions[0].id)
    await expect(panel).toContainText('没有可查看的变更')
    expect(
      (await graphql(p, env.CMS_PUBLISHER_TOKEN!, '{events(where:{label:{eq:"标签审计"}}){id}}'))
        .errors,
    ).toBeTruthy()
    expect((await visible()).map((e: any) => e.changes)).toEqual([[], []])
    const restrict = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"scope",category:{connect:2}}){id}}',
    )
    rules.push(restrict.data.restrictions[0].id)
    expect(await visible()).toEqual([])
    expect((await admin(history)).data.events).toHaveLength(2)
  } finally {
    for (const rule of rules) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})
test('活动详情撤销标签变更，保留并发编辑并记录恢复人', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const edit = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, doc)
  const result = await edit(
    'mutation{products(insert:{name:"恢复标签",price:12,category:{connect:3}}){id}}',
  )
  const id = result.data.products[0].id
  const replace = async (ids: string) => {
    const r = await edit(`mutation{setProductTags(changes:[{id:${id},ids:[${ids}]}])}`)
    expect(r.errors).toBeUndefined()
  }
  const stored = () =>
    sql(
      `select count(*) from app_events where collection='products' and item_id=${id} and event='UPDATE'`,
    )
  const tags = () =>
    sql(`select coalesce(sum(tag_id),0) from app_product_tags where product_id=${id}`)
  const panel = p.getByRole('region', { name: '字段变更' })
  const undo = panel.getByRole('button', { name: '撤销标签变更' })
  const confirm = panel.getByRole('button', { name: '确认恢复' })
  const open = () => p.getByRole('row').filter({ hasText: '恢复标签' }).first().click()
  let rule
  try {
    await replace('1,2')
    await replace('2')
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await open()
    await expect(undo).toBeVisible()
    await undo.click()
    await panel.getByRole('button', { name: '取消' }).click()
    expect(stored()).toBe('2')
    await undo.click()
    await replace('1')
    await confirm.click()
    await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
    expect(stored()).toBe('3')
    expect(tags()).toBe('1')
    await button(p, '关闭').click()
    await expect(p.getByRole('row').filter({ hasText: '恢复标签' })).toHaveCount(4)
    await expect(panel).toBeHidden()
    await open()
    await expect(panel).toContainText('["1"]')
    await undo.click()
    const deny = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"update"}){id}}',
    )
    rule = deny.data.restrictions[0].id
    await confirm.click()
    await expect(p.getByText('无权执行此操作。')).toBeVisible()
    expect(stored()).toBe('3')
    expect(tags()).toBe('1')
    await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    rule = undefined
    await undo.click()
    await confirm.click()
    await expect(panel).toBeHidden()
    expect(tags()).toBe('2')
    expect(stored()).toBe('4')
    const latest = await admin(
      `{events(where:{collection:{eq:"products"},itemId:{eq:${eventItemId(id)}}},orderBy:{id:desc},limit:1){actor changes{field before after}}}`,
    )
    expect(latest.data.events).toEqual([
      {
        actor: 'publisher',
        changes: [{ field: 'tags', before: '["1"]', after: '["2"]' }],
      },
    ])
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('恢复时已删除的标签不能重新关联，清空操作可撤销', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const result = await admin(
    'mutation{products(insert:{name:"清空标签",price:8}){id} tags(insert:{name:"待删除的标签"}){id}}',
  )
  const id = result.data.products[0].id
  const tag = result.data.tags[0].id
  const set = (ids: string) => admin(`mutation{setProductTags(changes:[{id:${id},ids:[${ids}]}])}`)
  const panel = p.getByRole('region', { name: '字段变更' })
  const open = async (count: number) => {
    const rows = p.getByRole('row').filter({ hasText: '清空标签' })
    await expect(rows).toHaveCount(count)
    await rows.first().click()
    await panel.getByRole('button', { name: '撤销标签变更' }).click()
  }
  const confirm = panel.getByRole('button', { name: '确认恢复' })
  const stored = () => sql(`select count(*) from app_product_tags where product_id=${id}`)
  const remove = () => admin(`mutation{tags(id:${tag},delete:true){id}}`)
  let removed = false
  try {
    expect((await set(tag)).data.setProductTags).toBe(1)
    expect((await set('')).data.setProductTags).toBe(0)
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await open(3)
    await confirm.click()
    await expect(panel).toBeHidden()
    expect(stored()).toBe('1')
    expect((await set('')).data.setProductTags).toBe(0)
    await open(5)
    expect((await remove()).errors).toBeUndefined()
    removed = true
    await confirm.click()
    await expect(p.getByRole('alert').filter({ hasText: '关联记录不可用' })).toBeVisible()
    expect(stored()).toBe('0')
    expect(
      sql(`select count(*) from app_events where collection='products' and item_id=${id}`),
    ).toBe('5')
  } finally {
    if (!removed) await remove()
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('撤销商品变更同时恢复分类和规格，保留其他会话未冲突的修改', async ({ page: p }) => {
  const edit = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const created = await edit(
    'mutation{products(insert:{name:"还原规格",price:10,stock:5,category:{connect:3},specs:{material:"",recyclable:null}}){id}}',
  )
  const id = created.data.products[0].id
  const update = async (patch: string) => {
    const r = await edit(`mutation{products(id:${id},update:{${patch}}){id}}`)
    expect(r.errors).toBeUndefined()
  }
  const specs = () => JSON.parse(sql('select specs from app_products where id=' + id))
  const stored = () => sql('select price,category_id,stock from app_products where id=' + id)
  const count = () =>
    sql(`select count(*) from app_events where collection='products' and item_id=${id}`)
  let rule
  try {
    await update(
      'price:20,category:{connect:2},mergeSpecs:{weightGrams:180,material:"纸",recyclable:false}',
    )
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '还原规格' }).first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    const undo = panel.getByRole('button', { name: '撤销商品变更' })
    const confirm = panel.getByRole('button', { name: '确认恢复' })
    await expect(panel).toContainText('未设置')
    await expect(panel).toContainText('空字符串')
    await expect(panel).toContainText('null')
    await undo.click()
    const deny = await admin(
      'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"access",fieldName:"price"}){id}}',
    )
    rule = deny.data.restrictions[0].id
    await expect(confirm).toBeHidden()
    await expect(undo).toBeHidden()
    await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    rule = undefined
    await undo.click()
    await update('stock:7,mergeSpecs:{weightGrams:190}')
    await confirm.click()
    await expect(p.getByRole('alert').filter({ hasText: '记录已变更或不可用' })).toBeVisible()
    expect(count()).toBe('3')
    expect(stored()).toBe('20|2|7')
    expect(specs()).toMatchObject({ weight_grams: 190, material: '纸' })
    await update('mergeSpecs:{weightGrams:180}')
    await undo.click()
    const sent = p.waitForRequest(
      (r) =>
        r.resourceType() === 'fetch' &&
        !!r.postDataJSON()?.variables?.changes?.[0]?.patch?.mergeSpecs,
    )
    await confirm.click()
    const { patch: data, expected: where } = (await sent).postDataJSON().variables.changes[0]
    expect(data).toMatchObject({
      price: 10,
      category: { connect: expect.anything() },
      mergeSpecs: {
        removeKeys: ['weightGrams'],
        material: '',
        recyclable: null,
      },
    })
    expect(where.specs.weightGrams).toEqual({ eq: 180 })
    await expect(panel).toBeHidden()
    expect(stored()).toBe('10|3|7')
    expect(specs()).toEqual({ material: '', recyclable: null })
    expect(count()).toBe('5')
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('撤销规格变更区分缺键和 JSON null，冲突不覆盖价格', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const result = await admin(
    'mutation{products(insert:{name:"键存在性",price:7,specs:{material:null}}){id}}',
  )
  const id = result.data.products[0].id
  const update = async (patch: string) => {
    const r = await admin(`mutation{products(id:${id},update:{${patch}}){id}}`)
    expect(r.errors).toBeUndefined()
  }
  const stored = () => JSON.parse(sql(`select specs from app_products where id=${id}`))
  const panel = p.getByRole('region', { name: '字段变更' })
  const undo = async () => {
    await panel.getByRole('button', { name: '撤销商品变更' }).click()
    await panel.getByRole('button', { name: '确认恢复' }).click()
  }
  try {
    await update('price:8,mergeSpecs:{removeKeys:[material],weightGrams:null}')
    expect(stored()).toEqual({ weight_grams: null })
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '键存在性' }).first().click()
    await expect(panel.getByText('未设置', { exact: true })).toHaveCount(2)
    await expect(panel.getByText('null', { exact: true })).toHaveCount(2)
    for (const patch of ['material:null', 'removeKeys:[material,weightGrams]']) {
      await update(`mergeSpecs:{${patch}}`)
      await undo()
      await expect(p.getByRole('alert').filter({ hasText: '记录已变更或不可用' })).toBeVisible()
      expect(sql(`select price from app_products where id=${id}`)).toBe('8')
    }
    await update('mergeSpecs:{weightGrams:null,recyclable:true}')
    await undo()
    await expect(panel).toBeHidden()
    expect(stored()).toEqual({ material: null, recyclable: true })
    expect(sql(`select price from app_products where id=${id}`)).toBe('7')
  } finally {
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('同一突变的商品和标签一起恢复，任一冲突回滚全部写入和活动', async ({ page: p }) => {
  const edit = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const created = await edit(
    'mutation{products(insert:{name:"批次恢复",price:10,category:{connect:3}}){id}}',
  )
  const id = created.data.products[0].id
  const events = `from app_events where collection='products' and item_id=${id} and event='UPDATE'`
  const state = () =>
    sql(
      `select price,category_id,(select count(*) from app_product_tags where product_id=${id}),(select count(*) ${events}) from app_products where id=${id}`,
    )
  const tags = (ids: string) => `setProductTags(changes:[{id:${id},ids:[${ids}]}])`
  const price = (value: number) =>
    `products(id:${id},update:{price:${value},category:{connect:2}}){id}`
  const write = async (fields: string) =>
    expect((await edit(`mutation{${fields}}`)).errors).toBeUndefined()
  try {
    await write(price(20) + tags('1,2'))
    expect(sql(`select count(*),count(distinct operation_id) ${events}`)).toBe('2|1')
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '批次恢复' }).first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    const restore = async () => {
      await panel.getByRole('button', { name: '撤销商品和标签变更' }).click()
      await panel.getByRole('button', { name: '确认恢复' }).click()
    }
    await expect(panel).toContainText('标签编号')
    await expect(panel).toContainText('20')
    await write(tags('1'))
    await restore()
    await expect(p.getByRole('alert').filter({ hasText: '关联记录已变更' })).toBeVisible()
    expect(state()).toBe('20|2|1|3')
    await write(tags('1,2') + price(21))
    await restore()
    await expect(p.getByRole('alert').filter({ hasText: '记录已变更或不可用' })).toBeVisible()
    expect(state()).toBe('21|2|2|5')
    await write(price(20))
    await restore()
    await expect(panel).toBeHidden()
    expect(state()).toBe('10|3|0|8')
    expect(
      sql(`select count(*),count(distinct operation_id) ${events} and actor='publisher'`),
    ).toBe('2|1')
    await write([31, 32, 33, 34].map((v) => `p${v}:${price(v)}`).join(' '))
    await p.reload()
    await p.getByRole('row').filter({ hasText: '批次恢复' }).first().click()
    await expect(panel).toContainText('34')
    await expect(panel).not.toContainText('33')
    await panel.getByRole('button', { name: '撤销商品变更' }).click()
    await panel.getByRole('button', { name: '确认恢复' }).click()
    await expect(panel).toBeHidden()
    expect(state()).toBe('10|3|0|13')
  } finally {
    await graphql(p, env.CMS_ADMIN_TOKEN!, `mutation{products(id:${id},delete:true){id}}`)
  }
})

test('重复修改按首尾值恢复，忽略已回到原值的库存并区分缺键和 null', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const id = (
    await admin(
      'mutation{products(insert:{name:"多次回退",price:5,stock:7,specs:{material:null}}){id}}',
    )
  ).data.products[0].id
  const patch = (value: string) => `products(id:${id},update:{${value}}){id}`
  const tags = (value: string) => `setProductTags(changes:[{id:${id},ids:[${value}]}])`
  const write = async (fields: string) =>
    expect((await admin(`mutation{${fields}}`)).errors).toBeUndefined()
  const panel = p.getByRole('region', { name: '字段变更' })
  const rows = p.getByRole('row').filter({ hasText: '多次回退' })
  const count = () => sql(`select count(*) from app_product_tags where product_id=${id}`)
  try {
    await write(`a:${tags('1')} b:${patch('stock:9,price:10,mergeSpecs:{weightGrams:99,material:"纸"}')}
      c:${patch('stock:7,price:15,mergeSpecs:{weightGrams:null,removeKeys:[material]}')} d:${tags('2')}`)
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await rows.nth(2).click()
    await expect(panel).toContainText('已合并')
    await expect(panel).not.toContainText('库存')
    await expect(panel.getByText('未设置', { exact: true })).toHaveCount(2)
    await expect(panel.getByText('null', { exact: true })).toHaveCount(2)
    await expect(panel).toContainText('["2"]')
    await expect(panel).not.toContainText('["1"]')
    await write(patch('stock:18'))
    await panel.getByRole('button', { name: '撤销商品和标签变更' }).click()
    await panel.getByRole('button', { name: '确认恢复' }).click()
    await expect(panel).toBeHidden()
    expect(sql(`select price,stock from app_products where id=${id}`)).toBe('5|18')
    expect(JSON.parse(sql(`select specs from app_products where id=${id}`))).toEqual({
      material: null,
    })
    expect(count()).toBe('0')
    await write(`a:${tags('2')} b:${patch('price:20')} c:${tags('')} d:${patch('price:5')}`)
    await p.reload()
    await rows.first().click()
    await expect(panel).toContainText('操作前后值相同')
    await expect(panel.getByRole('button')).toHaveCount(0)
    expect(count()).toBe('0')
  } finally {
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('重复修改中移出授权分类的活动不可部分恢复', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const publisher = (q: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, q)
  const id = (
    await admin('mutation{products(insert:{name:"范围回退",price:5,category:{connect:3}}){id}}')
  ).data.products[0].id
  const update = (value: string) => `products(id:${id},update:{${value}}){id}`
  const events = `{events(where:{collection:{eq:"products"},itemId:{eq:${eventItemId(id)}},event:{eq:"UPDATE"}},orderBy:{id:asc}){id operationVisible}}`
  let rule
  try {
    expect(
      (await admin(`mutation{a:${update('price:10')} b:${update('category:{connect:2}')}}`)).errors,
    ).toBeUndefined()
    expect((await admin(`mutation{${update('category:{connect:3}')}}`)).errors).toBeUndefined()
    const all = (await admin(events)).data.events
    expect(all.map((e: any) => e.operationVisible)).toEqual([true, true, true])
    rule = (
      await admin(
        'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"scope",category:{connect:3}}){id}}',
      )
    ).data.restrictions[0].id
    expect((await publisher(events)).data.events).toEqual([
      { ...all[0], operationVisible: false },
      all[2],
    ])
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '范围回退' }).nth(1).click()
    const panel = p.getByRole('region', { name: '字段变更' })
    await expect(panel).toContainText('10')
    await expect(panel.getByRole('button')).toHaveCount(0)
    await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    rule = undefined
    await expect(panel).toContainText('已合并')
    // Column writability comes from the workspace schema loaded on entry.
    await p.reload()
    await expect(panel.getByRole('button', { name: '撤销商品变更' })).toBeVisible()
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(id:${id},delete:true){id}}`)
  }
})

test('跨商品恢复合并字段和标签，任一商品或最后一组标签冲突时全部回滚', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const run = async (fields: string) => {
    const result = await admin(`mutation{${fields}}`)
    expect(result.errors).toBeUndefined()
    return result.data
  }
  const created = await run(
    'products(insert:[{name:"整批甲",price:10,stock:8,category:{connect:3}},{name:"整批乙",price:25,stock:9,category:{connect:2}}]){id}',
  )
  const [a, b] = created.products.map((r: { id: string }) => r.id)
  const tags = (id: string, ids: string) => `setProductTags(changes:[{id:${id},ids:[${ids}]}])`
  const price = (value: number) => `products(id:${b},update:{price:${value}}){id}`
  const state = () =>
    sql(`select p.price,p.stock,(select coalesce(sum(tag_id),0) from app_product_tags where product_id=p.id)
    from app_products p where p.id in (${a},${b}) order by p.id`)
  const history = `from app_events where collection='products' and item_id in (${a},${b}) and actor='publisher'`
  const panel = p.getByRole('region', { name: '字段变更' })
  const restore = async () => {
    await panel.getByRole('button', { name: '撤销 2 件商品的变更' }).click()
    await panel.getByRole('button', { name: '确认恢复' }).click()
  }
  try {
    await run(`first:products(id:${a},update:{stock:12,mergeSpecs:{weightGrams:7}}){id}
      second:${price(40)} third:${tags(a, '1')} fourth:${tags(b, '2')}`)
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '整批乙' }).first().click()
    await expect(panel.getByRole('heading', { name: '商品 #' + a, exact: true })).toBeVisible()
    await expect(panel.getByRole('heading', { name: '商品 #' + b, exact: true })).toBeVisible()
    await run(price(41))
    await restore()
    await expect(p.getByRole('alert').filter({ hasText: '记录已变更或不可用' })).toBeVisible()
    expect(state()).toBe('10|12|1\n41|9|2')
    await run(price(40) + tags(b, '1,2'))
    await restore()
    await expect(p.getByRole('alert').filter({ hasText: '关联记录已变更' })).toBeVisible()
    expect(state()).toBe('10|12|1\n40|9|3')
    expect(sql('select count(*) ' + history)).toBe('0')
    await run(tags(b, '2') + ` products(id:${a},update:{price:17}){id}`)
    const sent = p.waitForRequest(
      (r) => r.resourceType() === 'fetch' && r.postDataJSON()?.variables?.changes?.length === 2,
    )
    await restore()
    const { query, variables } = (await sent).postDataJSON()
    expect(query.match(/products\(changes:/g)).toHaveLength(1)
    expect(query.match(/setProductTags\(changes:/g)).toHaveLength(1)
    expect(variables.members1).toEqual([
      { id: a, ids: [], expectedIds: ['1'] },
      { id: b, ids: [], expectedIds: ['2'] },
    ])
    expect(variables.changes.map((r: { patch: unknown }) => r.patch)).toEqual([
      { stock: 8, mergeSpecs: { removeKeys: ['weightGrams'] } },
      { price: 25 },
    ])
    await expect(panel).toBeHidden()
    expect(state()).toBe('17|8|0\n25|9|0')
    expect(sql('select count(*),count(distinct operation_id) ' + history)).toBe('4|1')
    expect(JSON.parse(sql(`select specs from app_products where id=${a}`))).toEqual({})
  } finally {
    await admin(`mutation{products(where:{id:{in:[${a},${b}]}},delete:true){id}}`)
  }
})

test('跨商品恢复在其他商品被权限隐藏或删除时取消确认并禁止部分撤销', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const created = await admin(
    'mutation{products(insert:[{name:"范围整批甲",price:10,category:{connect:3}},{name:"范围整批乙",price:15,category:{connect:2}}]){id}}',
  )
  const [a, b] = created.data.products.map((r: { id: string }) => r.id)
  let rule
  try {
    const updated = await admin(
      `mutation{products(changes:[{id:${a},patch:{price:21}},{id:${b},patch:{price:32}}]){id}}`,
    )
    expect(updated.errors).toBeUndefined()
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    await p.getByRole('row').filter({ hasText: '范围整批甲' }).first().click()
    const panel = p.getByRole('region', { name: '字段变更' })
    const undo = panel.getByRole('button', { name: '撤销 2 件商品的变更' })
    await undo.click()
    rule = (
      await admin(
        'mutation{restrictions(insert:{role:"publisher",collection:"products",operation:"scope",category:{connect:3}}){id}}',
      )
    ).data.restrictions[0].id
    await expect(panel).not.toContainText('32')
    await expect(panel).toContainText('21')
    await expect(panel.getByRole('button')).toHaveCount(0)
    await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    rule = undefined
    await undo.click()
    await admin(`mutation{products(id:${b},delete:true){id}}`)
    await expect(panel.getByRole('button')).toHaveCount(0)
    await expect(panel).toContainText('21')
    expect(sql(`select price from app_products where id=${a}`)).toBe('21')
  } finally {
    if (rule) await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    await admin(`mutation{products(where:{id:{in:[${a},${b}]}},delete:true){id}}`)
  }
})

test('活动记录绑定真实操作者，来源地址仅管理员可读', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const publisher = (query: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, query)
  expect(schema.getQueryType()!.getFields().actor).toBeUndefined()
  const res = await p.request.post('/graphql', {
    headers: {
      Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN!,
      'X-Forwarded-For': '192.0.2.10',
      'User-Agent': 'TestBrowser/1.0',
      Origin: 'https://desk.example.org',
    },
    data: {
      query: 'mutation{products(insert:{name:"审计手记",price:12}){id}}',
    },
  })
  const id = (await res.json()).data.products[0].id
  const history = (fields: string) =>
    `{events(where:{collection:{eq:"products"},itemId:{eq:${eventItemId(id)}}},orderBy:{id:asc}){${fields}}}`
  expect(validate(schema, parse(history('actor ip event')))).toEqual([])
  const client = await admin(history('userAgent origin'))
  expect(client.data.events).toEqual([
    { userAgent: 'TestBrowser/1.0', origin: 'https://desk.example.org' },
  ])
  for (const field of ['userAgent', 'origin']) {
    for (const q of [
      history(field),
      `{events(orderBy:{${field}:asc}){id}}`,
      `{events(where:{${field}:{eq:"x"}}){countRows}}`,
    ])
      expect((await publisher(q)).errors?.length).toBeGreaterThan(0)
  }
  expect((await publisher(history('actor'))).data.events).toEqual([{ actor: 'editor' }])
  for (const query of [
    history('origin:ip'),
    '{events(orderBy:{ip:asc}){id}}',
    '{events(where:{ip:{eq:"127.0.0.1"}}){countRows}}',
  ])
    expect((await publisher(query)).errors?.length).toBeGreaterThan(0)
  await login(p, env.CMS_PUBLISHER_TOKEN)
  await p.getByRole('link', { name: '活动记录' }).click()
  const table = p.getByRole('table')
  await expect(table.getByRole('row').filter({ hasText: '审计手记' }).first()).toContainText(
    'editor',
  )
  await expect(table.getByText('来源地址')).toHaveCount(0)
  expect(
    (await publisher(`mutation{products(id:${id},update:{price:13}){id}}`)).errors,
  ).toBeUndefined()
  sql(`update app_products set price=14 where id=${id}`)
  expect((await admin(`mutation{products(id:${id},delete:true){id}}`)).errors).toBeUndefined()
  expect((await admin(history('actor ip event'))).data.events).toEqual([
    { actor: 'editor', ip: '127.0.0.1', event: 'INSERT' },
    { actor: 'publisher', ip: '127.0.0.1', event: 'UPDATE' },
    { actor: null, ip: null, event: 'UPDATE' },
    { actor: 'admin', ip: '127.0.0.1', event: 'DELETE' },
  ])
  expect((await admin(history('userAgent origin'))).data.events[2]).toEqual({
    userAgent: null,
    origin: null,
  })
  expect(sql('select count(*) from app_actor')).toBe('0')
  expect(
    sql(
      `select actor from app_events where collection='products' and item_id=${id} and event='DELETE'`,
    ),
  ).toBe('admin')
})
test('跨集合活动记录的多态导航、订阅、权限与事务回滚', async ({ page: p }) => {
  const as = (token: string, doc: string) => graphql(p, token, doc)
  const edit = (doc: string) => as(env.CMS_EDITOR_TOKEN!, doc)
  const events = `{events(orderBy:{id:desc},limit:2){collection item{__typename ...on Products{name} ...on Articles{title}}}}`
  expect((await edit(events)).errors).toBeTruthy()
  expect(schema.getMutationType()!.getFields().events).toBeUndefined()
  const result = await edit(
    'mutation{news:articles(insert:{title:"记录手记"}){id} goods:products(insert:{name:"日志手袋",price:75}){id}}',
  )
  expect(result.errors).toBeUndefined()
  const article = result.data.news[0].id,
    product = result.data.goods[0].id
  const other = await as(
    env.CMS_OTHER_TOKEN!,
    'mutation{products(insert:{name:"另一租户日志",price:1}){id}}',
  )
  expect(other.errors).toBeUndefined()
  const foreign = other.data.products[0].id
  const foreignLog = sql(
    `select id from app_events where tenant_id='B' and collection='products' and item_id=${foreign} and event='INSERT'`,
  )
  expect(foreignLog).toMatch(/^\d+$/)
  expect(
    (await as(env.CMS_PUBLISHER_TOKEN!, `{events(id:${foreignLog}){label}}`)).data.events,
  ).toEqual([])
  expect(
    (await as(env.CMS_OTHER_TOKEN!, `mutation{products(id:${foreign},delete:true){id}}`)).errors,
  ).toBeUndefined()
  expect((await as(env.CMS_PUBLISHER_TOKEN!, events)).data.events).toEqual([
    {
      collection: 'products',
      item: { __typename: 'Products', name: '日志手袋' },
    },
    {
      collection: 'articles',
      item: { __typename: 'Articles', title: '记录手记' },
    },
  ])
  const count = () =>
    sql(
      `select count(*) from app_events where tenant_id='A' and collection='products' and item_id=${product} and label like '日志%'`,
    )
  expect(count()).toBe('1')
  expect(
    (
      await edit(
        `mutation{a:products(id:${product},update:{name:"日志回滚"}){id} b:products(id:${product},update:{stock:-1}){id}}`,
      )
    ).errors,
  ).toBeTruthy()
  expect(count()).toBe('1')
  await login(p, env.CMS_PUBLISHER_TOKEN)
  await p.getByRole('link', { name: '活动记录' }).click()
  const table = p.getByRole('table')
  await expect(table.getByRole('link', { name: '记录手记' })).toBeVisible()
  await table.getByRole('link', { name: '日志手袋' }).click()
  await expect(p).toHaveURL(new RegExp('/products/' + product + '$'))
  await p.goBack()
  await expect(table.getByRole('link', { name: '日志手袋' })).toBeVisible()
  expect(
    (await edit(`mutation{products(id:${product},update:{name:"日志新名称"}){id}}`)).errors,
  ).toBeUndefined()
  await expect(table.getByRole('link', { name: '日志新名称' })).toHaveCount(2)
  expect(count()).toBe('2')
  expect(
    (
      await edit(
        `mutation{products(id:${product},delete:true){id} articles(id:${article},delete:true){id}}`,
      )
    ).errors,
  ).toBeUndefined()
  await expect(table.getByText('日志新名称', { exact: true })).toHaveCount(2)
  await expect(table.getByRole('link', { name: '日志新名称' })).toHaveCount(0)
  await expect(table.getByText('记录不可用').first()).toBeVisible()
  expect(count()).toBe('3')
  await button(p, 'English').click()
  await expect(table.getByText('Item unavailable').first()).toBeVisible()
})
test('媒体标签数组保存、交集筛选与清空', async ({ page: p }) => {
  await login(p)
  const id = await addAsset(
    p,
    env.CMS_EDITOR_TOKEN!,
    '标签测试',
    await p.locator('.brand').screenshot(),
  )
  await p.getByRole('link', { name: '媒体库' }).click()
  const card = p.locator('article').filter({ hasText: '标签测试' })
  await card.click()
  const tags = p.getByPlaceholder('输入后按回车添加')
  for (const tag of ['春季', '新品']) {
    await tags.fill(tag)
    await tags.press('Enter')
  }
  await button(p, '保存').click()
  const stored = () =>
    JSON.parse(
      sql(
        'select ' +
          (env.CMS_TEST_DRIVER === 'pgx' ? 'array_to_json(tags)' : 'tags') +
          ' from app_assets where id=' +
          id,
      ),
    )
  await expect.poll(stored).toEqual(['春季', '新品'])
  await button(p, '筛选').click()
  await button(p, '添加条件').click()
  await p.locator('.rule select').first().selectOption('tags')
  await tags.fill('新品')
  await tags.press('Enter')
  await button(p, '完成').click()
  await expect(p.locator('article')).toHaveCount(1)
  await card.click()
  await expect(p.locator('form')).toContainText('春季')
  await tags.focus()
  for (let i = 0; i < 4; i++) await tags.press('Backspace')
  await button(p, '保存').click()
  await expect.poll(stored).toEqual([])
  await expect(card).toHaveCount(0)
})
test('标签搜索按自省选用全文匹配或子串，计数与列表一致', async ({ page: p }) => {
  await login(p)
  const full = env.CMS_TEST_DRIVER !== 'mysql'
  const rows = Array.from(
    { length: 11 },
    (_, i) => `{id:${300 + i},name:"Green Tea ${i}${i === 3 ? ' Green Tea Green Tea' : ''}"}`,
  ).join(',')
  const result = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{tags(insert:[${rows}]){id}}`)
  expect(result.data.tags).toHaveLength(11)
  await p.getByRole('link', { name: '标签', exact: true }).click()
  const query = full ? 'tea green' : 'Green Tea'
  await p.getByPlaceholder(full ? '全文搜索 标签' : '搜索 标签').fill(query)
  await expect(p.locator('tbody tr')).toHaveCount(10)
  await expect(p.getByText('共 11 条', { exact: true })).toBeVisible()
  await expect(p.locator('tbody tr').first()).toContainText('Green Tea')
  const marks = p.locator('tbody tr').first().locator('mark')
  if (full) await expect(marks).toHaveText(['Green', 'Tea'])
  else await expect(marks).toHaveCount(0)
  await button(p, '下一页').click()
  await expect(p.locator('tbody tr')).toHaveCount(1)
  expect(sql("select count(*) from app_tags where tenant_id='A' and name like 'Green Tea%'")).toBe(
    '11',
  )
  await button(p, '筛选').click()
  const sort = p.getByLabel('排序字段')
  await expect(sort.locator('option[value="searchRank"]')).toHaveCount(full ? 1 : 0)
  if (!full) return
  await sort.selectOption('searchRank')
  await button(p, '完成').click()
  const best = sql(
    env.CMS_TEST_DRIVER === 'pgx'
      ? "SELECT name FROM app_tags WHERE tenant_id='A' ORDER BY ts_rank(to_tsvector('simple',name),plainto_tsquery('simple','tea green')) DESC,id LIMIT 1"
      : "SELECT t.name FROM app_tags_search JOIN app_tags t ON t.id=app_tags_search.rowid WHERE app_tags_search MATCH 'tea AND green' AND t.tenant_id='A' ORDER BY bm25(app_tags_search),t.id LIMIT 1",
  )
  const [example] = guide(schema, 'operations', 1, (name: string) => name === 'HighlightTags')
  const highlighted = await graphql(p, env.CMS_EDITOR_TOKEN!, {
    query: example.loc.source.body,
    variables: { q: query },
  })
  expect(highlighted.errors).toBeUndefined()
  expect(highlighted.data.tags).toHaveLength(10)
  expect(highlighted.data.tags[0]).toEqual({
    id: '303',
    name: best,
    searchHeadlineName: best.replace(/Green|Tea/g, '<b>$&</b>'),
  })
  expect(best).toContain('Green Tea 3')
  await expect(p.locator('tbody tr').first()).toContainText(best)
  await openViews(p)
  await p.getByPlaceholder('视图名称').fill('按相关度')
  await button(p, '保存当前视图').click()
  const input = p.getByPlaceholder('全文搜索 标签')
  await input.clear()
  await expect(p.locator('tbody tr').first()).toContainText('Green Tea 10')
  await expect(marks).toHaveCount(0)
  await openViews(p)
  await button(p, '按相关度').click()
  await expect(input).toHaveValue(query)
  await expect(p.locator('tbody tr').first()).toContainText(best)
})

test('媒体库配额隔离、并发争用、回滚与删除释放', async ({ page: p }) => {
  await login(p)
  const run = (query: Operation, token = env.CMS_EDITOR_TOKEN!) => graphql(p, token, query)
  const usage = (tenant: string) =>
    Number(sql(`SELECT COALESCE(SUM(file_size),0) FROM app_assets WHERE tenant_id='${tenant}'`))
  const used = usage('A')
  const limit = Number(sql("SELECT limit_bytes FROM app_storage WHERE tenant_id='A'"))
  const setLimit = (n: number) => sql(`UPDATE app_storage SET limit_bytes=${n} WHERE tenant_id='A'`)
  const data = ['first123', 'other123', 'tiny'].map((v) => Buffer.from(v))
  const hashes = data.map((buf) => createHash('sha256').update(buf).digest('hex'))
  const status = (i: number) => `{uploadStatus(sha256:"${hashes[i]}"){usedBytes limitBytes offset}}`
  const save = (i: number) =>
    `mutation{assets(insert:{name:"quota${i}",fileData:"${hashes[i]}"}){id}}`
  const check = async (size: number) => {
    expect(usage('A')).toBe(used + size)
    expect((await run(status(0))).data.uploadStatus).toMatchObject({
      usedBytes: used + size,
      limitBytes: used + 8,
    })
  }
  setLimit(used + 8)
  try {
    expect((await run(status(0), env.CMS_READER_TOKEN!)).errors).toBeTruthy()
    expect((await run(status(0), env.CMS_OTHER_TOKEN!)).data.uploadStatus).toMatchObject({
      usedBytes: usage('B'),
      limitBytes: limit,
    })
    for (const buf of data) expect((await run(uploadDoc(buf))).data.uploadChunk).toBe(buf.length)
    const race = await Promise.all([run(save(0)), run(save(1))])
    expect(race.filter((r) => r.errors)).toHaveLength(1)
    const lost = race.findIndex((r) => r.errors)
    const id = race[1 - lost].data.assets[0].id
    await check(8)
    expect((await run(status(lost))).data.uploadStatus.offset).toBe(8)
    await p.getByRole('link', { name: '媒体库' }).click()
    await button(p, '新增').click()
    await p.getByLabel('名称').fill('空间不足')
    await p.locator('input[data-asset]').setInputFiles({
      name: 'limit.txt',
      mimeType: 'text/plain',
      buffer: Buffer.from('over'),
    })
    await button(p, '保存').click()
    await expect(p.getByText('媒体库存储空间不足，请删除文件后重试。')).toBeVisible()
    const replace = (i: number) => `mutation{assets(id:${id},update:{fileData:"${hashes[i]}"}){id}}`
    expect((await run(replace(2))).data.assets).toHaveLength(1)
    await check(4)
    expect((await run(save(lost))).errors).toBeTruthy()
    expect((await run(replace(lost))).data.assets).toHaveLength(1)
    await check(8)
    const remove = `assets(id:${id},delete:true){id}`
    expect(
      (await run(`mutation{${remove} products(id:1,update:{stock:-1}){id}}`)).errors,
    ).toBeTruthy()
    await check(8)
    expect((await run(`mutation{${remove}}`)).data.assets).toHaveLength(1)
    await check(0)
  } finally {
    setLimit(limit)
  }
})

test('批量上传按文件提交、同内容复用和移除失败项后继续', async ({ page: p }) => {
  await login(p)
  const created = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    'mutation{folders(insert:{name:"批量文件夹"}){id}}',
  )
  const folder = created.data.folders[0].id
  await p.getByRole('link', { name: '媒体库' }).click()
  await button(p, '批量上传').click()
  await p.getByRole('combobox', { name: '文件夹' }).selectOption({ label: '批量文件夹' })
  const text = {
    name: 'queue-one.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from('same content'),
  }
  await p
    .locator('input[multiple][type=file]')
    .setInputFiles([
      text,
      { ...text, name: 'empty.txt', buffer: Buffer.alloc(0) },
      { ...text, name: 'queue-two.txt' },
    ])
  await button(p, '开始上传').click()
  await expect(p.getByText('已保存 1 / 3')).toBeVisible()
  await button(p, '移除 empty.txt').click()
  await button(p, '开始上传').click()
  await expect(p.locator('dialog[open]')).toHaveCount(0)
  expect(
    sql(
      `SELECT name,filename_download,file_size FROM app_assets WHERE folder_id=${folder} ORDER BY id`,
    ),
  ).toBe('queue-one|queue-one.txt|12\nqueue-two|queue-two.txt|12')
  expect(sql("SELECT used_bytes FROM app_storage WHERE tenant_id='A'")).toBe(
    sql("SELECT SUM(file_size) FROM app_assets WHERE tenant_id='A'"),
  )
})

test('网址导入受来源和权限限制，支持跨片重试及原件核对', async ({ page: p }) => {
  const origin = env.CMS_IMPORT_ORIGINS!
  const raw = Buffer.from('source data\n'.repeat(35000))
  const url = origin + '/origin%20file.png'
  const hash = createHash('sha256').update(raw).digest('hex')
  const hits: string[] = []
  const source = createServer((req, res) => {
    if (req.headers.authorization || req.headers.cookie || req.method !== 'GET') hits.push('leaked')
    hits.push(req.url!)
    if (req.url === '/redirect') {
      res.writeHead(302, { Location: url })
      res.end()
      return
    }
    if (req.url === '/large') {
      res.writeHead(200)
      res.write(Buffer.alloc(fileLimit, 'a'))
      res.end('x')
      return
    }
    if (req.url === '/empty') {
      res.end()
      return
    }
    if (req.url === '/html') {
      res.end('<html><body>unsupported</body></html>')
      return
    }
    res.writeHead(200, { 'Content-Type': 'image/png' })
    res.end(raw)
  })
  source.listen(Number(new URL(origin).port), '127.0.0.1')
  await once(source, 'listening')
  try {
    const run = (op: Operation, token = env.CMS_EDITOR_TOKEN!) => graphql(p, token, op)
    const fetchFile = (url: string, token?: string) =>
      run(
        {
          query: 'mutation Import($url:String!){importFile(url:$url){sha256 size mimeType}}',
          variables: { url },
        },
        token,
      )
    const status = `{uploadStatus(sha256:"${hash}"){offset}}`
    expect((await fetchFile(url, env.CMS_READER_TOKEN!)).errors).toBeTruthy()
    for (const blocked of [
      'file:///tmp/example',
      url.replace('127.0.0.1', 'localhost'),
      url.replace('://', '://name@'),
      url + '#fragment',
    ]) {
      expect((await fetchFile(blocked)).errors).toBeTruthy()
    }
    expect(hits).toEqual([])
    for (const path of ['/redirect', '/large', '/empty', '/html']) {
      expect((await fetchFile(origin + path)).errors).toBeTruthy()
    }
    expect(hits).toEqual(['/redirect', '/large', '/empty', '/html'])
    const rollback = await run({
      query:
        'mutation Import($url:String!){importFile(url:$url){sha256} products(id:1,update:{stock:-1}){id}}',
      variables: { url },
    })
    expect(rollback.errors).toBeTruthy()
    expect((await run(status)).data.uploadStatus.offset).toBe(0)
    expect((await fetchFile(url)).data.importFile).toEqual({
      sha256: hash,
      size: raw.length,
      mimeType: 'text/plain',
    })
    expect((await run(status, env.CMS_OTHER_TOKEN!)).data.uploadStatus.offset).toBe(0)
    expect((await run(status, env.CMS_ADMIN_TOKEN!)).data.uploadStatus.offset).toBe(0)
    expect(
      sql(
        `select position_bytes from app_parts p join app_uploads u on u.upload_key=p.upload_key where u.total=${raw.length} order by position_bytes`,
      ),
    ).toBe([0, chunkSize, chunkSize * 2].join('\n'))
    await login(p)
    await p.getByRole('link', { name: '媒体库' }).click()
    await button(p, '新增').click()
    await button(p, '从网址导入').click()
    await p.getByLabel('文件网址').fill(url)
    await p.getByLabel('文件网址').blur()
    await expect(p.getByLabel('名称')).toHaveValue('origin file')
    await expect(p.getByLabel('下载文件名')).toHaveValue('origin file.png')
    await button(p, '保存').click()
    await expect(p.locator('dialog[open]')).toHaveCount(0)
    expect((await run(status)).data.uploadStatus.offset).toBe(0)
    const dataURL = 'data:text/plain;base64,' + raw.toString('base64')
    expect(
      sql("SELECT file_data FROM app_assets WHERE name='origin file'") === storedFile(dataURL),
    ).toBe(true)
    const result = await run(
      '{assets(where:{name:{eq:"origin file"}}){fileData fileSize mimeType}}',
      env.CMS_READER_TOKEN!,
    )
    expect(result.data.assets).toEqual([
      { fileData: dataURL, fileSize: raw.length, mimeType: 'text/plain' },
    ])
    expect(hits.slice(4)).toEqual(Array(3).fill('/origin%20file.png'))
  } finally {
    source.close()
    source.closeAllConnections()
  }
})

for (const size of [8, 50]) test(`${size} MiB 上传下载与替换只发送旧版本摘要`, async ({ page: p }, info) => {
  test.setTimeout(180000)
  await login(p)
  const changes: Record<string, any>[] = []
  const ranges: { offset: number; version: string }[] = []
  const reads: string[] = []
  let largest = 0,
    parts = 0
  p.on('request', (req) => {
    if (req.resourceType() !== 'fetch') return
    const { query, variables } = req.postDataJSON()
    largest = Math.max(largest, req.postDataBuffer()!.length)
    if (query.includes('mutation Change(')) changes.push(variables)
    if (query.includes('mutation Chunk(')) parts++
    if (query.includes('query AssetChunk(')) ranges.push(variables)
    if (query.includes('rows:assets(')) reads.push(query)
  })
  const name = 'large-source-' + size
  const raw = Buffer.alloc(size << 20, 'a')
  const path = info.outputPath(name + '.txt')
  writeFileSync(path, raw)
  await p.getByRole('link', { name: '媒体库' }).click()
  await button(p, '新增').click()
  const choose = p.locator('input[data-asset]')
  const large = info.outputPath('oversize.txt')
  writeFileSync(large, '')
  truncateSync(large, fileLimit + 1)
  await choose.setInputFiles(large)
  await expect(p.getByText('请选择不超过 50 MiB 的非空文件。')).toBeVisible()
  // Observe the browser API, not just the HTTP body: no whole-file data URL.
  const encoded: number[] = []
  await p.exposeFunction('recordSize', (n: number) => encoded.push(n))
  await p.evaluate(() => {
    const read = FileReader.prototype.readAsDataURL
    FileReader.prototype.readAsDataURL = function (blob: Blob) {
      void (window as any).recordSize(blob.size)
      return read.call(this, blob)
    }
  })
  await choose.setInputFiles(path)
  await expect(p.getByLabel('名称')).toHaveValue(name)
  await button(p, '保存').click()
  await p.getByRole('heading', { name, exact: true }).click({ timeout: 45000 })
  const checksum = createHash('sha256')
    .update('data:text/plain;base64,' + raw.toString('base64'))
    .digest('hex')
  expect(sql(`select file_version,file_size from app_assets where name='${name}'`)).toBe(
    checksum + '|' + raw.length,
  )
  expect(parts).toBe(Math.ceil(raw.length / chunkSize))
  expect(encoded.length).toBe(parts)
  expect(Math.max(...encoded)).toBe(chunkSize)
  expect(encoded.reduce((sum, n) => sum + n, 0)).toBe(raw.length)
  await expect(p.getByRole('link', { name: '下载文件', exact: true })).toBeVisible()
  expect(reads.some((q) => q.includes('query Detail('))).toBe(true)
  expect(reads.every((q) => !/\bfileData\b/.test(q))).toBe(true)
  expect(ranges).toHaveLength(0)
  const pending = p.waitForEvent('download', { timeout: 90000 })
  await p.getByRole('link', { name: '下载文件', exact: true }).click()
  expect(readFileSync(await (await pending).path()).equals(raw)).toBe(true)
  expect(ranges.map((r) => r.offset)).toEqual(Array.from({ length: Math.ceil(raw.length / (768 << 10)) }, (_, i) => i * (768 << 10)))
  expect(ranges.every((r) => r.version === checksum)).toBe(true)
  const next = Buffer.from('updated')
  await choose.setInputFiles({ mimeType: 'text/plain', name: 'new.txt', buffer: next })
  await expect(p.getByLabel('下载文件名')).toHaveValue('new.txt')
  await button(p, '保存').click()
  await expect(p.locator('dialog[open]')).toHaveCount(0)
  expect(changes.at(-1)!.where.fileVersion).toEqual({ eq: checksum })
  expect(changes.at(-1)!.where.fileData).toBeUndefined()
  expect(largest).toBeLessThan(1 << 20)
  expect(sql(`select file_size from app_assets where name='${name}'`)).toBe(String(next.length))
  const stale = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    `mutation{assets(where:{fileVersion:{eq:"${checksum}"}},update:{name:"stale"}){id}}`,
  )
  expect(stale.data.assets).toEqual([])
})

test('创建响应丢失后重试核对回执，相同内容允许主动另存', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  let inserts = 0,
    chunks = 0
  await p.route('**/graphql', async (route) => {
    const req = route.request()
    if (req.method() !== 'POST') return route.continue()
    const { query } = req.postDataJSON()
    if (query.includes('mutation Chunk(')) chunks++
    if (query.includes('mutation Change(') && query.includes('assets(insert:') && ++inserts === 1) {
      const result = await route.fetch()
      expect((await result.json()).data.rows).toHaveLength(1)
      return route.abort('connectionreset')
    }
    return route.continue()
  })
  for (const name of ['回执原件', '回执副本']) {
    await button(p, '新增').click()
    await p.getByLabel('名称').fill(name)
    await p.locator('input[data-asset]').setInputFiles({
      name: 'receipt.txt',
      mimeType: 'text/plain',
      buffer: Buffer.from('same bytes'),
    })
    await button(p, '保存').click()
    if (name === '回执原件') {
      await expect(p.getByText('未收到保存确认，请重试以核对结果。')).toBeVisible()
      await button(p, '保存').click()
    }
    await expect(p.getByRole('heading', { name })).toBeVisible()
  }
  expect([inserts, chunks]).toEqual([2, 2])
  const where = " from app_assets where name in ('回执原件','回执副本')"
  expect(sql('select count(*)' + where)).toBe('2')
  expect(sql('select count(distinct upload_id)' + where)).toBe('2')
  const id = sql("select id from app_assets where name='回执原件'")
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{assets(id:${id},update:{uploadId:"changed"}){id}}`,
      )
    ).errors,
  ).toBeTruthy()
  expect(sql('select length(upload_id) from app_assets where id=' + id)).toBe('36')
})

test('刷新后核对创建回执，断网可重查且不会再次上传', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  let checks = 0,
    inserts = 0,
    chunks = 0
  await p.route('**/graphql', async (route) => {
    const req = route.request()
    if (req.method() !== 'POST') return route.continue()
    const { query } = req.postDataJSON()
    if (query.includes('mutation Chunk(')) chunks++
    if (query.includes('query UploadReceipt(') && ++checks === 1)
      return route.abort('connectionreset')
    if (query.includes('mutation Change(') && query.includes('assets(insert:')) {
      inserts++
      const result = await route.fetch()
      expect((await result.json()).data.rows).toHaveLength(1)
      return route.abort('connectionreset')
    }
    return route.continue()
  })
  await button(p, '新增').click()
  await p.getByLabel('名称').fill('刷新核对')
  await p.locator('input[data-asset]').setInputFiles({
    name: 'receipt-refresh.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from('private bytes'),
  })
  await button(p, '保存').click()
  await expect(p.getByText('未收到保存确认，请重试以核对结果。')).toBeVisible()
  const receipt = () =>
    p.evaluate(() => Object.entries(sessionStorage).filter(([k]) => k.includes(':receipt:')))
  const id = sql("select upload_id from app_assets where name='刷新核对'")
  expect(await receipt()).toEqual([['cms:assets:receipt:' + id, '1']])
  await p.reload()
  await expect(p.locator('[data-receipt]')).toContainText('暂时无法核对上传结果')
  await expect(p.locator('dialog[open]')).toHaveCount(0)
  await button(p, '重新核对').click()
  await expect(p.locator('[data-receipt]')).toContainText('已确认保存 · 刷新核对')
  await button(p, '查看文件').click()
  await expect(p.getByLabel('名称')).toHaveValue('刷新核对')
  expect(await receipt()).toEqual([])
  expect([inserts, chunks, checks]).toEqual([1, 1, 2])
  expect(sql("select count(*) from app_assets where name='刷新核对'")).toBe('1')
})

test('批量创建未送达时回执不误报成功，切换账号清除待核对项', async ({ page: p }) => {
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  let checks = 0
  await p.route('**/graphql', (route) => {
    const req = route.request()
    if (req.method() === 'POST') {
      const { query } = req.postDataJSON()
      if (query.includes('query UploadReceipt(')) checks++
      if (query.includes('mutation Change(') && query.includes('assets(insert:'))
        return route.abort('connectionreset')
    }
    return route.continue()
  })
  await button(p, '批量上传').click()
  const buffer = Buffer.from('unsaved')
  await p.locator('input[multiple][type=file]').setInputFiles({
    name: 'not-delivered.txt',
    mimeType: 'text/plain',
    buffer,
  })
  await button(p, '开始上传').click()
  await expect(p.getByText('未收到保存确认，请重试以核对结果。')).toBeVisible()
  await p.reload()
  await expect(p.locator('[data-receipt]')).toContainText('尚未查到已保存的文件')
  expect(sql("select count(*) from app_assets where name='not-delivered'")).toBe('0')
  await button(p, '切换账号').click()
  await login(p, env.CMS_OTHER_TOKEN!)
  await p.getByRole('link', { name: '媒体库' }).click()
  await expect(button(p, '新增')).toBeVisible()
  await expect(p.locator('[data-receipt]')).toHaveCount(0)
  expect(
    await p.evaluate(() => Object.keys(sessionStorage).some((k) => k.includes(':receipt:'))),
  ).toBe(false)
  expect(checks).toBe(1)
  const { sha256 } = uploadDoc(buffer).variables
  const cancelled = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{cancelUpload(sha256:"${sha256}")}`)
  expect(cancelled.data).toEqual({ cancelUpload: true })
  expect(sql('select count(*) from app_parts')).toBe('0')
  expect(sql('select count(*) from app_uploads')).toBe('0')
})

async function withPeer(
  p: Page,
  baseURL: string,
  overrides: NodeJS.ProcessEnv,
  run: (origin: string) => Promise<void>,
) {
  const addr = '127.0.0.1:' + (Number(new URL(baseURL).port) + 3)
  const child = spawn(env.CMS_TEST_BINARY!, ['-addr', addr, '-db', env.CMS_TEST_DB!], {
    cwd: '../examples/cms',
    env: { ...env, ...overrides },
    stdio: 'ignore',
  })
  const origin = 'http://' + addr
  try {
    await expect
      .poll(
        async () => {
          if (child.exitCode !== null || child.signalCode) throw Error('second CMS exited')
          return (
            await graphql(p, env.CMS_PUBLISHER_TOKEN!, '{__typename}', origin + '/graphql').catch(
              () => null,
            )
          )?.data?.__typename
        },
        { timeout: 10000 },
      )
      .toBe('Query')
    await run(origin)
  } finally {
    if (child.exitCode === null && child.signalCode === null) {
      const exited = once(child, 'exit')
      child.kill()
      await exited
    }
  }
}

test('免验证注册后直接登录，重复申请不能覆盖密码', async ({ page: p, baseURL }) => {
  await withPeer(
    p,
    baseURL!,
    {
      CMS_REGISTER_MODE: 'direct',
      CMS_REGISTER_URLS: '',
      CMS_SMTP_PORT: '',
      CMS_INVITE_URLS: '',
    },
    async (origin) => {
      const email = 'direct@example.invalid'
      const password = crypto.randomUUID()
      await p.goto(origin)
      await button(p, '邮箱登录').click()
      await button(p, '注册账号').click()
      await expect(button(p, '发送验证邮件')).toHaveCount(0)
      await p.getByPlaceholder('邮箱').fill(email)
      await p.getByPlaceholder(/设置密码/).fill(password)
      await button(p, '创建账号').click()
      await expect(
        p.getByRole('status').filter({ hasText: '请使用刚设置的密码登录' }),
      ).toBeVisible()
      expect(sql("SELECT status,role FROM app_accounts WHERE email='direct@example.invalid'")).toBe(
        'active|reader',
      )
      await button(p, 'English').click()
      await button(p, 'Register').click()
      await p.getByPlaceholder('Email', { exact: true }).fill(email)
      await p.getByPlaceholder(/New password|Password .12/).fill(crypto.randomUUID())
      await button(p, 'Create account').click()
      await expect(p.getByText(/If eligible, sign in/)).toBeVisible()
      expect(
        sql(
          "SELECT count(*) FROM app_sessions s JOIN app_accounts a ON a.id=s.account_id WHERE a.email='direct@example.invalid'",
        ),
      ).toBe('0')
      await p.getByPlaceholder('Email', { exact: true }).fill(email)
      await p.getByPlaceholder('Password', { exact: true }).fill(password)
      await button(p, 'Sign in').click()
      await expect(p.getByText('实时同步')).toBeVisible()
      await expect(button(p, '新增')).toHaveCount(0)
    },
  )
})

test('双进程争用上传名额、分片、创建、替换与取消', async ({ page: p, baseURL }) => {
  const token = env.CMS_PUBLISHER_TOKEN!
  await withPeer(p, baseURL!, {}, async (origin) => {
    const peer = (op: Operation) => graphql(p, token, op, origin + '/graphql')
    const local = (op: Operation) => graphql(p, token, op)
    const files = Array.from({ length: 9 }, (_, i) => uploadDoc(Buffer.from('slot-' + i)))
    const cancel = (doc: ReturnType<typeof uploadDoc>) =>
      `mutation{cancelUpload(sha256:"${doc.variables.sha256}")}`
    const count = () => sql("SELECT count(*) FROM app_uploads WHERE owner_id='publisher'")
    expect(count()).toBe('0')
    for (const doc of files.slice(0, 7)) expect((await local(doc)).errors).toBeUndefined()
    // Keep both transactions open after the first insert without adding any staged files.
    const competing = (file: ReturnType<typeof uploadDoc>) => ({
      ...file,
      query:
        file.query.slice(0, -1) +
        Array.from(
          { length: 12 },
          (_, i) => ` c${i}:cancelUpload(sha256:"${'0'.repeat(64)}")`,
        ).join('') +
        '}',
    })
    const results = await Promise.all([local(competing(files[7])), peer(competing(files[8]))])
    expect(count()).toBe('8')
    expect(results.filter((res) => !res.errors)).toHaveLength(1)
    const loser = results[0].errors ? files[7] : files[8]
    expect((await peer(cancel(files[0]))).data.cancelUpload).toBe(true)
    expect((await local(loser)).errors).toBeUndefined()
    expect(count()).toBe('8')
    for (const file of files) expect((await peer(cancel(file))).data.cancelUpload).toBe(true)
    const raw = Buffer.alloc(chunkSize + 16, 97)
    const first = uploadDoc(raw),
      last = uploadDoc(raw, chunkSize)
    for (const doc of [first, last]) {
      const attempts = await Promise.all([local(doc), peer(doc)])
      expect(attempts.filter((r) => !r.errors)).toHaveLength(1)
    }
    const parts =
      " FROM app_parts p JOIN app_uploads u ON p.upload_key=u.upload_key WHERE u.owner_id='publisher'"
    expect(sql('SELECT count(*),sum(length(p.payload))' + parts)).toBe('2|' + raw.length)
    const used = () => Number(sql("SELECT used_bytes FROM app_storage WHERE tenant_id='A'"))
    const before = used()
    const create = `mutation{assets(insert:{name:"双进程",fileData:"${first.variables.sha256}"}){id fileVersion}}`
    const created = (await Promise.all([local(create), peer(create)])).filter((r) => !r.errors)
    expect(created).toHaveLength(1)
    const { id, fileVersion } = created[0].data.assets[0]
    const checkFile = (data: Buffer) => {
      const url = 'data:text/plain;base64,' + data.toString('base64')
      expect(sql('SELECT file_data FROM app_assets WHERE id=' + id) === storedFile(url)).toBe(true)
      expect(used()).toBe(before + data.length)
    }
    checkFile(raw)
    const hosts = [local, peer]
    const contents = [Buffer.from('first'), Buffer.from('second')]
    const updates = contents.map((data) => uploadDoc(data))
    for (const doc of updates) expect((await local(doc)).errors).toBeUndefined()
    const replace = (i: number, version: string) =>
      hosts[i](
        `mutation{assets(where:{id:{eq:${id}},fileVersion:{eq:"${version}"}},update:{fileData:"${updates[i].variables.sha256}"}){fileVersion}}`,
      )
    const changed = await Promise.all(hosts.map((_, i) => replace(i, fileVersion)))
    expect(changed.flatMap((r) => r.data.assets)).toHaveLength(1)
    const winner = changed.findIndex((r) => r.data.assets.length === 1)
    checkFile(contents[winner])
    expect(count()).toBe('1')
    expect(
      (await replace(1 - winner, changed[winner].data.assets[0].fileVersion)).data.assets,
    ).toHaveLength(1)
    checkFile(contents[1 - winner])
    expect((await peer(`mutation{assets(id:${id},delete:true){id}}`)).errors).toBeUndefined()
    expect(used()).toBe(before)
    expect((await peer(first)).errors).toBeUndefined()
    const [stopped] = await Promise.all([local(cancel(first)), peer(last)])
    expect(stopped.data.cancelUpload).toBe(true)
    expect(count()).toBe('0')
    expect(
      sql(
        'SELECT count(*) FROM app_parts p LEFT JOIN app_uploads u ON p.upload_key=u.upload_key WHERE u.upload_key IS NULL',
      ),
    ).toBe('0')
  })
})

test('原件分段读取可取消，损坏或替换后丢弃未完成文件', async ({ page: p }) => {
  await login(p)
  const token = env.CMS_EDITOR_TOKEN!
  const raw = Buffer.alloc((768 << 10) + 3, 'x')
  const id = await addAsset(p, token, '受控下载', raw)
  await p.getByRole('link', { name: '媒体库' }).click()
  await p.getByRole('heading', { name: '受控下载' }).click()
  const link = p.getByRole('link', { name: '下载文件', exact: true })
  const attempts: string[] = []
  let mode = 'cancel',
    downloaded = false
  p.on('download', () => {
    downloaded = true
  })
  let release!: () => void
  const pause = new Promise<void>((resolve) => {
    release = resolve
  })
  await p.route('**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON()
    if (!query.includes('query AssetChunk(') || !variables.offset) return route.continue()
    attempts.push(mode)
    if (mode === 'cancel') {
      await pause
      return route.abort()
    }
    if (mode === 'damage') {
      const response = await route.fetch()
      const json = await response.json()
      json.data.assetChunk.data = Buffer.from('bad').toString('base64')
      return route.fulfill({ response, json })
    }
    const replacement = uploadDoc(Buffer.from('replaced'))
    await graphql(p, token, replacement)
    await graphql(
      p,
      token,
      `mutation{assets(id:${id},update:{fileData:"${replacement.variables.sha256}"}){id}}`,
    )
    return route.continue()
  })
  await link.click()
  await expect.poll(() => attempts.length).toBe(1)
  await button(p, '取消读取').click()
  release()
  await expect(link).toBeVisible()
  mode = 'damage'
  await link.click()
  await expect(p.getByText('读取文件失败，请重试。')).toBeVisible()
  mode = 'replace'
  await link.click()
  await expect(p.getByText('记录已改变或不可用，请刷新后重试。')).toBeVisible()
  expect(attempts).toEqual(['cancel', 'damage', 'replace'])
  expect(sql('select file_size from app_assets where id=' + id)).toBe('8')
  expect(downloaded).toBe(false)
  await graphql(p, token, `mutation{assets(id:${id},delete:true){id}}`)
})

for (const action of ['撤销分享', '删除文件']) {
  test('访客分段下载途中' + action + '，停止读取并清除内容', async ({ page: p }) => {
    const token = env.CMS_PUBLISHER_TOKEN!
    const id = await addAsset(p, token, '分享分段', Buffer.alloc((768 << 10) * 2 + 1, 's'))
    const share = (
      await graphql(
        p,
        token,
        `mutation{saveShare(collection:"assets",item:${id},name:"临时分享",starts:0,ends:0,limit:0)}`,
      )
    ).data.saveShare
    const offsets: number[] = []
    let downloaded = false,
      queryText = '',
      revoked = false
    p.on('download', () => {
      downloaded = true
    })
    p.on('request', (req) => {
      if (req.resourceType() !== 'fetch') return
      const { query, variables } = req.postDataJSON()
      if (query.includes('subscription SharedItem')) queryText = query
      if (query.includes('query AssetChunk(')) offsets.push(variables.offset)
    })
    await p.route('**/graphql', async (route) => {
      const { query, variables } = route.request().postDataJSON()
      if (query.includes('query AssetChunk(') && variables.offset) {
        const res = await graphql(
          p,
          token,
          action === '撤销分享'
            ? `mutation{shares(id:"${share}",delete:true){id}}`
            : `mutation{assets(id:${id},delete:true){id}}`,
        )
        revoked = !res.errors
      }
      await route.continue()
    })
    await p.goto('/#/~share/' + share)
    await button(p, '查看内容').click()
    const link = p.getByRole('link', { name: '下载文件', exact: true })
    await expect(link).toBeVisible()
    expect(queryText).toContain('fileVersion')
    expect(queryText).not.toMatch(/\bfileData\b/)
    expect(offsets).toEqual([])
    await link.click()
    await expect(p.getByText('链接不可用，请联系分享人。')).toBeVisible({
      timeout: 6500,
    })
    expect(revoked).toBe(true)
    expect(downloaded).toBe(false)
    expect(offsets).toEqual([0, 768 << 10])
    await expect(link).toHaveCount(0)
    if (action === '撤销分享') await graphql(p, token, `mutation{assets(id:${id},delete:true){id}}`)
    expect(sql('select count(*) from app_assets where id=' + id)).toBe('0')
  })
}

test('修改元数据不读取原件，图片编辑保留原始分辨率', async ({ page: p }) => {
  await login(p)
  const source = await p.evaluate(() => {
    const canvas = document.createElement('canvas')
    canvas.width = 600
    canvas.height = 400
    const ctx = canvas.getContext('2d')!
    ctx.fillStyle = '#33cc99'
    ctx.fillRect(0, 0, 600, 400)
    return canvas.toDataURL()
  })
  const id = await addAsset(
    p,
    env.CMS_EDITOR_TOKEN!,
    '高分辨率',
    Buffer.from(source.split(',')[1], 'base64'),
  )
  let reads = 0
  p.on('request', (req) => {
    if (req.resourceType() !== 'fetch') return
    const { query } = req.postDataJSON()
    if (query.includes('query AssetChunk(') || /\bfileData\b/.test(query)) reads++
  })
  await p.getByRole('link', { name: '媒体库' }).click()
  const entry = p.getByRole('heading', { name: '高分辨率' })
  await entry.click()
  const width = () =>
    p.locator('form img.preview').evaluate(async (node) => {
      const img = node as HTMLImageElement
      await img.decode()
      return img.naturalWidth
    })
  await expect.poll(width).toBe(256)
  await p.getByLabel('描述').fill('只改描述')
  await button(p, '保存').click()
  await expect(p.locator('dialog')).toBeHidden()
  expect(sql('select description,width,height from app_assets where id=' + id)).toBe(
    '只改描述|600|400',
  )
  await entry.click()
  await expect(button(p, '编辑图片')).toBeVisible()
  expect(reads).toBe(0)
  await button(p, '编辑图片').click()
  await button(p, '应用编辑').click()
  await expect.poll(width).toBe(600)
  expect(reads).toBe(1)
  await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{assets(id:${id},delete:true){id}}`)
})

test('高级筛选按能力公开正则与标签集合条件', async ({ page: p }) => {
  await login(p)
  const token = env.CMS_EDITOR_TOKEN!
  const ids = []
  for (const name of ['Series A', 'Series B']) {
    const id = await addAsset(p, token, name, Buffer.from(name))
    const tags = name.endsWith('A') ? '["alpha","beta"]' : '["alpha"]'
    expect(
      (await graphql(p, token, `mutation{assets(id:${id},update:{tags:${tags}}){id}}`)).data.assets,
    ).toHaveLength(1)
    ids.push(id)
  }
  await p.getByRole('link', { name: '媒体库' }).click()
  await button(p, '筛选').click()
  await button(p, '添加条件').click()
  const text = p.locator('.rule').first()
  const op = text.locator('select').nth(1)
  await expect(op.locator('option[value="iRegex"]')).toHaveCount(1)
  await op.selectOption('iLike')
  await text.locator('input').fill('SERIES %')
  await button(p, '添加条件').click()
  const rule = p.locator('.rule').last()
  await rule.locator('select').first().selectOption('tags')
  const array = rule.locator('select').nth(1)
  await array.selectOption('containedIn')
  const tags = p.getByPlaceholder('输入后按回车添加')
  await tags.fill('alpha')
  await tags.press('Enter')
  await button(p, '完成').click()
  await expect(p.locator('article')).toHaveCount(1)
  await expect(p.locator('article')).toContainText('Series B')
  await button(p, '筛选 2').click()
  await array.selectOption('containsAll')
  await op.selectOption('iRegex')
  await text.locator('input').fill('^series a$')
  await button(p, '完成').click()
  await expect(p.locator('article')).toHaveCount(1)
  await expect(p.locator('article')).toContainText('Series A')
  await button(p, '筛选 2').click()
  await text.locator('input').fill('^series [ab]$')
  await tags.fill('beta')
  await tags.press('Enter')
  await button(p, '完成').click()
  await expect(p.locator('article')).toHaveCount(1)
  await expect(p.locator('article')).toContainText('Series A')
  await graphql(p, token, `mutation{assets(where:{id:{in:[${ids}]}},delete:true){id}}`)
})

test('商品手动排序拖动与上移', async ({ page: p }) => {
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const seed =
    'mutation{products(insert:[{name:"手动排序甲",price:7,sortOrder:-3},{name:"手动排序乙",price:8,sortOrder:-2},{name:"手动排序丙",price:9,sortOrder:-1}]){id}}'
  const move = 'mutation Move($id:ID!,$to:ID!){products(id:$id,moveTo:$to,returnRows:false){id}}'
  for (const doc of [seed, move]) expect(validate(schema, parse(doc))).toEqual([])
  const { data, errors } = await editor(seed)
  expect(errors).toBeFalsy()
  const ids = data.products.map((r: { id: string }) => r.id)
  const order = () =>
    sql(
      "SELECT name FROM app_products WHERE tenant_id='A' AND name like '手动排序%' ORDER BY sort_order,id",
    ).split('\n')
  try {
    const rejected = await graphql(
      p,
      env.CMS_READER_TOKEN!,
      `mutation{products(id:${ids[0]},moveTo:${ids[2]}){id}}`,
    )
    expect(rejected.errors).toBeTruthy()
    const options = async (token: string) => {
      const { data } = await graphql(p, token, '{cms{name fields{name manualOrder}}}')
      return data.cms
        .find((c: { name: string }) => c.name === 'products')
        .fields.filter((f: { manualOrder: boolean }) => f.manualOrder)
    }
    expect(await options(env.CMS_READER_TOKEN!)).toEqual([])
    expect(await options(env.CMS_EDITOR_TOKEN!)).toEqual([{ name: 'sortOrder', manualOrder: true }])
    await login(p)
    await p.getByRole('link', { name: '商品' }).click()
    await button(p, '手动排序').click()
    const rows = p.locator('tbody tr')
    const check = async (expected: string[]) => {
      await expect(rows).toContainText(expected)
      expect(order()).toEqual(expected)
    }
    await check(['手动排序甲', '手动排序乙', '手动排序丙'])
    await rows
      .filter({ hasText: '手动排序甲' })
      .getByLabel('拖到目标位置')
      .dragTo(rows.filter({ hasText: '手动排序丙' }))
    await check(['手动排序乙', '手动排序丙', '手动排序甲'])
    await button(p, '上移 · 手动排序甲').click()
    await check(['手动排序乙', '手动排序甲', '手动排序丙'])
    await p.reload()
    await button(p, '手动排序').click()
    await check(['手动排序乙', '手动排序甲', '手动排序丙'])
    expect(
      sql("SELECT count(*) FROM app_products WHERE tenant_id='B' AND sort_order IS NOT NULL"),
    ).toBe('0')
  } finally {
    expect(
      (await editor(`mutation{products(where:{id:{in:[${ids.join(',')}]}},delete:true){id}}`)).data
        .products,
    ).toHaveLength(3)
  }
})
test('工作流选项排序与保存视图', async ({ page: p }) => {
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const doc = '{articles(orderBy:{statusList:["review","draft","published"]}){id}}'
  expect(validate(schema, parse(doc))).toEqual([])
  const { data, errors } = await editor(
    'mutation{articles(insert:[{title:"排序验收甲",body:"正文"},{title:"排序验收乙",body:"正文"},{title:"排序验收丙",body:"正文"}]){id title}}',
  )
  expect(errors).toBeFalsy()
  const ids = data.articles.map((a: { id: number }) => a.id)
  try {
    for (const id of ids.slice(1))
      expect((await editor(`mutation{submitReview(id:${id})}`)).data.submitReview).toBe(true)
    expect(
      (await graphql(p, env.CMS_PUBLISHER_TOKEN!, `mutation{publish(id:${ids[2]})}`)).data.publish,
    ).toBe(true)
    const expected = sql(
      "select title from app_articles where tenant_id='A' and title like '排序验收%' order by case status when 'review' then 1 when 'draft' then 2 else 3 end,id",
    ).split('\n')
    expect(expected).toEqual(['排序验收乙', '排序验收甲', '排序验收丙'])
    await login(p)
    await p.getByPlaceholder('搜索 文章').fill('排序验收')
    const rows = p.locator('tbody tr')
    await expect(rows).toHaveCount(3)
    await button(p, '筛选').click()
    await p.getByLabel('排序字段').selectOption('status')
    const direction = p.getByLabel('排序方式')
    await direction.selectOption('list')
    await button(p, '上移选项 · 待审核').click()
    await button(p, '完成').click()
    await expect(rows).toContainText(expected)
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('按工作流排序')
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    await p.reload()
    await openViews(p)
    await button(p, '按工作流排序').click()
    await expect(rows).toContainText(expected)
    await button(p, '筛选').click()
    await expect(direction).toHaveValue('list')
    await p.getByLabel('排序字段').selectOption('title')
    await expect(direction).toHaveValue('asc')
    await button(p, '完成').click()
    await openViews(p)
    await button(p, '删除视图 按工作流排序').click()
    await expect(button(p, '按工作流排序')).toHaveCount(0)
  } finally {
    expect(
      (
        await graphql(
          p,
          env.CMS_ADMIN_TOKEN!,
          `mutation{articles(where:{id:{in:[${ids.join(',')}]}},delete:true){id}}`,
        )
      ).data.articles,
    ).toHaveLength(3)
  }
})
test('关联列排序保留空关联并随视图恢复', async ({ page: p }) => {
  const orders: unknown[] = []
  p.on('request', (req) => {
    if (req.resourceType() !== 'fetch' || req.method() !== 'POST') return
    const { variables } = req.postDataJSON()
    if (variables?.by) orders.push(variables.by)
  })
  await login(p)
  const token = env.CMS_EDITOR_TOKEN!
  const create = `mutation {
    a:products(insert:{name:"Linked A",price:11,category:{connect:3}}){id}
    b:products(insert:{name:"Linked B",price:12}){id}
    c:products(insert:{name:"Linked C",price:13,category:{connect:2}}){id}
    d:products(insert:{name:"Linked D",price:14,category:{connect:3}}){id}
  }`
  expect(validate(schema, parse(create))).toEqual([])
  const { data, errors } = await graphql(p, token, create)
  expect(errors).toBeFalsy()
  const ids = [data.a, data.b, data.c, data.d].map((rows) => rows[0].id)
  const expected = sql(
    `SELECT p.name FROM app_products p LEFT JOIN app_categories c ON c.id=p.category_id AND c.tenant_id=p.tenant_id WHERE p.id IN (${ids}) ORDER BY (c.id IS NULL),c.id,p.price DESC`,
  ).split('\n')
  expect(expected).toEqual(['Linked C', 'Linked D', 'Linked A', 'Linked B'])
  await p.getByRole('link', { name: '商品' }).click()
  await button(p, '筛选').click()
  const fields = p.getByLabel('排序字段')
  await expect(fields.locator('option[value="category.id"]')).toContainText('分类 ›')
  await expect(fields.locator('option[value="category.name"]')).toHaveCount(0)
  await fields.selectOption('category.id')
  await p.getByLabel('排序方式').selectOption('ascNullsLast')
  await button(p, '添加排序').click()
  await fields.last().selectOption('price')
  await p.getByLabel('排序方式').last().selectOption('desc')
  await button(p, '添加条件').click()
  const rule = p.locator('.rule')
  await rule.locator('select').nth(1).selectOption('iLike')
  await rule.locator('input').fill('linked %')
  await button(p, '完成').click()
  const rows = p.locator('tbody tr')
  await expect(rows).toHaveCount(expected.length)
  await expect(rows).toContainText(expected)
  expect(orders.at(-1)).toEqual([{ category: { id: 'ascNullsLast' } }, { price: 'desc' }])
  await openViews(p)
  await p.getByPlaceholder('视图名称').fill('按分类编号')
  await button(p, '保存当前视图').click()
  await expect(p.getByPlaceholder('视图名称')).toBeHidden()
  expect(
    JSON.parse(sql("SELECT settings FROM app_bookmarks WHERE name='按分类编号'")).sorts,
  ).toEqual([
    { field: 'category.id', direction: 'ascNullsLast' },
    { field: 'price', direction: 'desc' },
  ])
  await p.reload()
  await openViews(p)
  await button(p, '按分类编号').click()
  await expect(rows).toHaveCount(expected.length)
  await expect(rows).toContainText(expected)
  await openViews(p)
  await button(p, '删除视图 按分类编号').click()
  await expect(button(p, '按分类编号')).toHaveCount(0)
  const removed = await graphql(
    p,
    token,
    `mutation{products(where:{id:{in:[${ids}]}},delete:true){id}}`,
  )
  expect(removed.errors).toBeFalsy()
  expect(removed.data.products).toHaveLength(ids.length)
})

test('商品规格按 JSON 成员筛选并指定空值位置', async ({ page: p }) => {
  await login(p)
  const token = env.CMS_EDITOR_TOKEN!
  const create = `mutation {
    a:products(insert:{name:"Order A",price:10,specs:{weightGrams:7}}){id}
    b:products(insert:{name:"Order B",price:11,specs:{material:"cotton"}}){id}
    c:products(insert:{name:"Order C",price:12,specs:{weightGrams:7}}){id}
  }`
  expect(validate(schema, parse(create))).toEqual([])
  const { data, errors } = await graphql(p, token, create)
  expect(errors).toBeFalsy()
  const ids = [data.a[0].id, data.b[0].id, data.c[0].id]
  await p.getByRole('link', { name: '商品' }).click()
  await button(p, '筛选').click()
  await p.getByLabel('排序字段').selectOption('weightGrams')
  await p.getByLabel('排序方式').selectOption('descNullsLast')
  await button(p, '添加排序').click()
  const fields = p.getByLabel('排序字段')
  const directions = p.getByLabel('排序方式')
  await expect(fields.last().locator('option[value="weightGrams"]')).toHaveJSProperty(
    'disabled',
    true,
  )
  await fields.last().selectOption('price')
  await directions.last().selectOption('desc')
  await button(p, '添加条件').click()
  const rule = p.locator('.rule')
  await rule.locator('select').nth(1).selectOption('iLike')
  await rule.locator('input').fill('order %')
  await button(p, '完成').click()
  const rows = p.locator('tbody tr')
  await expect(rows).toContainText(['Order C', 'Order A', 'Order B'])
  await button(p, '筛选 1').click()
  await directions.first().selectOption('descNullsFirst')
  await button(p, '完成').click()
  await expect(rows).toContainText(['Order B', 'Order C', 'Order A'])
  await openViews(p)
  await p.getByPlaceholder('视图名称').fill('按规格和价格')
  await button(p, '保存当前视图').click()
  await button(p, '筛选 1').click()
  await button(p, '上移排序').click()
  await expect(fields.first()).toHaveValue('price')
  await button(p, '完成').click()
  await expect(rows).toContainText(['Order C', 'Order B', 'Order A'])
  await button(p, '筛选 1').click()
  await button(p, '移除排序').first().click()
  await button(p, '完成').click()
  await expect(rows).toContainText(['Order B', 'Order A', 'Order C'])
  await p.reload()
  await openViews(p)
  await button(p, '按规格和价格').click()
  await expect(rows).toContainText(['Order B', 'Order C', 'Order A'])
  await openViews(p)
  await button(p, '删除视图 按规格和价格').click()
  await expect(button(p, '按规格和价格')).toHaveCount(0)
  const doc = `{products(where:{id:{in:[${ids}]},specs:{hasAny:[material,weightGrams]}}){id} both:products(where:{id:{in:[${ids}]},specs:{has:[material,weightGrams]}}){id}}`
  expect(validate(schema, parse(doc))).toEqual([])
  const actual = (await graphql(p, token, doc)).data
  expect(actual.products.map((r: { id: string }) => r.id)).toEqual(ids)
  expect(actual.both).toEqual([])
  const weight =
    env.CMS_TEST_DRIVER === 'pgx'
      ? "specs->>'weight_grams'"
      : "json_extract(specs,'$.weight_grams')"
  expect(
    sql(
      `SELECT name FROM app_products WHERE id IN (${ids}) ORDER BY (${weight} IS NULL) DESC, ${weight} DESC,price DESC`,
    ),
  ).toBe('Order B\nOrder C\nOrder A')
  await graphql(p, token, `mutation{products(where:{id:{in:[${ids}]}},delete:true){id}}`)
})

test('字段译名跨页加载，表头筛选和表单共用公开字段键', async ({ page: p }) => {
  const token = env.CMS_ADMIN_TOKEN!
  const loads: { after?: string; limit: number; keys: string[] }[] = []
  p.on('request', (req) => {
    if (req.resourceType() !== 'fetch') return
    const { query, variables } = req.postDataJSON()
    if (query.includes('Window(') && variables?.where?.translationKey?.in)
      loads.push({
        after: variables.after,
        limit: variables.limit,
        keys: variables.where.translationKey.in,
      })
  })
  await login(p, token)
  expect(loads).toHaveLength(1)
  const key = 'fields.products.price'
  expect(loads[0].keys).toContain(key)
  await p.getByRole('link', { name: '系统翻译' }).click()
  await button(p, '新增').click()
  await expect(p.locator('datalist option[value="fields.products.price"]')).toHaveAttribute(
    'label',
    '价格',
  )
  await expect(p.locator('datalist option[value="zh-CN"]')).toHaveCount(1)
  await button(p, '取消').click()
  const { type } = schema
    .getMutationType()!
    .getFields()
    .translationStrings.args.find((a) => a.name === 'insert')!
  const insert = `mutation Add($data:${type}!){translationStrings(insert:$data){id}}`
  expect(validate(schema, parse(insert))).toEqual([])
  const filler = loads[0].keys
    .filter((k) => k.startsWith('fields.') && !k.startsWith('fields.products.'))
    .slice(0, 100)
  expect(filler).toHaveLength(100)
  const locales = ['zh-CN', 'en-US']
  const first = filler.flatMap((translationKey) =>
    locales.map((locale) => ({
      translationKey,
      locale,
      textValue: '测试字段',
    })),
  )
  const last = locales.map((locale, i) => ({
    translationKey: key,
    locale,
    textValue: i ? 'Retail price' : '门店售价',
  }))
  const ids: string[] = []
  try {
    for (const data of [first, last]) {
      const result = await graphql(p, token, {
        query: insert,
        variables: { data },
      })
      expect(result.errors).toBeFalsy()
      ids.push(...result.data.translationStrings.map((v: { id: string }) => v.id))
    }
    const expected = sql(
      "SELECT text_value FROM app_translation_strings WHERE tenant_id='A' AND translation_key='fields.products.price' ORDER BY locale",
    )
    expect(expected).toBe('Retail price\n门店售价')
    await p.getByRole('link', { name: '商品', exact: true }).click()
    loads.length = 0
    await p.reload()
    await expect(button(p, '门店售价')).toBeVisible()
    expect(loads.map((l) => l.after)).toEqual([undefined, String(ids[199])])
    await button(p, '筛选').click()
    await expect(p.getByLabel('排序字段').locator('option[value="price"]')).toHaveText('门店售价')
    await button(p, '完成').click()
    await button(p, '新增').click()
    await expect(p.getByRole('spinbutton', { name: /门店售价/ })).toBeVisible()
    await button(p, '取消').click()
    await button(p, 'English').click()
    await expect(button(p, 'Retail price')).toBeVisible()
    expect(loads).toHaveLength(2)
    const update = `mutation{translationStrings(id:${ids.at(-1)},update:{textValue:"Shop price"}){id}}`
    let interrupt = true
    await p.route('**/graphql', async (route) => {
      const vars = route.request().postDataJSON()?.variables
      if (interrupt && vars?.where?.translationKey?.in && vars.after) {
        interrupt = false
        return route.fulfill({ status: 503 })
      }
      await route.continue()
    })
    expect((await graphql(p, token, update)).errors).toBeUndefined()
    await expect(p.getByText('Could not load labels. Refresh to retry.').first()).toBeVisible()
    await expect(button(p, 'Retail price')).toBeVisible()
    await p.getByRole('link', { name: 'Translation strings' }).click()
    await button(p, 'More actions').click()
    await p.getByText('Refresh', { exact: true }).click()
    await p.getByRole('link', { name: 'Products', exact: true }).click()
    await expect(button(p, 'Shop price')).toBeVisible()
    expect(loads).toHaveLength(6)
  } finally {
    for (let i = 0; i < ids.length; i += 200) {
      const list = ids.slice(i, i + 200)
      const removed = await graphql(
        p,
        token,
        `mutation{translationStrings(where:{id:{in:[${list.join(',')}]}},delete:true){id}}`,
      )
      expect(removed.data.translationStrings).toHaveLength(list.length)
    }
  }
  await expect(button(p, 'Price')).toBeVisible()
})
test('系统翻译逐条批改保留冲突草稿并整批回滚', async ({ page: p }) => {
  const run = async (query: string) => {
    expect(validate(schema, parse(query))).toEqual([])
    const result = await graphql(p, env.CMS_ADMIN_TOKEN!, query)
    expect(result.errors).toBeFalsy()
    return result.data.translationStrings
  }
  const names = ['collection.products', 'collection.tags', 'collection.articles']
  const ids = [881, 882, 883]
  const target = 'where:{id:{in:[881,882,883]}}'
  const value = (id: number) =>
    sql("SELECT text_value FROM app_translation_strings WHERE tenant_id='A' AND id=" + id)
  const add = names.map(
    (name, i) => `{id:${ids[i]},translationKey:"${name}",locale:"zh-CN",textValue:"初稿${i}"}`,
  )
  expect(await run(`mutation{translationStrings(insert:[${add}]){id}}`)).toHaveLength(3)
  try {
    await login(p, env.CMS_ADMIN_TOKEN!)
    await p.getByRole('link', { name: '系统翻译' }).click()
    const field = (i: number) => p.getByLabel(names[i] + ' · zh-CN', { exact: true })
    async function edit() {
      for (const name of names) await p.getByRole('checkbox', { name, exact: true }).check()
      await button(p, '批改译文').click()
      await expect(button(p, '保存')).toBeDisabled()
      await field(0).fill('  ')
      await expect(button(p, '保存')).toBeDisabled()
      await field(0).fill('商品总表')
      await field(1).fill('标签目录')
    }
    await edit()
    expect(
      await run('mutation{translationStrings(id:882,update:{textValue:"另存"}){id}}'),
    ).toHaveLength(1)
    await button(p, '保存').click()
    await expect(p.getByRole('alert').filter({ hasText: '记录已变更或不可用' })).toBeVisible()
    await expect(field(0)).toHaveValue('商品总表')
    await expect(field(1)).toHaveValue('标签目录')
    expect(ids.map(value)).toEqual(['初稿0', '另存', '初稿2'])
    await p.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
    await p.reload()
    await edit()
    const sent = p.waitForRequest(
      (req) => req.method() === 'POST' && !!req.postDataJSON()?.variables?.changes,
    )
    await button(p, '保存').click()
    await expect(p.getByRole('link', { name: '商品总表', exact: true })).toBeVisible()
    await expect(p.getByRole('link', { name: '标签目录', exact: true })).toBeVisible()
    expect((await sent).postDataJSON().variables.changes).toHaveLength(2)
    expect(ids.map(value)).toEqual(['商品总表', '标签目录', '初稿2'])
  } finally {
    expect(await run(`mutation{translationStrings(${target},delete:true){id}}`)).toHaveLength(3)
  }
})
test('系统翻译独立管理、按租户覆盖集合名称、批量变更与回滚', async ({ page: p, browser }) => {
  const admin = env.CMS_ADMIN_TOKEN!
  const run = async (query: string, token = admin) => {
    expect(validate(schema, parse(query))).toEqual([])
    return graphql(p, token, query)
  }
  const version = async (token: string) =>
    (await run('{translationRevision}', token)).data.translationRevision
  const other = await version(env.CMS_OTHER_TOKEN!)
  const before = await version(env.CMS_READER_TOKEN!)
  await login(p, admin)
  await p.getByRole('link', { name: '系统翻译' }).click()
  async function addLabel() {
    await button(p, '新增').click()
    await p.getByLabel('翻译键').fill('collection.products')
    await p.getByLabel('语言代码').fill('zh-CN')
    await p.getByLabel('译文').fill('商品目录')
    await button(p, '保存').click()
    await expect(p.getByText('collection.products', { exact: true })).toBeVisible()
    await expect(p.getByRole('link', { name: '商品目录', exact: true })).toBeVisible()
  }
  const reader = await browser.newPage()
  try {
    await login(reader, env.CMS_READER_TOKEN)
    await reader.getByRole('link', { name: '商品', exact: true }).click()
    await expect(button(reader, '价格')).toBeVisible()
    await addLabel()
    await expect(reader.getByRole('heading', { name: '商品目录', exact: true })).toBeVisible()
    expect(await version(env.CMS_OTHER_TOKEN!)).toBe(other)
    expect(await version(env.CMS_READER_TOKEN!)).not.toBe(before)
    await p.getByText('collection.products', { exact: true }).click()
    await p.getByLabel('翻译键').fill('fields.products.price')
    await p.getByLabel('译文').fill('门市价')
    await button(p, '保存').click()
    await expect(p.getByRole('link', { name: '商品', exact: true })).toBeVisible()
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await expect(button(p, '门市价')).toBeVisible()
    await expect(button(reader, '门市价')).toBeVisible()
    await p.getByRole('link', { name: '系统翻译' }).click()
    await p.getByRole('checkbox', { name: 'fields.products.price' }).check()
    await button(p, '删除').click()
    await button(p, '确认删除').click()
    await expect(p.getByText('fields.products.price', { exact: true })).toHaveCount(0)
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await expect(button(p, '价格')).toBeVisible()
    await expect(button(reader, '价格')).toBeVisible()
  } finally {
    await reader.close()
  }
  await p.getByRole('link', { name: '系统翻译' }).click()
  await addLabel()
  const id = sql(
    "SELECT id FROM app_translation_strings WHERE tenant_id='A' AND translation_key='collection.products'",
  )
  expect(id).toMatch(/^\d+$/)
  const get = `{translationStrings(id:${id}){textValue}}`
  expect((await run(get, env.CMS_OTHER_TOKEN!)).data.translationStrings).toEqual([])
  expect((await run(get, env.CMS_READER_TOKEN!)).data.translationStrings).toEqual([
    { textValue: '商品目录' },
  ])
  const change = `mutation{translationStrings(id:${id},update:{textValue:"在售商品"}){id}}`
  expect((await run(change, env.CMS_EDITOR_TOKEN!)).errors).toBeTruthy()
  expect((await run(change)).data.translationStrings).toHaveLength(1)
  const batch = `mutation{translationStrings(insert:[{id:871,translationKey:"collection.products",locale:"en-US",textValue:"Catalogue"},{id:872,translationKey:"collection.tags",locale:"en-US",textValue:"Topics"}]){id}}`
  expect((await run(batch)).data.translationStrings).toHaveLength(2)
  const duplicate = batch
    .replace('871', '873')
    .replace('872', '874')
    .replace('collection.products', 'collection.articles')
  const revision = await version(admin)
  expect((await run(duplicate)).errors).toBeTruthy()
  expect(await version(admin)).toBe(revision)
  expect(sql("SELECT count(*) FROM app_translation_strings WHERE tenant_id='A'")).toBe('3')
  await expect(p.getByRole('link', { name: '在售商品' })).toBeVisible()
  await button(p, 'English').click()
  await expect(p.getByRole('link', { name: 'Catalogue' })).toBeVisible()
  await expect(p.getByRole('link', { name: 'Topics' })).toBeVisible()
  const target = 'where:{id:{in:[871,872]}}'
  expect(
    (await run(`mutation{translationStrings(${target}, update:{textValue:"New"}){id}}`)).data
      .translationStrings,
  ).toHaveLength(2)
  expect(sql("SELECT count(*) FROM app_translation_strings WHERE text_value='New'")).toBe('2')
  expect(
    (await run(`mutation{translationStrings(${target},delete:true){id}}`)).data.translationStrings,
  ).toHaveLength(2)
  expect(
    (await run(`mutation{translationStrings(id:${id},delete:true){id}}`)).data.translationStrings,
  ).toHaveLength(1)
  await expect(p.getByRole('link', { name: 'Products' })).toBeVisible()
})

test('作者详情按嵌套游标查看引用并导航到下一页文章', async ({ page: p }) => {
  const edit = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const author = await edit('mutation{authors(insert:{name:"关联分页作者"}){id}}')
  expect(author.errors).toBeUndefined()
  const id = author.data.authors[0].id
  const rows = Array.from(
    { length: 101 },
    (_, i) => `{id:${9000 + i},author:{connect:${id}},title:"分页作品${i}"}`,
  )
  const written = await edit(`mutation{articles(insert:[${rows.join(',')}]){id}}`)
  expect(written.errors).toBeUndefined()
  const last = sql(
    `select id from app_articles where tenant_id='A' and author_id=${id} order by id limit 1 offset 100`,
  )
  const calls: { after?: string; before?: string }[] = []
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch') {
      const { query, variables } = req.postDataJSON()
      if (query.includes('query References')) calls.push(variables)
    }
  })
  await login(p)
  await p.goto('/#/authors/' + id)
  const trigger = p.getByRole('button', { name: /查看引用.*文章.*作者/ })
  await expect(trigger).toBeVisible()
  expect(calls).toEqual([])
  await trigger.click()
  const panel = trigger.locator('..')
  const links = panel.getByRole('link')
  const prev = panel.getByRole('button', { name: '上一页' }),
    next = panel.getByRole('button', { name: '下一页' })
  const verify = async (offset: number) => {
    const titles = sql(
      `select title from app_articles where tenant_id='A' and author_id=${id} order by id limit 50 offset ${offset}`,
    )
    await expect(links).toHaveText(titles.split('\n'))
  }
  await verify(0)
  await expect(prev).toBeDisabled()
  await next.click()
  await verify(50)
  await next.click()
  await verify(100)
  await expect(next).toBeDisabled()
  await prev.click()
  await verify(50)
  await prev.click()
  await verify(0)
  await expect(prev).toBeDisabled()
  await next.click()
  await verify(50)
  await next.click()
  await verify(100)
  expect(calls).toHaveLength(7)
  for (const [i, vars] of calls.entries()) {
    const back = i === 3 || i === 4
    expect(vars[back ? 'after' : 'before']).toBeUndefined()
    if (i) expect(vars[back ? 'before' : 'after']).toMatch(/^g2\./)
    else expect(vars.after).toBeUndefined()
  }
  await panel.getByRole('link').last().click()
  await expect(p).toHaveURL(new RegExp('/articles/' + last + '$'))
  await expect(p.getByLabel('文章标题')).toHaveValue('分页作品100')
})

test('时间序列按月汇总评论并恢复面板', async ({ page: p }) => {
  await login(p)
  const article = sql("select min(id) from app_articles where tenant_id='A'")
  const dates = [
    '2024-02-01 00:00:00',
    '2024-02-29 23:59:59',
    '2024-03-01 00:00:00',
    '2024-04-01 00:00:00',
    '2025-01-01 00:00:00',
  ]
  sql(
    'insert into app_comments(tenant_id,article_id,author,body,created_at) values ' +
      dates.map((date) => `('A',${article},'editor','月度验收','${date}')`).join(','),
  )
  try {
    await p.getByRole('link', { name: '仪表盘' }).click()
    await button(p, '新建仪表盘').click()
    await p.getByLabel('仪表盘名称').fill('评论趋势')
    await button(p, '保存').click()
    await button(p, '添加面板').click()
    await p.getByLabel('面板标题').fill('月度评论')
    await p.getByLabel('数据源').selectOption('comments')
    await p.getByLabel('分组').selectOption('createdAt:month')
    await button(p, '保存').click()
    const chart = p.getByRole('img', { name: '时间趋势' })
    await expect(chart).toBeVisible()
    await expect(
      chart.locator('circle title').filter({ hasText: /2024-02|2024-03|2025-01/ }),
    ).toHaveCount(3)
    const curves = chart.locator('path[fill="none"]')
    const area = chart.locator('path[fill]:not([fill="none"])')
    await expect(curves).toHaveCount(1)
    await expect(curves).toHaveAttribute('d', /C/)
    await expect(area).toHaveAttribute('fill', /^url\(#/)
    await expect(chart.locator('text')).toHaveCount(2)
    await expect(p.locator('figcaption')).toHaveText(/2024-02/)
    const points = chart.locator('circle title')
    const before = await points.allTextContents()
    expect(before).toContain('2024-04 · 1')
    const lines = p.locator('div.line').filter({ hasText: /2024-02|2025-01/ })
    const n = sql(
      "select count(*) from app_comments where tenant_id='A' and created_at>='2024-02-01' and created_at<'2024-03-01'",
    )
    await expect(lines.locator('span')).toHaveText(['2024-02', '2025-01'])
    await expect(lines.locator('strong')).toHaveText([n, '1'])
    await button(p, '编辑面板').click()
    await p.getByLabel('曲线类型').selectOption('stepline')
    await p.getByLabel('区域填充').selectOption('solid')
    await p.getByRole('checkbox', { name: '显示横轴' }).click()
    await p.getByRole('checkbox', { name: '显示纵轴' }).click()
    await button(p, '保存').click()
    await expect(area).toHaveAttribute('fill', 'currentColor')
    expect(JSON.parse(sql("select criteria from app_panels where title='月度评论'")).chart).toEqual({
      curveType: 'stepline',
      fillType: 'solid',
      showXAxis: false,
      showYAxis: false,
    })
    await p.reload()
    await p.getByRole('link', { name: '仪表盘' }).click()
    await p.getByLabel('选择仪表盘').selectOption({ label: '评论趋势' })
    await expect(lines.locator('strong')).toHaveText([n, '1'])
    await expect(points).toHaveText(before)
    await expect(chart.locator('text')).toHaveCount(0)
    await expect(p.locator('figcaption')).toHaveCount(0)
    await expect(curves).toHaveCount(1)
    expect((await curves.getAttribute('d'))!.match(/L/g)).toHaveLength(4)
    await button(p, 'English').click()
    await button(p, 'Edit panel').click()
    await expect(p.getByLabel('Curve type')).toHaveValue('stepline')
    await expect(p.getByLabel('Area fill')).toHaveValue('solid')
    await p.getByLabel('Curve type').selectOption('straight')
    await p.getByLabel('Area fill').selectOption('disabled')
    await p.getByRole('checkbox', { name: 'Show X axis' }).click()
    await p.getByRole('checkbox', { name: 'Show Y axis' }).click()
    await button(p, 'Save').click()
    await button(p, '简体中文').click()
    await expect(chart.locator('text')).toHaveCount(2)
    await expect(area).toHaveCount(0)
    await expect(curves).toHaveCount(1)
    expect((await curves.getAttribute('d'))!.match(/L/g)).toHaveLength(2)
    await expect(points).toHaveText(before)
    await button(p, '编辑面板').click()
    await p.getByLabel('分组').selectOption('')
    await button(p, '保存').click()
    await expect(chart).toHaveCount(0)
    expect(sql("select count(*) from app_panels where title='月度评论' and criteria is null")).toBe('1')
    await button(p, '删除仪表盘').click()
    await button(p, '确认删除').click()
    await expect(button(p, '添加面板')).toHaveCount(0)
  } finally {
    sql("delete from app_comments where tenant_id='A' and body='月度验收'")
  }
})

test('单条记录验权跟随状态并隔离身份和租户', async ({ page: p }) => {
  await login(p)
  const { data } = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    'mutation{articles(insert:{title:"验权样本"}){id}}',
  )
  const id = data.articles[0].id
  try {
    const query = `{cmsItemPermissions(collection:articles,id:"${id}"){update delete transitions}}`
    const permission = async (token: string) =>
      (await graphql(p, token, query)).data.cmsItemPermissions
    expect(await permission(env.CMS_OTHER_TOKEN!)).toBeNull()
    expect(await permission(env.CMS_READER_TOKEN!)).toEqual({
      update: [],
      delete: false,
      transitions: [],
    })
    let checks = 0
    p.on('request', (r) => {
      if (
        r.resourceType() === 'fetch' &&
        r.postDataJSON()?.query?.startsWith('query ItemPermissions')
      )
        checks++
    })
    await p.goto('/#/articles/' + id)
    const panel = p.locator('details').filter({ hasText: '我的权限' })
    await expect(panel).toBeVisible()
    expect(checks).toBe(0)
    await panel.locator('summary').click()
    await expect(panel.locator('dd').first()).toContainText('文章标题')
    await expect(panel.locator('dd').nth(1)).toHaveText('允许')
    await expect(panel.locator('dd').last()).toHaveText('提交审核')
    expect(checks).toBe(1)
    await button(p, '提交审核').click()
    await expect(p).toHaveURL(/#\/articles$/)
    expect(sql('select status from app_articles where id=' + id)).toBe('review')
    await p.goto('/#/articles/' + id)
    await panel.locator('summary').click()
    await expect(panel.locator('dd')).toHaveText(['无', '不允许', '允许', '无'])
    expect(await permission(env.CMS_PUBLISHER_TOKEN!)).toEqual({
      update: [],
      delete: true,
      transitions: ['rejectReview', 'publish'],
    })
    expect(
      (
        await graphql(
          p,
          env.CMS_EDITOR_TOKEN!,
          `mutation{articles(id:${id},update:{title:"越权修改"}){id}}`,
        )
      ).data.articles,
    ).toEqual([])
  } finally {
    await graphql(p, env.CMS_PUBLISHER_TOKEN!, `mutation{articles(id:${id},delete:true){id}}`)
  }
  expect(sql('select count(*) from app_articles where id=' + id)).toBe('0')
})

test('管理员动态收紧角色权限，跨租户隔离并即时恢复', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '角色限制' }).click()
  const change = 'mutation{products(changes:[{id:1,patch:{stock:901}}]){id}}'
  const stock = () => sql("select stock from app_products where id=1 and tenant_id='A'")
  const original = stock()
  const scope = 'where:{role:{eq:"editor"},collection:{eq:"products"}}'
  const add =
    'mutation{restrictions(insert:{role:"editor",collection:"products",operation:"aggregate"}){id}}'
  const rights = async () =>
    (await editor('{cms{name count fields{name writable}}}')).data.cms.find(
      (c: any) => c.name === 'products',
    )
  try {
    expect((await editor('{restrictions{id}}')).errors).toBeTruthy()
    expect((await editor(add)).errors).toBeTruthy()
    for (const invalid of [
      add.replace('editor', 'admin'),
      add.replace('products', 'Products'),
      add.replace('aggregate', 'other'),
    ])
      expect((await admin(invalid)).errors).toBeTruthy()
    await button(p, '新增').click()
    await p.getByLabel('受限角色').selectOption('editor')
    await p.getByLabel('目标集合').selectOption({ label: '商品' })
    await p.getByLabel('限制类型').selectOption('update')
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('商品')
    expect(
      sql(
        "select operation from app_restrictions where tenant_id='A' and role='editor' and collection='products'",
      ),
    ).toBe('update')
    expect((await editor(change)).errors).toBeTruthy()
    expect(
      (await editor('mutation{alias:products(id:1,update:{stock:901}){id}}')).errors,
    ).toBeTruthy()
    expect(
      (await editor('mutation{products(upsert:{id:1,name:"replacement",stock:901,price:1}){id}}'))
        .errors,
    ).toBeTruthy()
    expect(stock()).toBe(original)
    expect((await rights()).fields.some((f: any) => f.writable)).toBe(false)
    expect((await admin(add)).errors).toBeFalsy()
    expect((await admin(add)).errors).toBeTruthy()
    expect((await editor('{products{countRows}}')).errors).toBeTruthy()
    expect((await editor('{products{sumStock}}')).errors).toBeTruthy()
    expect((await rights()).count).toBe(false)
    const otherCount = sql("select count(*) from app_products where tenant_id='B'")
    expect(Number(otherCount)).toBeGreaterThan(0)
    const other = await graphql(p, env.CMS_OTHER_TOKEN!, '{products{countRows}}')
    expect(other.data.products[0].countRows).toBe(otherCount)
    expect((await editor('{products(id:1){stock}}')).data.products[0].stock).toBe(Number(original))
    expect(
      (await admin('mutation{restrictions(' + scope + ',delete:true){id}}')).data.restrictions,
    ).toHaveLength(2)
    expect((await rights()).count).toBe(true)
    expect((await editor(change)).errors).toBeFalsy()
    expect(stock()).toBe('901')
  } finally {
    await admin('mutation{restrictions(' + scope + ',delete:true){id}}')
    sql('update app_products set stock=' + original + ' where id=1')
  }
})

test('角色限制只锁定选中的字段，其他列仍可修改和统计', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const original = sql('select stock from app_products where id=1')
  const price = sql('select price from app_products where id=1')
  const clear =
    'mutation{restrictions(where:{role:{eq:"editor"},collection:{eq:"products"}},delete:true){id}}'
  const add = (op: string, field: string) =>
    admin(
      `mutation{restrictions(insert:{role:"editor",collection:"products",operation:"${op}",fieldName:"${field}"}){id}}`,
    )
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '角色限制' }).click()
  try {
    await button(p, '新增').click()
    await p.getByLabel('受限角色').selectOption('editor')
    await p.getByLabel('目标集合').selectOption('products')
    await p.getByLabel('限制类型').selectOption('update')
    const field = p.getByLabel('受限字段')
    await expect(field).toHaveValue('*')
    await field.selectOption({ label: '价格' })
    await p.getByLabel('限制类型').selectOption('delete')
    await expect(field).toHaveValue('')
    await expect(field.locator('option[value=price]')).toHaveCount(0)
    await p.getByLabel('限制类型').selectOption('update')
    await field.selectOption('price')
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('价格')
    expect(
      sql("select field_name from app_restrictions where collection='products' and role='editor'"),
    ).toBe('price')
    expect((await add('delete', 'price')).errors).toBeTruthy()
    expect((await add('update', 'body')).errors).toBeTruthy()
    expect((await add('update', 'categoryId')).errors).toBeFalsy()
    expect((await add('update', 'weightGrams')).errors).toBeFalsy()
    expect((await add('aggregate', 'price')).errors).toBeFalsy()
    expect((await add('create', 'price')).errors).toBeFalsy()
    const permissions = await editor(`{
      cms { name canCreate fields { name writable metrics } }
      cmsItemPermissions(collection:products,id:1){ update }
    }`)
    const products = permissions.data.cms.find((c: any) => c.name === 'products')
    expect(products.canCreate).toBe(false)
    const editable = products.fields.filter((f: any) => f.writable).map((f: any) => f.name)
    expect(editable).toContain('stock')
    expect(editable).toContain('material')
    for (const key of ['price', 'weightGrams', 'categoryId']) {
      expect(editable).not.toContain(key)
      expect(permissions.data.cmsItemPermissions.update).not.toContain(key)
    }
    expect(products.fields.find((f: any) => f.name === 'price').metrics).toEqual([])
    for (const doc of [
      'mutation{products(id:1,update:{price:765}){id}}',
      'mutation{products(id:1,update:{category:{connect:3}}){id}}',
      'mutation{products(id:1,update:{mergeSpecs:{weightGrams:100}}){id}}',
      'mutation{products(changes:[{id:1,patch:{stock:902}},{id:2,patch:{price:99}}]){id}}',
      'mutation{products(insert:{name:"denied",price:99}){id}}',
      '{products{sumPrice}}',
      inventorySpread,
      conditionalValue,
      '{products{aggregate(expr:{sum:{mul:[{column:stock},{column:price}]}})}}',
    ])
      expect((await editor(doc)).errors[0].message, doc).toBe('access denied')
    expect(sql('select stock from app_products where id=1')).toBe(original)
    expect(sql('select price from app_products where id=1')).toBe(price)
    expect((await editor('{products{sumStock countRows}}')).errors).toBeFalsy()
    await button(p, '切换账号').click()
    await login(p)
    await p.getByRole('link', { name: '商品' }).click()
    await expect(button(p, '新增')).toHaveCount(0)
    await p
      .getByText(sql('select name from app_products where id=1'), {
        exact: true,
      })
      .first()
      .click()
    await expect(p.getByRole('spinbutton', { name: /价格/ })).toHaveCount(0)
    await p.getByRole('spinbutton', { name: /库存/ }).fill('902')
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    await expect.poll(() => sql('select stock from app_products where id=1')).toBe('902')
    expect(sql('select price from app_products where id=1')).toBe(price)
  } finally {
    await admin(clear)
    sql('update app_products set stock=' + original + ',price=' + price + ' where id=1')
  }
})

test('角色访问限制覆盖明细、计算、关联和聚合，撤销后恢复', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const clear =
    'mutation{restrictions(where:{role:{eq:"editor"},collection:{eq:"products"},operation:{eq:"access"}},delete:true){id}}'
  const stock = sql('select stock from app_products where id=1')
  const price = sql('select price from app_products where id=1')
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '角色限制' }).click()
  try {
    await button(p, '新增').click()
    await p.getByLabel('受限角色').selectOption('editor')
    await p.getByLabel('目标集合').selectOption({ label: '商品' })
    await p.getByLabel('限制类型').selectOption({ label: '访问' })
    await p.getByLabel('受限字段').selectOption({ label: '价格' })
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('价格')
    expect(
      sql(
        "select field_name from app_restrictions where tenant_id='A' and role='editor' and collection='products' and operation='access'",
      ),
    ).toBe('price')
    for (const q of [
      '{products(id:1){cost:price}}',
      '{products{discounted(percent:10)}}',
      '{products{coverDescription(where:{price:{gt:1}})}}',
      '{products(orderBy:{price:desc}){id}}',
      '{products(where:{price:{gt:0}}){countRows}}',
      '{products{sumPrice}}',
      '{categories{products{price}}}',
      'mutation{products(id:1,update:{stock:905}){price}}',
      'mutation{products(id:1,update:{price:905}){id}}',
    ])
      expect((await editor(q)).errors[0].message, q).toBe('access denied')
    expect(sql('select stock from app_products where id=1')).toBe(stock)
    expect(sql('select price from app_products where id=1')).toBe(price)
    const rights = async () =>
      (await editor('{cms{name canCreate fields{name}}}')).data.cms.find(
        (c: any) => c.name === 'products',
      )
    const products = await rights()
    expect(products.canCreate).toBe(false)
    expect(products.fields.map((f: any) => f.name)).not.toContain('price')
    expect((await editor('{products(id:1){stock}}')).data.products[0].stock).toEqual(Number(stock))
    await button(p, '切换账号').click()
    await login(p)
    await p.getByRole('link', { name: '商品' }).click()
    await expect(p.locator('tbody')).toContainText(sql('select name from app_products where id=1'))
    await expect(p.locator('thead')).not.toContainText('价格')
    expect(
      (
        await admin(
          'mutation{restrictions(insert:{role:"editor",collection:"products",operation:"access"}){id}}',
        )
      ).errors,
    ).toBeFalsy()
    expect(await rights()).toBeUndefined()
    for (const q of ['{products{countRows}}', '{lowStock{id}}', '{categories{products{id}}}'])
      expect((await editor(q)).errors[0].message, q).toBe('access denied')
    expect((await admin(clear)).errors).toBeFalsy()
    expect(String((await editor('{products(id:1){price}}')).data.products[0].price)).toBe(price)
    await p.getByRole('link', { name: '权限概览' }).click()
    await button(p, '刷新权限').click()
    await p.getByRole('link', { name: '商品' }).click()
    await expect(p.locator('thead')).toContainText('价格')
  } finally {
    await admin(clear)
  }
})

test('角色行范围限制商品分类并自动预设新增值', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const clear =
    'mutation{restrictions(where:{role:{eq:"editor"},operation:{eq:"scope"}},delete:true){id}}'
  const target = "tenant_id='A' AND category_id=3"
  const stock = sql('select stock from app_products where id=1')
  const other = (
    await admin('mutation{products(insert:{name:"范围外商品",price:5,category:{connect:2}}){id}}')
  ).data.products[0].id
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '角色限制' }).click()
    await button(p, '新增').click()
    await p.getByLabel('受限角色').selectOption('editor')
    const collection = p.getByLabel('目标集合')
    await collection.selectOption('products')
    await p.getByLabel('限制类型').selectOption({ label: '行范围' })
    await p.getByLabel('限定分类').selectOption({ label: '生活' })
    await collection.selectOption('comments')
    await expect(p.getByText('仅可访问自己发表的评论。')).toBeVisible()
    await expect(p.getByLabel('限定分类')).toHaveCount(0)
    await collection.selectOption('products')
    await expect(p.getByLabel('限定分类')).toHaveValue('')
    await p.getByLabel('限定分类').selectOption({ label: '生活' })
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('行范围')
    expect(
      sql("select category_id from app_restrictions where role='editor' and operation='scope'"),
    ).toBe('3')
    for (const rule of [
      'collection:"products"',
      'collection:"products",category:{connect:4}',
      'collection:"articles"',
      'collection:"comments",fieldName:"body"',
    ])
      expect(
        (
          await admin(
            'mutation{restrictions(insert:{role:"reader",operation:"scope",' + rule + '}){id}}',
          )
        ).errors,
        rule,
      ).toBeTruthy()
    const result = await editor(`{
      products{countRows sumStock}
      lowStock{countRows}
      hidden:products(id:${other}){name}
      categories(id:2){products{countRows}}
      cmsItemPermissions(collection:products,id:${other}){update}
      cms{name fields{name writable creatable}}
    }`)
    expect(result.errors).toBeFalsy()
    expect(result.data.products).toEqual([
      {
        countRows: sql('select count(*) from app_products where ' + target),
        sumStock: sql('select sum(stock) from app_products where ' + target),
      },
    ])
    expect(result.data.lowStock[0].countRows).toBe(
      sql('select count(*) from app_products where stock<20 and ' + target),
    )
    expect(result.data.hidden).toEqual([])
    expect(result.data.categories[0].products[0].countRows).toBe('0')
    expect(result.data.cmsItemPermissions).toBeNull()
    const fields = result.data.cms.find((c: any) => c.name === 'products').fields
    expect(fields.find((f: any) => f.name === 'categoryId')).toMatchObject({
      writable: false,
      creatable: false,
    })
    for (const q of [
      'mutation{products(id:1,update:{category:{connect:2}}){id}}',
      'mutation{products(insert:{name:"逃逸",price:1,category:{connect:2}}){id}}',
      `mutation{setProductTags(changes:[{id:${other},ids:[]}])}`,
      `mutation{products(changes:[{id:1,patch:{stock:910}},{id:${other},patch:{stock:910}}]){id}}`,
    ])
      expect((await editor(q)).errors, q).toBeTruthy()
    expect(sql('select stock from app_products where id=1')).toBe(stock)
    expect((await editor(`mutation{products(id:${other},delete:true){id}}`)).data.products).toEqual(
      [],
    )
    const tenant = await graphql(p, env.CMS_OTHER_TOKEN!, '{products{countRows}}')
    expect(tenant.data.products[0].countRows).toBe(
      sql("select count(*) from app_products where tenant_id='B'"),
    )
    await button(p, '切换账号').click()
    await login(p)
    await p.getByRole('link', { name: '商品' }).click()
    await expect(p.locator('tbody')).toContainText(sql('select name from app_products where id=1'))
    await expect(p.locator('tbody')).not.toContainText('范围外商品')
    await button(p, '新增').click()
    await expect(p.getByRole('dialog').getByLabel('分类')).toHaveCount(0)
    await p.getByLabel('商品名').fill('范围内商品')
    await p.getByLabel('价格').fill('62')
    await button(p, '保存').click()
    await expect(p.getByText('范围内商品', { exact: true })).toBeVisible()
    expect(sql("select category_id from app_products where name='范围内商品'")).toBe('3')
    expect((await admin(clear)).errors).toBeFalsy()
    expect((await editor(`{products(id:${other}){name}}`)).data.products).toEqual([
      { name: '范围外商品' },
    ])
  } finally {
    await admin(clear)
    await admin('mutation{products(where:{name:{in:["范围内商品","范围外商品"]}},delete:true){id}}')
  }
})

test('活动按当时分类过滤，关联商品按当前权限显示', async ({ page: p }) => {
  const admin = (doc: string) => graphql(p, env.CMS_ADMIN_TOKEN!, doc)
  const publisher = (doc: string) => graphql(p, env.CMS_PUBLISHER_TOKEN!, doc)
  const events = `{events(where:{label:{contains:"范围日志"}},orderBy:{id:asc}){
    label event item{...on Products{name}}
  }}`
  expect(validate(schema, parse('{events{categoryAtEvent}}'))).not.toHaveLength(0)
  const initial = await admin(`mutation{
    rule:restrictions(insert:{role:"publisher",collection:"products",operation:"scope",category:{connect:3}}){id}
    a:articles(insert:{title:"范围日志文章"}){id}
    b:products(insert:{name:"范围日志茶杯",price:5,category:{connect:3}}){id}
    c:products(insert:{name:"范围日志背包",price:2,category:{connect:2}}){id}
    d:products(insert:{name:"范围日志未分类",price:2}){id}
  }`)
  expect(initial.errors).toBeFalsy()
  const { rule, a, b, c, d } = initial.data
  const item = b[0].id
  const move = async (category: number, name: string) => {
    const res = await admin(
      `mutation{products(id:${item},update:{name:"${name}",category:{connect:${category}}}){id}}`,
    )
    expect(res.errors).toBeFalsy()
  }
  try {
    const hidden = sql(
      `select id from app_events where collection='products' and item_id=${c[0].id} and event='INSERT'`,
    )
    expect((await publisher(`{events(id:${hidden}){label}}`)).data.events).toEqual([])
    await login(p, env.CMS_PUBLISHER_TOKEN)
    await p.getByRole('link', { name: '活动记录' }).click()
    const table = p.getByRole('table')
    await expect(table.getByRole('link', { name: '范围日志茶杯' })).toBeVisible()
    await expect(table.getByRole('link', { name: '范围日志文章' })).toBeVisible()
    await expect(table).not.toContainText('范围日志背包')
    await expect(table).not.toContainText('范围日志未分类')
    await move(2, '范围日志移出')
    await expect(table.getByRole('link', { name: '范围日志茶杯' })).toHaveCount(0)
    await expect(table).toContainText('范围日志茶杯')
    await expect(table).not.toContainText('范围日志移出')
    const moved = await publisher(events)
    expect(moved.errors).toBeFalsy()
    expect(moved.data.events.map((e: any) => e.label).sort()).toEqual([
      '范围日志文章',
      '范围日志茶杯',
    ])
    expect(moved.data.events.find((e: any) => e.label === '范围日志茶杯').item).toBeNull()
    await move(3, '范围日志移入')
    const snapshot = '{events(where:{label:{eq:"范围日志移入"}}){changes{field before after}}}'
    expect((await publisher(snapshot)).data.events).toEqual([{ changes: [] }])
    expect((await admin(snapshot)).data.events[0].changes).toContainEqual({
      field: 'name',
      before: '范围日志移出',
      after: '范围日志移入',
    })
    await expect(table.getByRole('link', { name: '范围日志移入' })).toHaveCount(2)
    expect((await admin(`mutation{products(id:${item},delete:true){id}}`)).errors).toBeFalsy()
    await expect(table.getByRole('link', { name: '范围日志移入' })).toHaveCount(0)
    const expected = sql(
      "select count(*) from app_events where tenant_id='A' and label like '范围日志%' and (collection<>'products' or category_at_event=3)",
    )
    expect(expected).toBe('4')
    const result = await publisher('{events(where:{label:{contains:"范围日志"}}){countRows}}')
    expect(result.data.events[0].countRows).toBe(expected)
    const deleted = (await publisher(events)).data.events
    expect(deleted.filter((e: any) => e.event === 'DELETE')).toEqual([
      { label: '范围日志移入', event: 'DELETE', item: null },
    ])
    expect(
      (await admin(`mutation{restrictions(id:${rule[0].id},update:{category:{connect:2}}){id}}`))
        .errors,
    ).toBeFalsy()
    await expect(table.getByRole('link', { name: '范围日志背包' })).toBeVisible()
    await expect(table).not.toContainText('范围日志茶杯')
    await expect(table).not.toContainText('范围日志移入')
    expect((await publisher(events)).data.events.map((e: any) => e.label).sort()).toEqual([
      '范围日志文章',
      '范围日志移出',
      '范围日志背包',
    ])
  } finally {
    await admin(`mutation{
      restrictions(id:${rule[0].id},delete:true){id}
      articles(id:${a[0].id},delete:true){id}
      products(where:{id:{in:[${item},${c[0].id},${d[0].id}]}},delete:true){id}
    }`)
  }
})

test('关联替换权限按记录复核，标签撤权后不可保存', async ({ page: p, browser }) => {
  const admin = await browser.newPage()
  const query = '{cmsItemPermissions(collection:products,id:1){memberships}}'
  expect(validate(schema, parse(query))).toEqual([])
  const read = async (token: string) => (await graphql(p, token, query)).data.cmsItemPermissions
  const stored = () => sql('select tag_id from app_product_tags where product_id=1 order by tag_id')
  const original = stored()
  const restriction =
    "collection='products' and role='editor' and operation='access' and field_name='tags'"
  let id = ''
  try {
    await login(p)
    expect(await read(env.CMS_READER_TOKEN!)).toEqual({ memberships: [] })
    expect(await read(env.CMS_EDITOR_TOKEN!)).toEqual({
      memberships: ['tags'],
    })
    await p.getByRole('link', { name: '权限概览' }).click()
    const products = p.locator('main details').filter({ hasText: 'products' })
    await products.locator('summary').click()
    await expect(products.locator('dd').last()).toHaveText('标签')
    await p.goto('/#/products/1')
    const panel = p.locator('details').filter({ hasText: '我的权限' })
    await panel.locator('summary').click()
    await expect(panel.locator('dd').last()).toHaveText('标签')
    await panel.locator('summary').click()
    await login(admin, env.CMS_ADMIN_TOKEN)
    await admin.getByRole('link', { name: '角色限制' }).click()
    await button(admin, '新增').click()
    await admin.getByLabel('受限角色').selectOption('editor')
    await admin.getByLabel('目标集合').selectOption('products')
    await admin.getByLabel('限制类型').selectOption('update')
    const field = admin.getByLabel('受限字段')
    await expect(field.locator('option[value=tags]')).toHaveCount(0)
    await admin.getByLabel('限制类型').selectOption('access')
    await field.selectOption({ label: '标签' })
    await button(admin, '保存').click()
    await expect(admin.getByRole('dialog')).toHaveCount(0)
    id = sql('select id from app_restrictions where ' + restriction)
    expect(id).toMatch(/^\d+$/)
    await expect(admin.locator('tbody')).toContainText('标签')
    await panel.locator('summary').click()
    await expect(panel.locator('dd').last()).toHaveText('无')
    expect(await read(env.CMS_EDITOR_TOKEN!)).toEqual({ memberships: [] })
    expect(
      (
        await graphql(
          p,
          env.CMS_EDITOR_TOKEN!,
          'mutation{setProductTags(changes:[{id:1,ids:[2]}])}',
        )
      ).errors,
    ).toBeTruthy()
    expect(stored()).toBe(original)
    await panel.locator('summary').click()
    const result = await graphql(
      admin,
      env.CMS_ADMIN_TOKEN!,
      `mutation{restrictions(id:${id},delete:true){id}}`,
    )
    expect(result.errors).toBeUndefined()
    id = ''
    await panel.locator('summary').click()
    await expect(panel.locator('dd').last()).toHaveText('标签')
    await p.keyboard.press('Escape')
    await expect(p).toHaveURL(/#\/products$/)
    await button(p, 'English').click()
    await p.goto('/#/products/1')
    const english = p.locator('details').filter({ hasText: 'My permissions' })
    await english.locator('summary').click()
    await expect(english.getByText('Editable relationships')).toBeVisible()
    await expect(english.locator('dd').last()).toHaveText('Tags')
  } finally {
    if (id)
      await graphql(admin, env.CMS_ADMIN_TOKEN!, `mutation{restrictions(id:${id},delete:true){id}}`)
    await admin.close()
  }
})

test('权限概览按账号显示授权集合和字段', async ({ page: p }) => {
  await login(p)
  const nav = p.getByRole('link', { name: '权限概览' })
  await nav.click()
  const search = p.getByLabel('搜索集合')
  await search.fill('articles')
  const section = p.locator('main details').filter({ hasText: 'articles' })
  await section.locator('summary').click()
  await expect(section.locator('dd').nth(2)).toContainText('文章标题')
  await expect(section.locator('summary')).toContainText('提交审核')
  await search.fill('accounts')
  await expect(p.locator('main details')).toHaveCount(0)
  await button(p, '刷新权限').click()
  await expect(section).toBeVisible()
  await button(p, '切换账号').click()
  await login(p, env.CMS_READER_TOKEN)
  await nav.click()
  await search.fill('articles')
  await section.locator('summary').click()
  await expect(section.locator('dd').nth(2)).toHaveText('无')
  await expect(section.locator('summary')).not.toContainText('提交审核')
  await button(p, 'EN').click()
  await expect(p.getByRole('heading', { name: 'Permissions' })).toBeVisible()
  await expect(section.locator('dd').nth(2)).toHaveText('None')
})

test('仪表盘批量名单保留半选并在角色冲突时回滚读者和范围', async ({ page: p }) => {
  await login(p)
  const edit = (body: string) => graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{${body}}`)
  const first = '批量名单甲'
  const second = '批量名单乙'
  const created = await edit(`dashboards(insert:[{name:"${first}"},{name:"${second}"}]){id name}`)
  const id = (name: string) =>
    created.data.dashboards.find((r: { name: string }) => r.name === name).id
  const a = id(first),
    b = id(second)
  const roles = (board: string, before: string, after: string) =>
    `setDashboardRoles(changes:[{id:${board},expectedIds:[${before}],ids:[${after}]}])`
  const state = () =>
    sql(`select count(*) from app_dashboards where id in (${a},${b}) and audience='selected'`)
  const readers = () =>
    sql(
      `select dashboard_id from app_dashboard_members where dashboard_id in (${a},${b}) and account_id='reader' order by dashboard_id`,
    )
  const role = p.getByRole('checkbox', { name: 'reader', exact: true })
  const account = p.getByRole('checkbox', { name: '内容读者', exact: true })
  const open = async () => {
    await button(p, '批量管理').click()
    await p.getByRole('combobox', { name: '批量操作', exact: true }).selectOption('update')
    for (const name of [first, second]) await p.getByRole('checkbox', { name }).check()
    await p.getByRole('combobox', { name: '共享范围', exact: true }).selectOption('selected')
    await expect(role).toHaveJSProperty('indeterminate', true)
  }
  try {
    expect((await edit(roles(a, '', '1'))).data).toEqual({ setDashboardRoles: 1 })
    await p.getByRole('link', { name: '仪表盘' }).click()
    await open()
    await account.check()
    expect((await edit(roles(b, '', '1'))).data).toEqual({ setDashboardRoles: 1 })
    await button(p, '保存').click()
    await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
    expect(state()).toBe('0')
    expect(readers()).toBe('')
    await button(p, '取消').click()
    expect((await edit(roles(b, '1', ''))).data).toEqual({ setDashboardRoles: 0 })
    await open()
    await account.check()
    await button(p, '保存').click()
    await expect(account).toHaveCount(0)
    expect(state()).toBe('2')
    expect(readers().split('\n').sort()).toEqual([a, b].sort())
    expect(
      sql(`select dashboard_id from app_dashboard_roles where dashboard_id in (${a},${b})`),
    ).toBe(a)
    await open()
    await expect(account).toBeChecked()
    await account.uncheck()
    await role.check()
    await button(p, '保存').click()
    await expect(account).toHaveCount(0)
    expect(readers()).toBe('')
    expect(
      sql(
        `select count(*) from app_dashboard_roles where dashboard_id in (${a},${b}) and role_id=1`,
      ),
    ).toBe('2')
  } finally {
    expect(
      (await edit(`dashboards(where:{id:{in:[${a},${b}]}},delete:true,expectedCount:2){id}`))
        .errors,
    ).toBeFalsy()
  }
})

test('仪表盘指定角色按直接分配授权，成员冲突回滚并实时撤权', async ({ page: p, browser }) => {
  const admin = (body: string) => graphql(p, env.CMS_ADMIN_TOKEN!, `mutation{${body}}`)
  const edit = (body: string) => graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{${body}}`)
  const assign = async (role: string) => {
    expect(
      (await admin(`accounts(id:"reader",update:{role:"${role}"}){role}`)).data.accounts,
    ).toEqual([{ role }])
  }
  await login(p)
  const reader = await browser.newPage()
  const created = await admin('roles(insert:{name:"BoardTeam",parentId:1}){id}')
  const role = created.data.roles[0].id
  const board = await edit('dashboards(insert:{name:"角色报表",audience:"editors"}){id}')
  const id = board.data.dashboards[0].id
  const roles = () => sql(`select role_id from app_dashboard_roles where dashboard_id=${id}`)
  const doc = `{dashboards(id:${id}){name} panels(where:{dashboardId:{eq:${id}}}){countRows}}`
  const read = async (token = env.CMS_READER_TOKEN!) => (await graphql(p, token, doc)).data
  const hidden = { dashboards: [], panels: [{ countRows: '0' }] }
  const visible = { dashboards: [{ name: '角色报表' }], panels: [{ countRows: '1' }] }
  const set = (before: string, after: string) =>
    `setDashboardRoles(changes:[{id:${id},expectedIds:[${before}],ids:[${after}]}])`
  try {
    expect(
      (
        await edit(
          `panels(insert:{dashboard:{connect:${id}},title:"指定角色指标",source:"products",metric:"countRows"}){id}`,
        )
      ).errors,
    ).toBeFalsy()
    expect((await edit(set('', '4'))).errors).toBeTruthy()
    expect(
      (await graphql(p, env.CMS_READER_TOKEN!, `mutation{${set('', role)}}`)).errors,
    ).toBeTruthy()
    expect(roles()).toBe('')
    await login(reader, env.CMS_READER_TOKEN)
    for (const page of [p, reader]) await page.getByRole('link', { name: '仪表盘' }).click()
    await p.getByLabel('选择仪表盘').selectOption(id)
    await button(p, '编辑仪表盘').click()
    await p.getByLabel('共享范围').selectOption('selected')
    const group = p.getByRole('checkbox', { name: 'BoardTeam', exact: true })
    await group.check()
    await button(p, '保存').click()
    await expect(p.getByLabel('共享范围')).toHaveCount(0)
    expect(roles()).toBe(role)
    expect(await read()).toEqual(hidden)
    await assign('BoardTeam')
    await expect(reader.getByText('指定角色指标')).toBeVisible()
    expect(await read()).toEqual(visible)
    expect(await read(env.CMS_OTHER_TOKEN!)).toEqual(hidden)
    await button(p, '编辑仪表盘').click()
    await expect(group).toBeChecked()
    await p.getByRole('checkbox', { name: '内容读者' }).check()
    await p.getByLabel('仪表盘名称').fill('必须回滚')
    expect((await edit(set(role, '1'))).data).toEqual({ setDashboardRoles: 1 })
    await expect(reader.getByText('指定角色指标')).toHaveCount(0)
    expect(await read()).toEqual(hidden)
    await button(p, '保存').click()
    await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
    expect(sql(`select name from app_dashboards where id=${id}`)).toBe('角色报表')
    expect(sql(`select count(*) from app_dashboard_members where dashboard_id=${id}`)).toBe('0')
    expect(roles()).toBe('1')
    await assign('reader')
    await expect(reader.getByText('指定角色指标')).toBeVisible()
    expect(await read()).toEqual(visible)
  } finally {
    await reader.close()
    await admin('accounts(id:"reader",update:{role:"reader"}){id}')
    await edit(`dashboards(id:${id},delete:true){id}`)
    await admin(`roles(id:${role},delete:true){id}`)
  }
  expect(roles()).toBe('')
})

test('仪表盘共享范围同时限制面板列表、主键读取和计数', async ({ page: p, browser }) => {
  await login(p)
  const reader = await browser.newPage()
  const boards = (page: Page) => page.getByRole('link', { name: '仪表盘' })
  await boards(p).click()
  await button(p, '新建仪表盘').click()
  await p.getByLabel('仪表盘名称').fill('编辑部仪表盘')
  await p.getByLabel('共享范围').selectOption('editors')
  await button(p, '保存').click()
  await button(p, '添加面板').click()
  await p.getByLabel('面板标题').fill('内部文章数量')
  await p.getByLabel('数据源').selectOption('articles')
  await button(p, '保存').click()
  await expect(p.getByText('内部文章数量')).toBeVisible()
  const id = await p.getByLabel('选择仪表盘').inputValue()
  try {
    const panel = sql("select id from app_panels where title='内部文章数量'")
    const doc = `{dashboards(id:${id}){name} panels(id:${panel}){title} total:panels(where:{dashboardId:{eq:${id}}}){countRows}}`
    const hidden = { dashboards: [], panels: [], total: [{ countRows: '0' }] }
    const visible = {
      dashboards: [{ name: '编辑部仪表盘' }],
      panels: [{ title: '内部文章数量' }],
      total: [{ countRows: '1' }],
    }
    const read = async (token: string) => (await graphql(p, token, doc)).data
    expect(await read(env.CMS_READER_TOKEN!)).toEqual(hidden)
    expect(await read(env.CMS_PUBLISHER_TOKEN!)).toEqual(visible)
    await login(reader, env.CMS_READER_TOKEN)
    await boards(reader).click()
    await expect(reader.getByText('暂无面板')).toBeVisible()
    const share = async (value: string) => {
      await button(p, '编辑仪表盘').click()
      await p.getByLabel('共享范围').selectOption(value)
      await button(p, '保存').click()
      await expect(p.getByLabel('共享范围')).toHaveCount(0)
      expect(sql('select audience from app_dashboards where id=' + id)).toBe(value)
    }
    const set = `setDashboardReaders(changes:[{id:${id},expectedIds:[],ids:["reader"]}])`
    const edit = (doc: string) => graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{${doc}}`)
    const member = () =>
      sql('select account_id from app_dashboard_members where dashboard_id=' + id)
    const count = () => sql('select count(*) from app_dashboard_members where dashboard_id=' + id)
    expect((await graphql(p, env.CMS_READER_TOKEN!, `mutation{${set}}`)).errors).toBeTruthy()
    expect(
      (
        await graphql(
          p,
          env.CMS_READER_TOKEN!,
          `
            {
              dashboardReaders {
                id
                name
              }
            }
          `,
        )
      ).errors,
    ).toBeTruthy()
    expect(
      (
        await edit(
          `dashboards(id:${id},update:{audience:"selected"}){id} setDashboardReaders(changes:[{id:${id},expectedIds:[],ids:["other"]}])`,
        )
      ).errors,
    ).toBeTruthy()
    expect(sql('select audience from app_dashboards where id=' + id)).toBe('editors')
    expect(count()).toBe('0')
    const choice = p.getByRole('checkbox', { name: '内容读者' })
    await button(p, '编辑仪表盘').click()
    await p.getByLabel('共享范围').selectOption('selected')
    await expect(choice).not.toBeChecked()
    await expect(p.getByRole('checkbox', { name: '另一工作区编辑' })).toHaveCount(0)
    await choice.check()
    await button(p, '保存').click()
    await expect(reader.getByText('内部文章数量')).toBeVisible()
    expect(count()).toBe('1')
    expect(member()).toBe('reader')
    expect(await read(env.CMS_READER_TOKEN!)).toEqual(visible)
    expect(await read(env.CMS_OTHER_TOKEN!)).toEqual(hidden)
    const picker = reader.getByLabel('选择仪表盘', { exact: true })
    let indicatorRequests = 0
    reader.on('request', (req) => {
      if (req.resourceType() === 'fetch' && req.postData()?.includes('query Indicators'))
        indicatorRequests++
    })
    const second = await edit('dashboards(insert:{name:"另一份报表",audience:"team"}){id}')
    const other = second.data.dashboards[0].id
    try {
      const options = picker.locator('option')
      await expect(options).toHaveText(['编辑部仪表盘', '另一份报表'])
      expect(
        (await edit(`dashboards(id:${other},update:{name:"另一份报表改名"}){id}`)).data.dashboards,
      ).toEqual([{ id: other }])
      await expect(options).toHaveText(['编辑部仪表盘', '另一份报表改名'])
      expect(
        (await edit(`dashboards(id:${other},update:{audience:"editors"}){id}`)).data.dashboards,
      ).toEqual([{ id: other }])
      await expect(options).toHaveText(['编辑部仪表盘'])
      await expect(picker).toHaveValue(id)
      await expect(reader.getByText('内部文章数量')).toBeVisible()
      expect(indicatorRequests).toBe(0)
      expect(sql('select audience from app_dashboards where id=' + other)).toBe('editors')
    } finally {
      await edit(`dashboards(id:${other},delete:true){id}`)
    }
    await button(p, '编辑仪表盘').click()
    await expect(choice).toBeChecked()
    await p.getByLabel('仪表盘名称').fill('不可提交')
    expect(
      (await edit(`setDashboardReaders(changes:[{id:${id},expectedIds:["reader"],ids:[]}])`)).data,
    ).toEqual({ setDashboardReaders: 0 })
    await expect(reader.getByText('内部文章数量')).toHaveCount(0)
    await button(p, '保存').click()
    await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
    expect(count()).toBe('0')
    expect(sql('select name from app_dashboards where id=' + id)).toBe('编辑部仪表盘')
    expect(await read(env.CMS_READER_TOKEN!)).toEqual(hidden)
    await button(p, '取消').click()
    expect((await edit(set)).data).toEqual({ setDashboardReaders: 1 })
    await expect(reader.getByText('内部文章数量')).toBeVisible()
    await button(p, '编辑仪表盘').click()
    await expect(choice).toBeChecked()
    await choice.uncheck()
    await button(p, '保存').click()
    await expect(reader.getByText('内部文章数量')).toHaveCount(0)
    expect(count()).toBe('0')
    await share('team')
    await expect(reader.getByText('内部文章数量')).toBeVisible()
    expect(await read(env.CMS_READER_TOKEN!)).toEqual(visible)
    expect(await read(env.CMS_OTHER_TOKEN!)).toEqual(hidden)
    expect(
      (
        await graphql(
          p,
          env.CMS_READER_TOKEN!,
          `mutation{dashboards(id:${id},update:{audience:"editors"}){id}}`,
        )
      ).errors,
    ).toBeTruthy()
    await share('editors')
    await expect(reader.getByText('内部文章数量')).toHaveCount(0)
    await expect(
      reader.getByLabel('选择仪表盘').locator('option', { hasText: '编辑部仪表盘' }),
    ).toHaveCount(0)
    expect(await read(env.CMS_READER_TOKEN!)).toEqual(hidden)
    await share('team')
    await expect(reader.getByText('内部文章数量')).toBeVisible()
    let release!: () => void
    const held = new Promise<void>((resolve) => (release = resolve))
    let pending = false
    await reader.route('**/graphql', async (route) => {
      if (!route.request().postDataJSON()?.query?.startsWith('query Indicators'))
        return route.continue()
      const response = await route.fetch()
      pending = true
      await held
      await route.fulfill({ response })
    })
    try {
      await button(reader, '刷新').click()
      await expect.poll(() => pending).toBe(true)
      await expect(reader.getByText('内部文章数量')).toBeVisible()
      await share('editors')
      await expect(reader.getByText('内部文章数量')).toHaveCount(0)
      await expect(reader.getByLabel('选择仪表盘')).toHaveCount(0)
    } finally {
      release()
    }
    await reader.unrouteAll({ behavior: 'wait' })
    await expect(reader.getByText('暂无面板')).toBeVisible()
    await expect(reader.getByText('内部文章数量')).toHaveCount(0)
  } finally {
    await reader.close()
    await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{dashboards(id:${id},delete:true){id}}`)
  }
  expect(sql('select count(*) from app_panels where dashboard_id=' + id)).toBe('0')
})

test('评论面板按日补零跨闰日，按月和按年跨年，刷新与撤销', async ({ page: p }) => {
  await login(p)
  const article = sql("select min(id) from app_articles where tenant_id='A'")
  const dates = ['2022-12-01', '2024-02-28', '2024-03-01', '2024-03-01']
  sql(
    'insert into app_comments(tenant_id,article_id,author,body,created_at) values ' +
      dates.map((date) => `('A',${article},'editor','补零验收','${date} 00:00:00')`).join(','),
  )
  try {
    await p.getByRole('link', { name: '仪表盘' }).click()
    await button(p, '新建仪表盘').click()
    await p.getByLabel('仪表盘名称').fill('补零验收')
    await button(p, '保存').click()
    await button(p, '添加面板').click()
    await p.getByLabel('面板标题').fill('日历补零')
    await p.getByLabel('数据源').selectOption('comments')
    const dimension = p.getByLabel('分组')
    await dimension.selectOption('createdAt:day')
    const fill = p.getByRole('checkbox', { name: /空缺时段补零/ })
    await fill.click()
    await button(p, '添加条件').click()
    const rule = p.locator('.rule')
    await rule.locator('select').first().selectOption('body')
    await rule.locator('select').nth(1).selectOption('eq')
    await rule.locator('input').fill('补零验收')
    await button(p, '保存').click()
    const dots = p.getByRole('img', { name: '时间趋势' }).locator('circle title')
    await expect(dots).toHaveCount(20)
    await expect(dots.nth(18)).toHaveText('2024-02-29 · 0')
    await expect(dots.last()).toHaveText('2024-03-01 · 2')
    expect(
      sql(
        "select count(*) from app_comments where body='补零验收' and created_at>='2024-02-29' and created_at<'2024-03-01'",
      ),
    ).toBe('0')
    await p.reload()
    await expect(dots.nth(18)).toHaveText('2024-02-29 · 0')
    for (const [unit, size, previous, last] of [
      ['minute', 20, '2024-02-29T23:59 · 0', '2024-03-01T00:00 · 2'],
      ['hour', 20, '2024-02-29T23:00 · 0', '2024-03-01T00:00 · 2'],
      ['week', 20, '2024-02-19 · 0', '2024-02-26 · 3'],
      ['month', 16, '2024-02 · 1', '2024-03 · 2'],
      ['quarter', 6, '2023-Q4 · 0', '2024-Q1 · 3'],
      ['year', 3, '2023 · 0', '2024 · 3'],
    ] as const) {
      await button(p, '编辑面板').click()
      await expect(fill).toBeChecked()
      await dimension.selectOption('createdAt:' + unit)
      await button(p, '保存').click()
      await expect(dots).toHaveCount(size)
      await expect(dots.nth(size - 2)).toHaveText(previous)
      await expect(dots.last()).toHaveText(last)
    }
    await expect(dots).toHaveText(['2022 · 1', '2023 · 0', '2024 · 3'])
    await button(p, '编辑面板').click()
    await fill.click()
    await button(p, '保存').click()
    await expect(dots).toHaveText(['2022 · 1', '2024 · 3'])
  } finally {
    sql("delete from app_dashboards where name='补零验收' and tenant_id='A'")
    sql("delete from app_comments where body='补零验收' and tenant_id='A'")
  }
})

test('时间面板自定义日期范围包含闰日末秒，拒绝倒置，支持单边和清除', async ({ page: p }) => {
  await login(p)
  const article = sql("select min(id) from app_articles where tenant_id='A'")
  const dates = [
    '2024-02-28 23:59:59',
    '2024-02-29 00:00:00',
    '2024-02-29 23:59:59',
    '2024-03-01 00:00:00',
  ]
  sql(
    'insert into app_comments(tenant_id,article_id,author,body,created_at) values ' +
      dates.map((date) => `('A',${article},'editor','区间验收','${date}')`).join(','),
  )
  try {
    await p.getByRole('link', { name: '仪表盘' }).click()
    await button(p, '新建仪表盘').click()
    await p.getByLabel('仪表盘名称').fill('区间验收')
    await button(p, '保存').click()
    await button(p, '添加面板').click()
    await p.getByLabel('面板标题').fill('区间验收面板')
    await p.getByLabel('数据源').selectOption('comments')
    await p.getByLabel('分组').selectOption('createdAt:day')
    const start = p.getByLabel('开始日期'),
      end = p.getByLabel('结束日期（含当天）')
    await start.fill('2024-03-01')
    await end.fill('2024-02-29')
    await button(p, '保存').click()
    await expect(p.getByText(/开始日期不能晚于结束日期/)).toBeVisible()
    await start.fill('2024-02-29')
    await button(p, '保存').click()
    const dots = p.getByRole('img', { name: '时间趋势' }).locator('circle title')
    const count = sql(
      "select count(*) from app_comments where tenant_id='A' and created_at>='2024-02-29' and created_at<'2024-03-01'",
    )
    expect(count).toBe('2')
    await expect(dots).toHaveText(['2024-02-29 · ' + count])
    await p.reload()
    await expect(dots).toHaveCount(1)
    await button(p, '编辑面板').click()
    await expect(end).toHaveValue('2024-02-29')
    await start.fill('')
    await button(p, '保存').click()
    await expect(dots.last()).toHaveText('2024-02-29 · 2')
    await expect(dots.nth(-2)).toHaveText('2024-02-28 · 1')
    await button(p, '编辑面板').click()
    await end.fill('')
    await button(p, '保存').click()
    await expect(p.getByLabel('开始日期')).toHaveCount(0)
    expect(
      sql("select count(*) from app_panels where title='区间验收面板' and criteria is null"),
    ).toBe('1')
  } finally {
    sql("delete from app_dashboards where name='区间验收' and tenant_id='A'")
    sql("delete from app_comments where body='区间验收' and tenant_id='A'")
  }
})

test('报表时区按本地午夜分组，跨夏令时刷新滚动窗口', async ({ page: p }) => {
  await login(p)
  const article = sql("select min(id) from app_articles where tenant_id='A'")
  const dates = [
    '2024-03-10 04:59:59',
    '2024-03-10 05:00:00',
    '2024-03-11 03:59:59',
    '2024-03-11 04:00:00',
  ]
  sql(
    'insert into app_comments(tenant_id,article_id,author,body,created_at) values ' +
      dates.map((date) => `('A',${article},'editor','时区验收','${date}')`).join(','),
  )
  try {
    await p.clock.setFixedTime(new Date('2024-03-11T03:59:59Z'))
    await p.getByRole('link', { name: '仪表盘' }).click()
    await button(p, '新建仪表盘').click()
    await p.getByLabel('仪表盘名称').fill('时区验收')
    await button(p, '保存').click()
    await button(p, '添加面板').click()
    await p.getByLabel('面板标题').fill('纽约评论')
    await p.getByLabel('数据源').selectOption('comments')
    await p.getByLabel('分组').selectOption('createdAt:day')
    const zone = p.getByLabel('报表时区')
    await zone.selectOption('America/New_York')
    await button(p, '保存').click()
    await expect(p.getByText(/请为所选时区/)).toBeVisible()
    await p.getByLabel('开始日期').fill('2024-03-10')
    await p.getByLabel('结束日期（含当天）').fill('2024-03-10')
    await button(p, '保存').click()
    const dots = p.getByRole('img', { name: '时间趋势' }).locator('circle title')
    const n = sql(
      "select count(*) from app_comments where tenant_id='A' and created_at>='2024-03-10 05:00:00' and created_at<'2024-03-11 04:00:00'",
    )
    expect(n).toBe('2')
    await expect(dots).toHaveText(['2024-03-10 · ' + n])
    await p.reload()
    await expect(dots).toHaveText(['2024-03-10 · 2'])
    await button(p, '编辑面板').click()
    await expect(zone).toHaveValue('America/New_York')
    await p.getByLabel('日期范围').selectOption('7')
    await button(p, '保存').click()
    await expect(dots).toHaveText(['2024-03-09 · 1', '2024-03-10 · 2'])
    await p.clock.setFixedTime(new Date('2024-03-11T04:00:01Z'))
    await button(p, '刷新').click()
    await expect(dots).toHaveText(['2024-03-09 · 1', '2024-03-10 · 2', '2024-03-11 · 1'])
    await button(p, '编辑面板').click()
    await p.getByLabel('日期范围').selectOption('0')
    await zone.selectOption('Asia/Shanghai')
    await button(p, '保存').click()
    const count = sql(
      "select count(*) from app_comments where tenant_id='A' and created_at>='2024-03-09 16:00:00' and created_at<'2024-03-10 16:00:00'",
    )
    expect(count).toBe('2')
    await expect(dots.filter({ hasText: '2024-03-10' })).toHaveText(['2024-03-10 · ' + count])
    await p.reload()
    await expect(dots.filter({ hasText: '2024-03-11' })).toHaveText(['2024-03-11 · 2'])
    await button(p, '编辑面板').click()
    await expect(zone).toHaveValue('Asia/Shanghai')
    await p.getByLabel('开始日期').fill('2024-03-11')
    await button(p, '保存').click()
    await expect(dots.filter({ hasText: '2024-03-10' })).toHaveCount(0)
    await expect(dots.filter({ hasText: '2024-03-11' })).toHaveText(['2024-03-11 · 2'])
  } finally {
    sql("delete from app_dashboards where name='时区验收' and tenant_id='A'")
    sql("delete from app_comments where body='时区验收' and tenant_id='A'")
  }
})

test('时间面板按 UTC 滚动七天，刷新后跨日重算并排除未来记录', async ({ page: p }) => {
  await login(p)
  const article = sql("select min(id) from app_articles where tenant_id='A'")
  const dates = ['2024-02-23', '2024-02-24', '2024-02-29', '2024-03-01', '2024-03-02']
  sql(
    'insert into app_comments(tenant_id,article_id,author,body,created_at) values ' +
      dates.map((date) => `('A',${article},'editor','滚动验收','${date} 00:00:00')`).join(','),
  )
  try {
    await p.clock.setFixedTime(new Date('2024-03-01T23:59:59Z'))
    await p.getByRole('link', { name: '仪表盘' }).click()
    await button(p, '新建仪表盘').click()
    await p.getByLabel('仪表盘名称').fill('滚动验收')
    await button(p, '保存').click()
    await button(p, '添加面板').click()
    await p.getByLabel('面板标题').fill('过去七天')
    await p.getByLabel('数据源').selectOption('comments')
    await p.getByLabel('分组').selectOption('createdAt:day')
    await p.getByLabel('开始日期').fill('2024-03-01')
    await p.getByLabel('日期范围').selectOption('7')
    await expect(p.getByLabel('开始日期')).toHaveCount(0)
    await button(p, '保存').click()
    const dots = p.getByRole('img', { name: '时间趋势' }).locator('circle title')
    await expect(dots).toHaveText(['2024-02-24 · 1', '2024-02-29 · 1', '2024-03-01 · 1'])
    expect(
      sql(
        "select count(*) from app_comments where tenant_id='A' and created_at>='2024-02-24' and created_at<'2024-03-02'",
      ),
    ).toBe('3')
    await p.clock.setFixedTime(new Date('2024-03-02T00:00:01Z'))
    await button(p, '刷新').click()
    await expect(dots).toHaveText(['2024-02-29 · 1', '2024-03-01 · 1', '2024-03-02 · 1'])
    await button(p, '编辑面板').click()
    await expect(p.getByLabel('日期范围')).toHaveValue('7')
    await p.getByLabel('日期范围').selectOption('0')
    await expect(p.getByLabel('开始日期')).toHaveValue('')
  } finally {
    sql("delete from app_dashboards where name='滚动验收' and tenant_id='A'")
    sql("delete from app_comments where body='滚动验收' and tenant_id='A'")
  }
})
async function inviteReader(p: Page, email: string, name: string, password: string) {
  const link = await invitationLink(email, async () => {
    const result = await graphql(p, env.CMS_ADMIN_TOKEN!, {
      query:
        'mutation($email:[String!]!,$name:String!){inviteUser(email:$email,name:$name,role:"reader")}',
      variables: { email: [email], name },
    })
    expect(result.data?.inviteUser === true).toBe(true)
  })
  const accepted = await graphql(p, '', {
    query: 'mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}',
    variables: { code: link.split('/').at(-1), password },
  })
  expect(accepted.data?.acceptInvite === true).toBe(true)
  return (
    await graphql(p, '', {
      query: 'mutation($email:String!,$password:String!){login(email:$email,password:$password)}',
      variables: { email, password },
    })
  ).data.login
}

test('上次访问恢复时重新校验集合与记录，明确链接优先', async ({ page: p }) => {
  const token = await inviteReader(p, 'page@example.invalid', '页面恢复', crypto.randomUUID())
  const remember = async (path: string) => {
    const result = await graphql(p, token, {
      query: 'mutation($path:String!){setLastPage(lastPage:$path)}',
      variables: { path },
    })
    expect(result.data.setLastPage).toBe(path)
  }
  const saved = () => sql("SELECT last_page FROM app_accounts WHERE email='page@example.invalid'")
  const otherProducts = () =>
    sql(
      "SELECT count(*) FROM app_accounts WHERE last_page='/products' AND (email IS NULL OR email<>'page@example.invalid')",
    )
  const before = otherProducts()
  await remember('/restrictions')
  await login(p, token)
  await expect(p.getByRole('link', { name: '角色限制' })).toHaveCount(0)
  await expect.poll(saved).not.toBe('/restrictions')
  expect(saved()).toBe(new URL(p.url()).hash.slice(1))
  await remember('/accounts/editor')
  await p.goto('/?restore=1')
  await expect(p.getByText('记录不存在或不可访问。')).toBeVisible()
  await expect.poll(saved).toBe('/accounts')
  await remember('/~permissions')
  await p.goto('/?restore=2#/products?source=private')
  await expect.poll(saved).toBe('/products')
  await expect(p.getByRole('heading', { name: '商品', exact: true })).toBeVisible()
  expect(otherProducts()).toBe(before)
})

test('工作台外观按个人、站点和系统顺序解析，退出后清除', async ({ page: p }) => {
  const token = await inviteReader(p, 'theme@example.invalid', '个人外观', crypto.randomUUID())
  const set = 'mutation{setAccountAppearance(appearance:light)}'
  expect(validate(schema, parse(set))).toEqual([])
  expect(validate(schema, parse('{accounts{uiAppearance}}'))).not.toHaveLength(0)
  expect((await graphql(p, env.CMS_ADMIN_TOKEN!, set)).errors).toBeTruthy()
  expect((await graphql(p, token, 'mutation{setAccountAppearance(appearance:blue)}')).errors).toBeTruthy()
  const site = " FROM app_site_settings WHERE tenant_id='A'"
  const original = sql('SELECT default_appearance' + site)
  const saved = () => sql("SELECT ui_appearance FROM app_accounts WHERE email='theme@example.invalid'")
  const bg = (dark: boolean) =>
    expect(p.locator('html')).toHaveCSS('background-color', dark ? 'rgb(16, 20, 33)' : 'rgb(255, 255, 255)')
  try {
    sql("UPDATE app_site_settings SET default_appearance='dark' WHERE tenant_id='A'")
    await p.emulateMedia({ colorScheme: 'light' })
    await login(p, token)
    const select = p.getByLabel('工作台外观')
    await expect(select).toHaveValue('inherit')
    await bg(true)
    await select.selectOption('auto')
    await bg(false)
    await p.emulateMedia({ colorScheme: 'dark' })
    await bg(true)
    await select.selectOption('light')
    await bg(false)
    expect(saved()).toBe('light')
    await p.reload()
    await expect(select).toHaveValue('light')
    await bg(false)
    await button(p, 'English').click()
    const english = p.getByLabel('Workspace appearance')
    await english.selectOption({ label: 'Site default' })
    await bg(true)
    expect(saved()).toBe('inherit')
    await english.selectOption('dark')
    await expect.poll(saved).toBe('dark')
    await button(p, '简体中文').click()
    const siteColors = 'mutation{siteSettings(id:1,update:{mergeThemeOverrides:{lightPrimary:"#2163d0",darkBackground:"#192030"}}){lightPrimary darkBackground}}'
    expect((await graphql(p, env.CMS_ADMIN_TOKEN!, siteColors)).data).toEqual({
      siteSettings: [{ lightPrimary: '#2163d0', darkBackground: '#192030' }],
    })
    await p.getByRole('link', { name: '个人资料' }).click()
    await p.getByText('个人外观', { exact: true }).click()
    await p.getByLabel('浅色主题主色').fill('#334455')
    await p.getByLabel('深色主题主色').fill('#99bbff')
    await p.getByLabel('浅色页面背景').fill('#f0f2ff')
    await p.getByLabel('深色页面背景').fill('#151515')
    await button(p, '保存').click()
    await expect(p.locator('html')).toHaveCSS('background-color', 'rgb(25, 32, 48)')
    const primary = () => p.locator('html').evaluate(el => getComputedStyle(el).getPropertyValue('--ui-primary').trim())
    await expect.poll(primary).toBe('#99bbff')
    const personal = () => JSON.parse(sql("SELECT theme_overrides FROM app_accounts WHERE email='theme@example.invalid'"))
    const stored = { light_primary: '#334455', dark_primary: '#99bbff', light_background: '#f0f2ff', dark_background: '#151515' }
    expect(personal()).toEqual(stored)
    const invalid = 'mutation{accounts(where:{name:{eq:"个人外观"}},update:{mergeThemeOverrides:{lightPrimary:"red",darkPrimary:"#223344"}}){id}}'
    expect((await graphql(p, token, invalid)).errors?.map((e: {message:string}) => e.message)).toEqual(['invalid theme color'])
    expect(personal()).toEqual(stored)
    await select.selectOption('light')
    await expect(p.locator('html')).toHaveCSS('background-color', 'rgb(240, 242, 255)')
    await expect.poll(primary).toBe('#2163d0')
    await p.reload()
    await expect(select).toHaveValue('light')
    await expect.poll(primary).toBe('#2163d0')
    await select.selectOption('dark')
    await expect.poll(primary).toBe('#99bbff')
    await button(p, '切换账号').click()
    await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
    await bg(false)
    expect((await graphql(p, token, set)).errors[0].message).toBe('session expired')
    expect(saved()).toBe('dark')
  } finally {
    sql("UPDATE app_site_settings SET theme_overrides=NULL,default_appearance='" + original + "' WHERE tenant_id='A'")
  }
})

test('邮箱账号个人资料和语言跨浏览器保存，切换账号后恢复浏览器语言', async ({
  page: p,
  browser,
}) => {
  const email = 'locale@example.invalid',
    password = crypto.randomUUID()
  const token = await inviteReader(p, email, '语言偏好', password)
  const pref = () =>
    sql("SELECT ui_language FROM app_accounts WHERE email='locale@example.invalid'")
  const set = 'mutation{setAccountLanguage(language:enUS)}'
  expect(validate(schema, parse(set))).toEqual([])
  for (const field of ['uiLanguage', 'lastPage'])
    expect(validate(schema, parse(`{accounts{${field}}}`))).not.toHaveLength(0)
  const track = 'mutation{setLastPage(lastPage:"/articles")}'
  expect(validate(schema, parse(track))).toEqual([])
  expect((await graphql(p, env.CMS_ADMIN_TOKEN!, track)).errors).toBeTruthy()
  const lastPage = () =>
    sql("SELECT last_page FROM app_accounts WHERE email='locale@example.invalid'")
  expect((await graphql(p, env.CMS_ADMIN_TOKEN!, set)).errors).toBeTruthy()
  expect((await graphql(p, token, 'mutation{setAccountLanguage(language:xx)}')).errors).toBeTruthy()
  expect(
    (
      await graphql(
        p,
        token,
        'mutation{a:setAccountLanguage(language:enUS) b:setAccountLanguage(language:zhCN)}',
      )
    ).errors,
  ).toBeFalsy()
  expect(pref()).toBe('zh-CN')
  await login(p, token)
  const icon = await p.locator('.brand').screenshot()
  const avatar = await addAsset(p, env.CMS_EDITOR_TOKEN!, '个人头像图片', icon)
  const foreign = await addAsset(p, env.CMS_OTHER_TOKEN!, '跨租户头像', icon)
  const file = await addAsset(p, env.CMS_EDITOR_TOKEN!, '头像文本', Buffer.from('text file'))
  const change = (id: string) =>
    graphql(
      p,
      token,
      `mutation{accounts(where:{name:{eq:"语言偏好"}},update:{avatarId:${id}}){id avatarId}}`,
    )
  expect((await change(String(file))).errors).toBeTruthy()
  expect((await change(String(foreign))).errors).toBeTruthy()
  const profile =
    "SELECT last_name,first_name,title,location,description,avatar_id FROM app_accounts WHERE email='locale@example.invalid'"
  await p.getByRole('link', { name: '个人资料' }).click()
  await expect(p.locator('tbody tr')).toHaveCount(1)
  await expect(button(p, '邀请用户')).toHaveCount(0)
  await p.getByText('语言偏好', { exact: true }).click()
  await expect(p.getByLabel('账号状态')).toHaveCount(0)
  const picker = p.getByRole('combobox', { name: '头像' })
  await expect(picker).not.toContainText('跨租户头像')
  await expect(picker).not.toContainText('头像文本')
  await picker.selectOption({ label: '个人头像图片' })
  await p.getByLabel('姓', { exact: true }).fill('林')
  await p.getByLabel('名', { exact: true }).fill('晓')
  await p.getByLabel('职务').fill('摄影师')
  await p.getByLabel('所在地').fill('上海')
  await p.getByLabel('个人简介').fill('记录城市')
  await button(p, '保存').click()
  await expect.poll(() => sql(profile)).toBe('林|晓|摄影师|上海|记录城市|' + avatar)
  for (const doc of [
    '{accounts{role}}',
    '{accounts(where:{status:{eq:"active"}}){id}}',
    'mutation{accounts(id:"editor",update:{role:"publisher"}){id}}',
    'mutation{accounts(where:{name:{eq:"语言偏好"}},update:{name:"改名"}){id}}',
  ])
    expect((await graphql(p, token, doc)).errors).toBeTruthy()
  const wrong = 'mutation{accounts(id:"editor",update:{title:"越权"}){id}}'
  expect((await graphql(p, token, wrong)).data.accounts).toEqual([])
  expect(sql("SELECT count(*) FROM app_accounts WHERE title='越权'")).toBe('0')
  const deny = async (route: import('@playwright/test').Route) => {
    if (route.request().postData()?.includes('setAccountLanguage'))
      await route.fulfill({ status: 503 })
    else await route.continue()
  }
  await p.route('**/graphql', deny)
  await button(p, 'English').click()
  await expect(p.getByText('语言保存失败，请重试。')).toBeVisible()
  expect(pref()).toBe('zh-CN')
  await p.unroute('**/graphql', deny)
  await button(p, 'English').click()
  await expect(button(p, 'Switch account')).toBeVisible()
  expect(pref()).toBe('en-US')
  expect((await graphql(p, token, set)).data.setAccountLanguage).toBe('enUS')
  expect(sql("SELECT count(*) FROM app_accounts WHERE ui_language='en-US'")).toBe('1')
  await expect.poll(lastPage).toBe('/accounts')
  await p.getByText('语言偏好', { exact: true }).click()
  await expect(p.getByLabel('Job title')).toBeVisible()
  await expect(p.getByLabel('Last name', { exact: true })).toHaveValue('林')
  await expect(p.getByLabel('First name', { exact: true })).toHaveValue('晓')
  const profilePath = new URL(p.url()).hash.slice(1)
  await expect.poll(lastPage).toBe(profilePath)
  expect(profilePath).toMatch(/^\/accounts\/[\w-]+$/)
  const other = await browser.newPage()
  try {
    await other.goto('/')
    await button(other, '邮箱登录').click()
    await other.getByPlaceholder('邮箱').fill(email)
    await other.getByPlaceholder('密码').fill(password)
    await button(other, '进入工作台').click()
    await expect(button(other, 'Switch account')).toBeVisible()
    await expect.poll(() => new URL(other.url()).hash).toBe('#' + profilePath)
    await expect(other.getByLabel('Job title')).toHaveValue('摄影师')
    await expect(other.getByLabel('Location')).toHaveValue('上海')
    await expect(other.getByLabel('Biography')).toHaveValue('记录城市')
    const currentAvatar = other.getByRole('combobox', { name: 'Avatar' })
    await expect(currentAvatar).toHaveValue(String(avatar))
    const preview = other.getByRole('img', { name: 'Avatar' })
    await expect(preview).toBeVisible()
    await expect(preview).toHaveAttribute('src', /^data:image\//)
    await currentAvatar.selectOption({ label: '—' })
    await expect(preview).toHaveCount(0)
    await button(other, 'Save').click()
    await expect
      .poll(() =>
        sql(
          "SELECT count(*) FROM app_accounts WHERE email='locale@example.invalid' AND avatar_id IS NULL",
        ),
      )
      .toBe('1')
    await button(other, '简体中文').click()
    await expect(button(other, '切换账号')).toBeVisible()
    expect(pref()).toBe('zh-CN')
    await button(other, '切换账号').click()
    await expect(other.getByPlaceholder('访问令牌')).toBeVisible()
  } finally {
    await other.close()
  }
  await p.keyboard.press('Escape')
  await button(p, 'Switch account').click()
  await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  expect((await graphql(p, token, set)).errors[0].message).toBe('session expired')
  expect(pref()).toBe('zh-CN')
})

test('持久化查询命中后按当前租户和变量重新授权', async ({ request }) => {
  const query = 'query ProductById($id:ID!){products(id:$id){id}}'
  expect(validate(schema, parse(query))).toEqual([])
  const sha256Hash = createHash('sha256').update(query).digest('hex')
  const fetchProduct = async (token: string, id: number, document?: string) =>
    (
      await request.post('/graphql', {
        headers: { Authorization: 'Bearer ' + token },
        data: {
          query: document,
          variables: { id },
          extensions: { persistedQuery: { version: 1, sha256Hash } },
        },
      })
    ).json()
  const reader = env.CMS_READER_TOKEN!
  expect((await fetchProduct(reader, 3)).errors[0].extensions.code).toBe(
    'PERSISTED_QUERY_NOT_FOUND',
  )
  expect((await fetchProduct(reader, 3, query)).data.products).toEqual([])
  expect((await fetchProduct(env.CMS_OTHER_TOKEN!, 3)).data.products).toEqual([{ id: '3' }])
  expect((await fetchProduct(reader, 3)).data.products).toEqual([])
  expect((await fetchProduct(reader, 1)).data.products).toEqual([{ id: '1' }])
})

test('批量邀请按邮箱去重并为每人发送独立链接', async ({ page: p }) => {
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '账号管理' }).click()
  await button(p, '邀请用户').click()
  const subject = '加入我们的工作台'
  await p.getByLabel('邮件主题（选填）').fill(subject)
  const recipients = ['group-one@example.invalid', 'group-two@example.invalid']
  await p.getByLabel('邮箱').fill([...recipients, recipients[0].toUpperCase()].join(', '))
  await expect(p.getByLabel('姓名', { exact: true })).toHaveCount(0)
  await p.getByRole('dialog').getByRole('combobox').selectOption('editor')
  const { smtp, messages } = await mailbox()
  try {
    await button(p, '发送邀请').click()
    await expect(p.getByText(/邀请已提交/)).toBeVisible()
    await button(p, '完成').click()
    await expect.poll(() => messages.length, { timeout: 9000 }).toBe(2)
    for (const email of recipients) {
      expect(messages.some((body) => body.includes('To: ' + email))).toBe(true)
    }
    for (const message of messages) {
      expect(message).toContain(
        'Subject: =?UTF-8?b?' + Buffer.from(subject).toString('base64') + '?=',
      )
    }
    const links = messages.map((body) => body.match(/#\/~invite\/gqs\.\w+/)?.[0])
    expect(links.every(Boolean) && new Set(links).size === 2).toBe(true)
    await expect
      .poll(() =>
        sql(
          "select count(*) from app_accounts a join app_sessions s on s.account_id=a.id where a.email in ('group-one@example.invalid','group-two@example.invalid') and a.role='editor' and a.status='invited' and s.kind='invite' and s.delivery is null",
        ),
      )
      .toBe('2')
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
  }
})

test('管理员停用未验证账号后原邮件不能激活', async ({ page: p }) => {
  const { smtp, messages } = await mailbox()
  try {
    const email = 'pending@example.invalid'
    const send = (url: string) =>
      graphql(p, '', {
        query:
          'mutation($email:String!,$password:String!,$url:String!){registerUser(email:$email,password:$password,firstName:"待核对读者",verificationUrl:$url)}',
        variables: { email, password: crypto.randomUUID(), url },
      })
    const selected = env.CMS_REGISTER_URLS!.split(' ')[1]
    expect((await send(selected + '?next=bad')).errors?.length).toBeGreaterThan(0)
    expect(sql("select count(*) from app_accounts where email='pending@example.invalid'")).toBe('0')
    expect((await send(selected)).data.registerUser).toBe(true)
    await expect.poll(() => messages.length, { timeout: 9000 }).toBe(1)
    expect(messages[0]).toContain(selected + '#/~verify/gqs.')
    const code = messages[0].match(/#\/~verify\/(gqs\.\w+)/)![1]
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '账号管理' }).click()
    await p.getByPlaceholder('搜索 账号管理').fill('待核对读者')
    await p.getByRole('row').filter({ hasText: email }).click()
    const status = p.getByRole('combobox', { name: '账号状态' })
    await expect(status).toHaveValue('unverified')
    await expect(status.locator('option:checked')).toHaveText('未验证')
    await status.selectOption('suspended')
    await button(p, '保存').click()
    const state = () => sql("select status from app_accounts where email='pending@example.invalid'")
    await expect.poll(state).toBe('suspended')
    const activation = await graphql(p, '', {
      query: 'mutation($code:String!){registerUserVerify(code:$code)}',
      variables: { code },
    })
    expect(activation.errors?.length).toBeGreaterThan(0)
    expect(state()).toBe('suspended')
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
  }
})

test('目录树分页跨过第 200 个下级并回到上级', async ({ page: p }) => {
  const edit = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const id = (await edit('mutation{folders(insert:{name:"分页根目录"}){id}}')).data.folders[0].id
  const rows = Array.from(
    { length: 201 },
    (_, i) => `{id:${500000 + i},parentId:${id},name:"分页子目录${i}"}`,
  )
  for (let start = 0; start < rows.length; start += 100) {
    const result = await edit(`mutation{folders(insert:[${rows.slice(start, start + 100)}]){id}}`)
    expect(result.errors).toBeUndefined()
  }
  const names = sql(
    `select name from app_folders where tenant_id='A' and parent_id=${id} order by id`,
  ).split('\n')
  expect(names).toHaveLength(201)
  const calls: { after?: string; before?: string }[] = []
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch') {
      const { query, variables } = req.postDataJSON()
      if (query.includes('query References')) calls.push(variables)
    }
  })
  await login(p)
  await p.goto('/#/folders/' + id)
  const panel = p.getByLabel('下级文件夹', { exact: true })
  const links = panel.getByRole('link')
  const next = panel.getByRole('button', { name: '下一页' })
  const prev = panel.getByRole('button', { name: '上一页' })
  await expect(links).toHaveText(names.slice(0, 50))
  await expect(prev).toBeDisabled()
  expect(calls).toEqual([])
  for (let start = 50; start <= 200; start += 50) {
    await next.click()
    await expect(links).toHaveText(names.slice(start, start + 50))
  }
  await expect(next).toBeDisabled()
  await prev.click()
  await expect(links).toHaveText(names.slice(150, 200))
  expect(calls.map((v) => Object.keys(v))).toEqual([
    ...Array(4).fill(['id', 'after']),
    ['id', 'before'],
  ])
  await next.click()
  await links.getByText(names[200], { exact: true }).click()
  const path = p.getByLabel('文件夹路径')
  await expect(path).toContainText('分页根目录' + names[200])
  await expect(panel).toHaveCount(0)
  await path.getByText('分页根目录').click()
  await expect(links).toHaveText(names.slice(0, 50))
  expect(
    (
      await edit(
        `mutation{removeFolders(items:[{id:${id},name:"分页根目录",previous:null}],recursive:true)}`,
      )
    ).data.removeFolders,
  ).toBe(true)
  expect(sql(`select count(*) from app_folders where id=${id} or parent_id=${id}`)).toBe('0')
})

test('目录树分页按需展开超过两段的上级路径', async ({ page: p }) => {
  const rows = Array.from(
    { length: 35 },
    (_, i) => `{id:${600000 + i},name:"路径层${i}",parentId:${i ? 599999 + i : null}}`,
  )
  const result = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{folders(insert:[${rows}]){id}}`)
  expect(result.errors).toBeUndefined()
  const names = sql(
    "select name from app_folders where tenant_id='A' and id between 600000 and 600033 order by id",
  ).split('\n')
  expect(names).toHaveLength(34)
  await login(p)
  await p.goto('/#/folders/600034')
  const path = p.getByLabel('文件夹路径')
  const expand = path.getByRole('button', { name: '显示更多上级' })
  for (const offset of [18, 2, 0]) {
    if (offset !== 18) await expand.click()
    await expect(path.getByRole('link')).toHaveText(names.slice(offset))
  }
  await expect(expand).toHaveCount(0)
  await path.getByRole('link').first().click()
  await expect(path).toHaveText(names[0])
  let segments = 0
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch' && req.postDataJSON().query.includes('query FolderRoute'))
      segments++
  })
  await p.goto('/#/assets?folder=600034')
  const tree = p.getByLabel('媒体目录', { exact: true })
  await expect(tree.locator('a.active')).toHaveText('路径层34')
  await expect(tree.getByRole('button', { name: /展开或收起 路径层/ })).toHaveCount(34)
  expect(segments).toBe(3)
  await tree.getByRole('button', { name: '文件夹操作 路径层0', exact: true }).click()
  await p.getByRole('menuitem', { name: '删除文件夹' }).click()
  const dialog = p.getByRole('dialog')
  await dialog.getByLabel('同时删除所有文件和下级目录').check()
  await dialog.getByRole('button', { name: '删除', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(tree.locator('a.active')).toHaveText('未归档')
  expect(
    sql("select count(*) from app_folders where tenant_id='A' and id between 600000 and 600034"),
  ).toBe('0')
})

test('媒体目录按需展开、翻页、导航和上传到当前目录', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const run = (query: string) => graphql(p, token, query)
  const root = (await run('mutation{folders(insert:{name:"侧栏项目"}){id}}')).data.folders[0].id
  const rows = Array.from(
    { length: 51 },
    (_, i) => `{id:${700000 + i},name:"侧栏子项${i}",parentId:${root}}`,
  )
  expect((await run(`mutation{folders(insert:[${rows}]){id}}`)).errors).toBeUndefined()
  await graphql(p, env.CMS_OTHER_TOKEN!, 'mutation{folders(insert:{name:"其他租户目录"}){id}}')
  await addAsset(p, token, '未归档测试', Buffer.from('free asset'))
  let reads = 0
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch' && req.postDataJSON().query.includes('query FolderTree'))
      reads++
  })
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  const link = (name: string) => tree.getByRole('link', { name, exact: true })
  await expect(link('侧栏项目')).toBeVisible()
  await expect(link('其他租户目录')).toHaveCount(0)
  await expect(link('侧栏子项0')).toHaveCount(0)
  expect(reads).toBe(1)
  await tree.getByRole('button', { name: '展开或收起 侧栏项目' }).click()
  await expect(link('侧栏子项49')).toBeVisible()
  await expect(link('侧栏子项50')).toHaveCount(0)
  const more = tree
    .getByRole('listitem')
    .filter({ has: p.getByRole('link', { name: '侧栏项目', exact: true }) })
    .getByRole('button', { name: '更多文件夹' })
  await more.click()
  await link('侧栏项目').click()
  const section = p.getByLabel('下级文件夹', { exact: true })
  await expect(section.getByRole('link')).toHaveCount(50)
  await section.getByRole('button', { name: '更多文件夹' }).click()
  await expect(section.getByRole('link')).toHaveCount(51)
  await p.getByLabel('全选本页和已加载的文件夹').check()
  await expect(p.getByText('已选 51', { exact: true })).toBeVisible()
  await link('侧栏子项50').click()
  await expect(p).toHaveURL(/folder=700050/)
  await expect(button(p, '删除')).toHaveCount(0)
  await expect(p.locator('main .count').first()).toHaveText('0')
  expect(reads).toBe(3)
  await p.reload()
  await expect(link('侧栏子项50')).toBeVisible()
  await expect(link('侧栏子项0')).toHaveCount(0)
  await more.click()
  await expect(link('侧栏子项0')).toBeVisible()
  await more.click()
  await expect(more).toHaveCount(0)
  await expect(link('侧栏子项50')).toHaveCount(1)
  await expect(tree.locator('a.active')).toHaveText('侧栏子项50')
  await button(p, '新增').click()
  await expect(p.getByRole('dialog').getByRole('combobox', { name: '文件夹' })).toHaveValue(
    '700050',
  )
  await p.keyboard.press('Escape')
  await expect(p.getByRole('dialog')).toHaveCount(0)
  await button(p, '批量上传').click()
  const dialog = p.getByRole('dialog')
  await expect(dialog.getByRole('combobox', { name: '文件夹' })).toHaveValue('700050')
  await p.locator('input[multiple][type=file]').setInputFiles({
    name: 'tree-test.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from('tree file'),
  })
  await button(p, '开始上传').click()
  await expect(dialog).toHaveCount(0)
  expect(
    sql(
      "select folder_id from app_assets where tenant_id='A' and filename_download='tree-test.txt'",
    ),
  ).toBe('700050')
  await expect(p.locator('main .count').first()).toHaveText('1')
  await p.getByText('tree-test', { exact: true }).first().click()
  await expect(dialog).toBeVisible()
  await p.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(p).toHaveURL(/folder=700050/)
  await link('未归档').click()
  await expect(p.getByText('未归档测试', { exact: true })).toBeVisible()
  await expect(p.getByText('tree-test', { exact: true })).toHaveCount(0)
  await p.goBack()
  await expect(p.getByText('tree-test', { exact: true })).toBeVisible()
  await link('全部文件').click()
  await expect(p.getByText('未归档测试', { exact: true })).toBeVisible()
  await expect(p.getByText('tree-test', { exact: true })).toBeVisible()
  await button(p, 'English').click()
  await expect(p.getByLabel('Media folders').getByRole('link', { name: 'Unfiled' })).toBeVisible()
  await button(p, '简体中文').click()
  await link('侧栏子项50').click()
  await p.getByRole('checkbox', { name: 'tree-test', exact: true }).check()
  await button(p, '移入新文件夹').click()
  await dialog.getByLabel('文件夹名称').fill('侧栏新下级')
  await button(p, '创建并移入').click()
  await expect(dialog).toHaveCount(0)
  await expect(p.locator('main .count').first()).toHaveText('0')
  expect(
    sql(
      "select count(*) from app_assets a join app_folders f on f.id=a.folder_id and f.tenant_id=a.tenant_id where f.parent_id=700050 and f.name='侧栏新下级' and a.filename_download='tree-test.txt'",
    ),
  ).toBe('1')
  await tree.getByRole('button', { name: '展开或收起 侧栏子项50' }).click()
  await link('侧栏新下级').click()
  await expect(p.getByText('tree-test', { exact: true })).toBeVisible()
})

test('媒体目录按当前上传者和过去五天筛选', async ({ page: p }) => {
  const editor = await addAsset(
    p,
    env.CMS_EDITOR_TOKEN!,
    '侧栏个人上传',
    Buffer.from('tree editor'),
  )
  const admin = await addAsset(p, env.CMS_ADMIN_TOKEN!, '侧栏管理上传', Buffer.from('tree admin'))
  expect(
    sql(
      `select count(distinct uploaded_by) from app_assets where tenant_id='A' and id in (${editor},${admin})`,
    ),
  ).toBe('2')
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  const link = (name: string) => tree.getByRole('link', { name, exact: true })
  const count = p.locator('main .count').first()
  const mine = sql("select count(*) from app_assets where tenant_id='A' and uploaded_by='editor'")
  const all = sql("select count(*) from app_assets where tenant_id='A'")
  await expect(count).toHaveText(all)
  await link('我的文件').click()
  await expect(count).toHaveText(mine)
  await expect(p.getByText('侧栏个人上传', { exact: true })).toBeVisible()
  await expect(p.getByText('侧栏管理上传', { exact: true })).toHaveCount(0)
  await p.reload()
  await expect(count).toHaveText(mine)
  await link('最近上传').click()
  await expect(count).toHaveText(all)
  await expect(p.getByText('侧栏管理上传', { exact: true })).toBeVisible()
  await link('我的文件').click()
  await expect(count).toHaveText(mine)
  const last = sql("select max(uploaded_at) from app_assets where tenant_id='A'")
  const boundary = new Date(last.replace(' ', 'T') + 'Z')
  // PostgreSQL can store fractions smaller than the browser clock's millisecond.
  if (/\.\d{3}\d*[1-9]/.test(last)) boundary.setTime(boundary.getTime() + 1)
  boundary.setUTCDate(boundary.getUTCDate() + 5)
  await p.clock.setFixedTime(boundary)
  await link('最近上传').click()
  await expect(count).toHaveText('0')
  await link('全部文件').click()
  await expect(count).toHaveText(all)
})

test('媒体目录只读浏览与选择清理', async ({ page: p }) => {
  const id = await addAsset(p, env.CMS_EDITOR_TOKEN!, '只读媒体导航', Buffer.from('reader folder'))
  const created = await graphql(
    p,
    env.CMS_EDITOR_TOKEN!,
    `mutation{folders(insert:{name:"只读导航目录"},attach:{assets:{ids:[${id}]}}){id}}`,
  )
  expect(created.errors).toBeUndefined()
  const folder = created.data.folders[0].id
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{folders(insert:{name:"只读下级",parentId:${folder}}){id}}`,
      )
    ).errors,
  ).toBeUndefined()
  await login(p, env.CMS_READER_TOKEN)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  await tree.getByRole('button', { name: '文件夹操作 只读导航目录' }).click()
  await expect(p.getByRole('menuitem')).toHaveText(['下载文件夹'])
  await p.keyboard.press('Escape')
  await tree.getByRole('link', { name: '只读导航目录' }).click()
  await expect(p.getByText('只读媒体导航', { exact: true })).toBeVisible()
  const section = p.getByLabel('下级文件夹', { exact: true })
  await expect(section.getByRole('link', { name: '只读下级' })).toBeVisible()
  await expect(section.getByRole('checkbox')).toHaveCount(0)
  await expect(button(p, '批量上传')).toHaveCount(0)
  await expect(button(p, '新增')).toHaveCount(0)
  await p.getByRole('checkbox', { name: '只读媒体导航', exact: true }).check()
  await expect(button(p, '移入新文件夹')).toHaveCount(0)
  await tree.getByRole('link', { name: '全部文件' }).click()
  await expect(p.getByRole('checkbox', { name: '只读媒体导航', exact: true })).not.toBeChecked()
  expect(sql('select folder_id from app_assets where id=' + id)).toBe(String(folder))
})

test('目录节点菜单改名、下载、移动和删除时保留直接内容', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const run = async (query: string) => {
    const r = await graphql(p, token, query)
    expect(r.errors).toBeUndefined()
    return r.data
  }
  const create = async (name: string, parent?: string) =>
    (await run(`mutation{folders(insert:{name:"${name}",parentId:${parent ?? null}}){id}}`))
      .folders[0].id
  const root = await create('菜单目标')
  const id = await create('菜单原名')
  const child = await create('菜单下级', id)
  const file = await addAsset(p, token, '菜单文件', Buffer.from('hello menu'))
  await run(`mutation{assets(id:${file},update:{folder:{connect:${id}}}){id}}`)
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  const choose = async (name: string, op: string) => {
    await tree.getByRole('button', { name: '文件夹操作 ' + name, exact: true }).click()
    await p.getByRole('menuitem', { name: op }).click()
  }
  const dialog = p.getByRole('dialog')
  await choose('菜单原名', '重命名文件夹')
  await run(`mutation{folders(id:${id},update:{name:"外部改名"}){id}}`)
  await dialog.getByLabel('文件夹名称').fill('过期改名')
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect(dialog.getByRole('alert')).toBeVisible()
  expect(sql('select name from app_folders where id=' + id)).toBe('外部改名')
  await dialog.getByRole('button', { name: '取消' }).click()
  await p.reload()
  await choose('外部改名', '重命名文件夹')
  await dialog.getByLabel('文件夹名称').fill('菜单已改名')
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect(dialog).toHaveCount(0)
  const zip = p.waitForEvent('download')
  await choose('菜单已改名', '下载文件夹')
  const archive = await (await zip).path()
  expect(execFileSync('unzip', ['-p', archive], { encoding: 'utf8' })).toBe('hello menu')
  expect(readFileSync(archive).includes(Buffer.from('菜单文件.txt'))).toBe(true)
  await choose('菜单已改名', '移动文件夹')
  const destination = dialog.getByRole('combobox')
  await expect(destination).toBeVisible()
  const search = dialog.getByPlaceholder('搜索 上级文件夹')
  if (await search.isVisible()) await search.fill('菜单目标')
  await destination.selectOption({ label: '菜单目标' })
  await dialog.getByRole('button', { name: '保存' }).click()
  await expect(dialog).toHaveCount(0)
  expect(sql('select parent_id from app_folders where id=' + id)).toBe(String(root))
  await tree.getByRole('button', { name: '展开或收起 菜单目标' }).click()
  await tree.getByRole('link', { name: '菜单已改名' }).click()
  await choose('菜单已改名', '删除文件夹')
  await expect(dialog.getByLabel('将内容移到上级目录')).toBeChecked()
  await dialog.getByRole('button', { name: '删除', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(p).toHaveURL(new RegExp('folder=' + root + '$'))
  expect(sql('select count(*) from app_folders where id=' + id)).toBe('0')
  expect(sql('select parent_id from app_folders where id=' + child)).toBe(String(root))
  expect(sql('select folder_id from app_assets where id=' + file)).toBe(String(root))
  await expect(p.getByText('菜单文件', { exact: true })).toBeVisible()
})

test('目录节点递归删除校验权限、旧位置、引用、配额和整批回滚', async ({ page: p }) => {
  await login(p)
  const token = env.CMS_EDITOR_TOKEN!
  const run = async (query: string) => {
    const r = await graphql(p, token, query)
    expect(r.errors).toBeUndefined()
    return r.data
  }
  const root = (await run('mutation{folders(insert:{name:"删除子树"}){id}}')).folders[0].id
  const child = (await run(`mutation{folders(insert:{name:"受保护的下级",parentId:${root}}){id}}`))
    .folders[0].id
  const used = () => sql("select used_bytes from app_storage where tenant_id='A'")
  const original = used()
  const file = await addAsset(p, token, '树内文件', Buffer.from('inside tree'))
  const cover = await addAsset(
    p,
    token,
    '树内封面',
    Buffer.from((await twoTone(p)).split(',')[1], 'base64'),
  )
  await run(
    `mutation{a:assets(id:${file},update:{folder:{connect:${root}}}){id} b:assets(id:${cover},update:{folder:{connect:${child}}}){id}}`,
  )
  const product = (
    await run(
      `mutation{products(insert:{name:"阻止递归删除",price:1,asset:{connect:${cover}}}){id}}`,
    )
  ).products[0].id
  const before = used()
  expect(Number(before)).toBeGreaterThan(Number(original))
  const remove = `mutation{removeFolders(items:[{id:${root},name:"删除子树",previous:null}],recursive:false)}`
  for (const who of [env.CMS_READER_TOKEN!, env.CMS_OTHER_TOKEN!])
    expect((await graphql(p, who, remove)).errors).toBeTruthy()
  for (const stale of [
    remove.replace('previous:null', 'previous:' + child),
    remove.replace('删除子树', '旧名'),
  ])
    expect((await graphql(p, token, stale)).errors).toBeTruthy()
  const sibling = (await run('mutation{folders(insert:{name:"一起回滚"}){id}}')).folders[0].id
  const free = `{id:${sibling},name:"一起回滚"}`
  const blocked = `{id:${root},name:"删除子树"}`
  for (const doc of [
    `mutation{removeFolders(items:[${free},${blocked}],recursive:true)}`,
    `mutation{a:removeFolders(items:[${free}]) b:removeFolders(items:[${blocked}],recursive:true)}`,
  ]) {
    expect((await graphql(p, token, doc)).errors).toBeTruthy()
    expect(sql(`select count(*) from app_folders where id in (${root},${child},${sibling})`)).toBe(
      '3',
    )
    expect(used()).toBe(before)
  }
  await run(`mutation{removeFolders(items:[${free}])}`)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  await tree.getByRole('button', { name: '文件夹操作 删除子树' }).click()
  await p.getByRole('menuitem', { name: '删除文件夹' }).click()
  const dialog = p.getByRole('dialog')
  await dialog.getByLabel('同时删除所有文件和下级目录').check()
  const submit = dialog.getByRole('button', { name: '删除', exact: true })
  await submit.click()
  await expect(dialog.getByRole('alert')).toContainText('删除失败')
  const count = (table: string, a: string, b: string) =>
    sql(`select count(*) from app_${table} where id in (${a},${b})`)
  expect(count('folders', root, child)).toBe('2')
  expect(count('assets', file, cover)).toBe('2')
  expect(used()).toBe(before)
  await run(`mutation{products(id:${product},update:{asset:null}){id}}`)
  await submit.click()
  await expect(dialog).toHaveCount(0)
  expect(count('folders', root, child)).toBe('0')
  expect(count('assets', file, cover)).toBe('0')
  expect(used()).toBe(original)
})

test('同名目录按编号选择，ZIP 按所在目录分配名称并保留原件', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const run = async (query: string) => {
    const result = await graphql(p, token, query)
    expect(result.errors).toBeUndefined()
    return result.data
  }
  const root = (await run('mutation{folders(insert:{name:"copies"}){id}}')).folders[0].id
  const add = async (name: string) =>
    (await run(`mutation{folders(insert:{name:"${name}",parentId:${root}}){id}}`)).folders[0].id
  const first = await add('album')
  await add('album (1)')
  const second = await add('album')
  await add('photo.txt')
  const ids = []
  for (const [i, parent] of [first, second, root, root].entries()) {
    const id = await addAsset(p, token, 'sample' + i, Buffer.from('object ' + i))
    ids.push(id)
    await run(
      `mutation{assets(id:${id},update:{folder:{connect:${parent}},filenameDownload:"photo.txt"}){id}}`,
    )
  }
  expect(
    sql(
      `select id from app_folders where tenant_id='A' and parent_id=${root} and name='album' order by id`,
    ),
  ).toBe([first, second].join('\n'))
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  await tree.getByRole('button', { name: '展开或收起 copies' }).click()
  for (const [i, key] of [first, second].entries()) {
    await tree.getByRole('link', { name: 'album · #' + key, exact: true }).click()
    await expect(p.getByText('sample' + i, { exact: true })).toBeVisible()
    await expect(p.locator('main .count').first()).toHaveText('1')
  }
  await button(p, '批量上传').click()
  const dialog = p.getByRole('dialog')
  const select = dialog.getByRole('combobox', { name: '文件夹' })
  await expect(select).toBeVisible()
  const search = dialog.getByPlaceholder('搜索 文件夹')
  if (await search.isVisible()) await search.fill('album')
  await expect(select).toHaveValue(String(second))
  await select.selectOption({ label: 'album · #' + first })
  await expect(select).toHaveValue(String(first))
  await p.keyboard.press('Escape')
  const files = [
    'copies/album/photo.txt',
    'copies/album (2)/photo.txt',
    'copies/photo.txt (1)',
    'copies/photo.txt (2)',
  ]
  const paths = [
    'copies/',
    'copies/album/',
    'copies/album (1)/',
    'copies/album (2)/',
    'copies/photo.txt/',
    ...files,
  ].sort()
  const verify = (archive: string, names: string[], entries: string[]) => {
    const zip = test.info().outputPath('names.zip')
    writeFileSync(zip, Buffer.from(archive.split(',')[1], 'base64'))
    expect(
      execFileSync('unzip', ['-Z1', zip], { encoding: 'utf8' }).trim().split('\n').sort(),
    ).toEqual(entries)
    for (const [i, path] of names.entries())
      expect(execFileSync('unzip', ['-p', zip, path], { encoding: 'utf8' })).toBe('object ' + i)
  }
  const { writeFileSync } = await import('node:fs')
  const { nested, flat } = await run(
    `{nested:assetArchive(folder:${root}) flat:assetArchive(ids:[${ids.reverse()}])}`,
  )
  verify(nested, files, paths)
  const flatNames = ['photo.txt', 'photo.txt (1)', 'photo.txt (2)', 'photo.txt (3)']
  verify(flat, flatNames, flatNames)
})
test('媒体库混选目录和文件一次删除，保留内容并在冲突时整批回滚', async ({ page: p }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const run = async (query: string) => {
    const result = await graphql(p, token, query)
    expect(result.errors).toBeUndefined()
    return result.data
  }
  const create = async (name: string, parent: string | null = null) =>
    (await run(`mutation{folders(insert:{name:"${name}",parentId:${parent}}){id}}`)).folders[0].id
  const root = await create('混选项目')
  const first = await create('保留其内容', root)
  const second = await create('递归清理', root)
  const leaf = await create('转移到上级', first)
  const file = async (name: string, parent: string) => {
    const id = await addAsset(p, token, name, Buffer.from(name))
    await run(`mutation{assets(id:${id},update:{folder:{connect:${parent}}}){id}}`)
    return id
  }
  const direct = await file('直接删除', root)
  const promoted = await file('移动后删除', first)
  const nested = await file('目录内原件', second)
  const docs: Exclude<Operation, string>[] = []
  p.on('request', (req) => {
    if (
      req.resourceType() === 'fetch' &&
      req.postDataJSON().query.includes('mutation RemoveFolders')
    )
      docs.push(req.postDataJSON())
  })
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const tree = p.getByLabel('媒体目录', { exact: true })
  await tree.getByRole('link', { name: '混选项目', exact: true }).click()
  const section = p.getByLabel('下级文件夹', { exact: true })
  await expect(section.getByRole('link')).toHaveCount(2)
  await section.getByRole('link', { name: '保留其内容' }).click()
  await expect(section.getByRole('link', { name: '转移到上级' })).toBeVisible()
  await tree.getByRole('link', { name: '混选项目', exact: true }).click()
  const check = async (name: string, folder: string) => {
    await p.getByRole('checkbox', { name, exact: true }).check()
    await expect(button(p, '打包下载')).toBeVisible()
    await section.getByText(folder, { exact: true }).click()
    await expect(button(p, '打包下载')).toHaveCount(0)
    await expect(button(p, '批量编辑')).toHaveCount(0)
    await button(p, '删除').click()
    await expect(p.getByRole('dialog')).toContainText('(2)')
  }
  await check('直接删除', '保留其内容')
  const dialog = p.getByRole('dialog')
  await expect(dialog.getByLabel('将内容移到上级目录')).toBeChecked()
  await run(`mutation{folders(id:${first},update:{name:"已变更"}){id}}`)
  await button(p, '确认删除').click()
  await expect(dialog.getByRole('alert')).toBeVisible()
  const exists = (id: string) => sql('select count(*) from app_assets where id=' + id)
  expect(exists(direct)).toBe('1')
  await run(`mutation{folders(id:${first},update:{name:"保留其内容"}){id}}`)
  const stale = await graphql(p, token, {
    query: docs[0].query,
    variables: {
      ...docs[0].variables,
      count: 2,
      where: { id: { in: [direct, nested] }, folderId: { eq: root } },
    },
  })
  expect(stale.errors?.[0].message).toBe('change target unavailable')
  expect(exists(direct)).toBe('1')
  expect(sql('select count(*) from app_folders where id=' + first)).toBe('1')
  await button(p, '确认删除').click()
  await expect(dialog).toHaveCount(0)
  expect(exists(direct)).toBe('0')
  expect(sql('select parent_id from app_folders where id=' + leaf)).toBe(String(root))
  expect(sql('select folder_id from app_assets where id=' + promoted)).toBe(String(root))
  await expect(section.getByRole('link', { name: '保留其内容' })).toHaveCount(0)
  await check('移动后删除', '递归清理')
  await dialog.getByLabel('同时删除所有文件和下级目录').check()
  await button(p, '确认删除').click()
  await expect(dialog).toHaveCount(0)
  expect(exists(promoted)).toBe('0')
  expect(exists(nested)).toBe('0')
  expect(sql(`select count(*) from app_folders where id in (${first},${second})`)).toBe('0')
  expect(docs).toHaveLength(3)
  for (const doc of docs) {
    expect(doc.query).toContain('expectedCount:$count')
    expect(doc.variables).toMatchObject({
      count: 1,
      where: { folderId: { eq: root } },
    })
  }
})

test('动态角色继承、上级变更和账号分配', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const assign = (role: string) =>
    admin(`mutation{accounts(id:"reader",update:{role:"${role}"}){role}}`)
  const edit = () =>
    graphql(p, env.CMS_READER_TOKEN!, 'mutation{products(id:1,update:{stock:23}){stock}}')
  const stock = sql('SELECT stock FROM app_products WHERE id=1')
  p.setDefaultTimeout(4500)
  await login(p, env.CMS_ADMIN_TOKEN)
  try {
    await p.getByRole('link', { name: '角色管理' }).click()
    await button(p, '新增').click()
    await p.getByLabel('角色名称').fill('Studio\tUI')
    await p.getByLabel('上级角色').selectOption('2')
    await button(p, '保存').click()
    await expect(p.getByText('请移除角色名称中的控制字符和首尾空白。')).toBeVisible()
    await p.getByLabel('角色名称').fill('StudioUI')
    await button(p, '保存').click()
    const row = p.locator('tbody tr').filter({ hasText: 'StudioUI' })
    await expect(row).toBeVisible()
    await p.getByRole('link', { name: '账号管理' }).click()
    await button(p, '邀请用户').click()
    await p.getByRole('dialog').getByRole('combobox').selectOption('StudioUI')
    await button(p, '取消').click()
    expect((await assign('StudioUI')).errors).toBeFalsy()
    expect((await edit()).errors).toBeFalsy()
    await p.getByRole('link', { name: '角色管理' }).click()
    await row.getByText('StudioUI', { exact: true }).click()
    await expect(p.getByRole('dialog').getByRole('heading', { name: 'StudioUI', exact: true })).toBeVisible()
    await p.getByLabel('上级角色').selectOption('1')
    await button(p, '更换上级').click()
    await expect
      .poll(() => sql("SELECT parent_id FROM app_roles WHERE tenant_id='A' AND name='StudioUI'"))
      .toBe('1')
    expect((await edit()).errors).toBeTruthy()
  } finally {
    await assign('reader')
    await admin(`mutation{products(id:1,update:{stock:${stock}}){id}}`)
    await admin('mutation{roles(where:{name:{eq:"StudioUI"}},delete:true){id}}')
  }
})

test('动态角色共享默认视图和流程通知只匹配直接分配的角色', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const editor = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const reader = (query: string) => graphql(p, env.CMS_READER_TOKEN!, query)
  const views = '{bookmarks(collection:"articles"){items{name isDefault}}}'
  const choices = '{roleChoices(limit:50){name}}'
  await login(p, env.CMS_ADMIN_TOKEN)
  p.setDefaultTimeout(6000)
  let view = ''
  try {
    expect(
      (
        await admin(
          'mutation{roles(insert:[{name:"ReviewDesk",parentId:1},{name:"reviewdesk",parentId:2}]){id}}',
        )
      ).errors,
    ).toBeFalsy()
    expect((await reader(choices)).errors).toBeTruthy()
    expect((await editor(choices)).data.roleChoices.map((r: { name: string }) => r.name)).toEqual(
      expect.arrayContaining(['ReviewDesk', 'reviewdesk']),
    )
    expect((await graphql(p, env.CMS_OTHER_TOKEN!, choices)).data.roleChoices).not.toContainEqual({
      name: 'ReviewDesk',
    })
    expect(
      (
        await admin(
          'mutation{saveBookmarks(collection:"articles",items:[{name:"未知",audience:"MissingRole",settings:"{}"}])}',
        )
      ).errors,
    ).toBeTruthy()
    await p.getByRole('link', { name: '文章', exact: true }).click()
    await button(p, '看板').click()
    await openViews(p)
    await p.getByLabel('共享范围').selectOption('ReviewDesk')
    await p.getByPlaceholder('视图名称').fill('审核组看板')
    await p.getByLabel('设为该范围的默认视图').check()
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    view = sql(
      "SELECT id FROM app_bookmarks WHERE name='审核组看板' AND role='ReviewDesk' AND default_scope='ReviewDesk'",
    )
    expect(view).toBeTruthy()
    expect(
      (await admin('mutation{roles(where:{name:{eq:"ReviewDesk"}},delete:true){id}}')).errors,
    ).toBeTruthy()
    expect((await reader(views)).data.bookmarks.items).toEqual([])
    expect(
      (
        await admin(
          'mutation{r:accounts(id:"reader",update:{role:"ReviewDesk"}){role} e:accounts(id:"editor",update:{role:"reviewdesk"}){role}}',
        )
      ).errors,
    ).toBeFalsy()
    expect((await reader(views)).data.bookmarks.items).toEqual([
      { name: '审核组看板', isDefault: true },
    ])
    expect((await editor(views)).data.bookmarks.items).toEqual([])
    const layout = async (token: string) => {
      const rows = (await graphql(p, token, '{cms{name defaultView}}')).data.cms
      return JSON.parse(rows.find((r: { name: string }) => r.name === 'articles').defaultView)
        ?.layout
    }
    expect(await layout(env.CMS_READER_TOKEN!)).toBe('board')
    expect(await layout(env.CMS_EDITOR_TOKEN!)).toBeUndefined()
    await p.goto('/#/operations/1')
    await p.getByLabel('通知角色').selectOption('ReviewDesk')
    await button(p, '保存').click()
    await expect.poll(() => sql('SELECT role FROM app_operations WHERE id=1')).toBe('ReviewDesk')
    const id = (await editor('mutation{articles(insert:{title:"角色通知测试",body:"正文"}){id}}'))
      .data.articles[0].id
    expect((await editor(`mutation{submitReview(id:${id})}`)).errors).toBeFalsy()
    expect(sql('SELECT recipient FROM app_notifications WHERE article_id=' + id)).toBe('reader')
    await p.goto('/#/operations/1')
    await p.getByLabel('操作类型').selectOption('requireBody')
    await expect(p.getByLabel('通知角色')).toHaveCount(0)
    await button(p, '保存').click()
    await expect
      .poll(() =>
        sql(
          "SELECT count(*) FROM app_operations WHERE id=1 AND kind='requireBody' AND role IS NULL",
        ),
      )
      .toBe('1')
  } finally {
    await admin(
      'mutation{operations(id:1,update:{kind:"notify",role:"publisher"}){id} r:accounts(id:"reader",update:{role:"reader"}){id} e:accounts(id:"editor",update:{role:"editor"}){id}}',
    )
    if (view) await admin(`mutation{deleteBookmarks(collection:"articles",items:[{id:"${view}",revision:1}])}`)
    await admin('mutation{roles(where:{name:{in:["ReviewDesk","reviewdesk"]}},delete:true){id}}')
  }
})

test('多策略合并账号和角色授权，暂停后立即撤销', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const reader = (q: string) => graphql(p, env.CMS_READER_TOKEN!, q)
  const stock = sql('select stock from app_products where id=1')
  const edit = 'mutation{products(id:1,update:{stock:37}){id}}'
  const open = (name: string) => p.getByRole('link', { name, exact: true }).click()
  const assign = async (collection: string, name: string) => {
    await open(collection)
    await p.getByRole('checkbox', { name, exact: true }).check()
    await button(p, '访问策略').click()
    await p.getByRole('checkbox', { name: '调整库存', exact: true }).check()
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toBeHidden()
  }
  await login(p, env.CMS_ADMIN_TOKEN)
  p.setDefaultTimeout(6000)
  try {
    await open('访问策略')
    await button(p, '新增').click()
    await p.getByLabel('策略名称').fill('调整库存')
    await p.getByLabel('基础权限').selectOption({ label: '自定义' })
    await p.getByLabel('策略状态').selectOption('active')
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('调整库存')
    const id = sql("select id from app_policies where name='调整库存' and tenant_id='A'")
    await open('策略权限')
    await button(p, '新增').click()
    await p.getByLabel('所属策略').selectOption({ label: '调整库存' })
    await p.getByLabel('授权集合').selectOption({ label: '商品' })
    await expect(p.getByLabel('允许操作')).toContainText('读取')
    await p.getByLabel('允许操作').selectOption('update')
    await p.getByLabel('授权字段').selectOption({ label: '库存' })
    await button(p, '保存').click()
    await expect(p.locator('tbody')).toContainText('调整库存')
    expect((await reader(edit)).errors).toBeTruthy()
    await assign('账号管理', sql("select name from app_accounts where id='reader'"))
    expect(sql(`select field_name from app_permissions where policy_id=${id}`)).toBe('stock')
    const item = await reader('{cmsItemPermissions(collection:products,id:1){update}}')
    expect(item.data.cmsItemPermissions.update).toEqual(['stock'])
    expect(
      (await reader('mutation{products(id:1,update:{stock:38,price:2}){id}}')).errors,
    ).toBeTruthy()
    expect(sql('select stock from app_products where id=1')).toBe(stock)
    expect((await reader(edit)).errors).toBeFalsy()
    expect(sql('select stock from app_products where id=1')).toBe('37')
    await assign('角色管理', 'reader')
    expect(
      (
        await admin(
          `mutation{setAccountPolicies(changes:[{id:"reader",expectedIds:[${id}],ids:[]}])}`,
        )
      ).errors,
    ).toBeFalsy()
    expect(sql(`select count(*) from app_role_policies where role_id=1 and policy_id=${id}`)).toBe(
      '1',
    )
    expect((await reader(edit)).errors).toBeFalsy()
    expect(
      (await admin(`mutation{policies(id:${id},update:{state:"paused"}){id}}`)).errors,
    ).toBeFalsy()
    expect((await reader(edit)).errors).toBeTruthy()
  } finally {
    await admin(
      `mutation{products(id:1,update:{stock:${stock}}){id} policies(where:{name:{eq:"调整库存"}},delete:true){id}}`,
    )
  }
})

test('个人策略只展示授权字段并限制库存编辑', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const stock = sql('select stock from app_products where id=1')
  const price = sql('select price from app_products where id=1')
  const originalRole = sql("select role from app_accounts where id='reader'")
  const created = await admin('mutation{policies(insert:{name:"StockOnly"}){id}}')
  const id = created.data.policies[0].id
  try {
    const rights = await admin(`mutation{
      permissions(insert:[
        {policy:{connect:${id}},collection:"products",operation:"read",fieldName:"name"}
        {policy:{connect:${id}},collection:"products",operation:"read",fieldName:"stock"}
        {policy:{connect:${id}},collection:"products",operation:"update",fieldName:"stock"}
      ]){id}
      accounts(id:"reader",update:{role:null}){id}
      setAccountPolicies(changes:[{id:"reader",ids:[${id}],expectedIds:[]}])
    }`)
    expect(rights.errors).toBeFalsy()
    await login(p, env.CMS_READER_TOKEN)
    await expect(p.getByRole('link', { name: '文章', exact: true })).toHaveCount(0)
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await expect(p.locator('thead')).toContainText('库存')
    await expect(p.locator('thead')).not.toContainText('价格')
    await expect(button(p, '新增')).toHaveCount(0)
    await p
      .getByText(sql('select name from app_products where id=1'), {
        exact: true,
      })
      .first()
      .click()
    await expect(p.getByRole('spinbutton', { name: /价格/ })).toHaveCount(0)
    await p.getByRole('spinbutton', { name: /库存/ }).fill('716')
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(sql('select stock from app_products where id=1')).toBe('716')
    expect(sql('select price from app_products where id=1')).toBe(price)
  } finally {
    const restored = await admin(`mutation{
      accounts(id:"reader",update:{role:${JSON.stringify(originalRole)}}){id}
      policies(id:${id},delete:true){id}
      products(id:1,update:{stock:${stock}}){id}
    }`)
    expect(restored.errors).toBeFalsy()
  }
})

test('策略按分类限定商品，新增自动填写，切换分类刷新订阅', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const reader = (q: string) => graphql(p, env.CMS_READER_TOKEN!, q)
  const originalRole = sql("select role from app_accounts where id='reader'")
  const id = (await admin('mutation{policies(insert:{name:"CategoryOnly"}){id}}')).data.policies[0]
    .id
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '策略权限', exact: true }).click()
    for (const [action, label] of [
      ['read', '生活'],
      ['create', '生活'],
      ['read', '旅行'],
    ] as const) {
      const en = label === '旅行'
      if (en) await button(p, 'English').click()
      await button(p, en ? 'Create' : '新增').click()
      const form = p.getByRole('dialog')
      await form
        .getByLabel(en ? 'Policy' : '所属策略', { exact: true })
        .selectOption({ label: 'CategoryOnly' })
      await form.getByLabel(en ? 'Collection' : '授权集合').selectOption('products')
      await form.getByLabel(en ? 'Allowed action' : '允许操作').selectOption(action)
      const category = form.getByLabel(en ? 'Allowed category' : '授权分类')
      await expect(category.locator('option:checked')).toHaveText(
        en ? 'All categories' : '全部分类',
      )
      await category.selectOption({ label })
      if (action === 'read' && label === '生活') {
        await p.getByLabel('授权集合').selectOption('authors')
        await expect(category).toHaveCount(0)
        await p.getByLabel('授权集合').selectOption('products')
        await expect(category.locator('option:checked')).toHaveText('全部分类')
        await category.selectOption({ label })
      }
      await button(p, en ? 'Save' : '保存').click()
      await expect(form).toHaveCount(0)
      if (en) await button(p, '简体中文').click()
    }
    expect(
      sql(`select count(*) from app_permissions where policy_id=${id} and category_id=3`),
    ).toBe('2')
    expect(
      (
        await admin(`mutation{
      accounts(id:"reader",update:{role:null}){id}
      setAccountPolicies(changes:[{id:"reader",ids:[${id}],expectedIds:[]}])
    }`)
      ).errors,
    ).toBeFalsy()
    const other = await admin(
      'mutation{products(insert:{name:"分类切换样本",price:22,category:{connect:2}}){id}}',
    )
    expect(other.errors).toBeFalsy()
    const created = await reader('mutation{products(insert:{name:"分类预设样本",price:21}){id}}')
    expect(created.errors).toBeFalsy()
    expect(sql("select category_id from app_products where name='分类预设样本'")).toBe('3')
    const counts = async () =>
      String((await reader('{products{countRows}}')).data.products[0].countRows)
    expect(await counts()).toBe(
      sql("select count(*) from app_products where tenant_id='A' and category_id in (2,3)"),
    )
    await button(p, '切换账号').click()
    await login(p, env.CMS_READER_TOKEN)
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await expect(p.locator('tbody')).toContainText('分类预设样本')
    await expect(p.locator('tbody')).toContainText('分类切换样本')
    const revoked = await admin(
      `mutation{permissions(where:{policyId:{eq:${id}},operation:{eq:"read"},categoryId:{eq:2}},delete:true){id}}`,
    )
    expect(revoked.errors).toBeFalsy()
    expect(revoked.data.permissions).toHaveLength(1)
    await expect(p.locator('tbody')).not.toContainText('分类切换样本')
    await expect(p.locator('tbody')).toContainText('分类预设样本')
    expect(await counts()).toBe(
      sql("select count(*) from app_products where tenant_id='A' and category_id=3"),
    )
    const changed = await admin(
      `mutation{permissions(where:{policyId:{eq:${id}},operation:{eq:"read"}},update:{category:{connect:2}}){id}}`,
    )
    expect(changed.errors).toBeFalsy()
    await expect(p.locator('tbody')).toContainText('分类切换样本')
    await expect(p.locator('tbody')).not.toContainText('分类预设样本')
    expect(await counts()).toBe(
      sql("select count(*) from app_products where tenant_id='A' and category_id=2"),
    )
  } finally {
    const restored = await admin(`mutation{
      accounts(id:"reader",update:{role:${JSON.stringify(originalRole)}}){id}
      policies(id:${id},delete:true){id}
      products(where:{name:{in:["分类预设样本","分类切换样本"]}},delete:true){id}
    }`)
    expect(restored.errors).toBeFalsy()
  }
})

test('写入校验按策略生效，失败回滚，暂停后立即解除', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const stock = () => sql('select stock from app_products where id=1')
  const original = stock()
  const id = (await admin('mutation{policies(insert:{name:"InventoryGuard"}){id}}')).data
    .policies[0].id
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '写入校验', exact: true }).click()
    await button(p, '新增').click()
    await p.getByLabel('所属策略').selectOption({ label: 'InventoryGuard' })
    await p.getByLabel('校验集合').selectOption('products')
    await p.getByLabel('写入操作').selectOption('update')
    await p.getByLabel('校验字段').selectOption('stock')
    const rule = p.getByLabel('校验规则')
    const threshold = p.getByLabel('数值或字符数')
    await rule.selectOption('minimum')
    await threshold.fill('7')
    await rule.selectOption('required')
    await expect(threshold).toHaveCount(0)
    await rule.selectOption('minimum')
    await expect(threshold).toHaveValue('')
    await threshold.fill('5')
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(sql(`select threshold from app_validations where policy_id=${id}`)).toBe('5')
    expect(
      (
        await admin(
          `mutation{setAccountPolicies(changes:[{id:"editor",ids:[${id}],expectedIds:[]}])}`,
        )
      ).errors,
    ).toBeUndefined()
    expect(
      (
        await editor(
          'mutation{a:products(id:1,update:{stock:7}){id} b:products(id:1,update:{stock:4}){id}}',
        )
      ).errors[0].message,
    ).toContain('validation minimum stock 5')
    expect(stock()).toBe(original)
    const skipped = (
      await editor('mutation{products(insert:{name:"库存校验样品",price:9,stock:8}){id}}')
    ).data.products[0].id
    try {
      const batch = await editor(
        `mutation{first:products(id:1,update:{stock:7}){id} batch:products(where:{id:{eq:1}},changes:[{id:${skipped},patch:{stock:6}},{id:1,patch:{stock:4}}]){id}}`,
      )
      expect(batch.errors[0]).toMatchObject({
        message: 'validation minimum stock 5',
        path: ['batch'],
        extensions: { inputPath: ['changes', 1, 'patch'] },
      })
      expect(stock()).toBe(original)
      expect(sql(`select stock from app_products where id=${skipped}`)).toBe('8')
    } finally {
      expect(
        (await editor(`mutation{products(id:${skipped},delete:true){id}}`)).errors,
      ).toBeUndefined()
    }
    await button(p, '切换账号').click()
    await login(p)
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await p
      .getByText(sql('select name from app_products where id=1'), {
        exact: true,
      })
      .first()
      .click()
    const input = p.getByRole('spinbutton', { name: /库存/ })
    await input.fill('4')
    await button(p, '保存').click()
    await expect(p.getByText(/数值或字符数不能小于/).first()).toBeVisible()
    await input.fill('5')
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(stock()).toBe('5')
    expect(
      (await admin(`mutation{policies(id:${id},update:{state:"paused"}){id}}`)).errors,
    ).toBeUndefined()
    expect((await editor('mutation{products(id:1,update:{stock:4}){id}}')).errors).toBeUndefined()
    expect(stock()).toBe('4')
  } finally {
    expect(
      (
        await admin(
          `mutation{products(id:1,update:{stock:${original}}){id} policies(id:${id},delete:true){id}}`,
        )
      ).errors,
    ).toBeUndefined()
    expect(sql(`select count(*) from app_validations where policy_id=${id}`)).toBe('0')
  }
})
test('文件夹按祖先或后代筛选并恢复遍历深度', async ({ page: p }) => {
  const run = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const walk = schema.getType('FoldersWalkWhere')
  if (!isInputObjectType(walk)) throw new Error('Missing folder traversal')
  expect(String(walk.getFields().where.type)).toBe('FoldersWhere!')
  expect(String(walk.getFields().direction.type)).toBe('Walk!')
  expect(String(walk.getFields().depth.type)).toBe('Int!')
  const ids: string[] = []
  try {
    for (const name of ['筛选总目录', '筛选分卷', '筛选原件']) {
      const parent = ids.length ? ',parentId:' + ids.at(-1) : ''
      const result = await run(`mutation{folders(insert:{name:"${name}"${parent}}){id}}`)
      ids.push(result.data.folders[0].id)
    }
    const count = sql(
      `select count(*) from app_folders a join app_folders b on b.parent_id=a.id and b.tenant_id=a.tenant_id left join app_folders c on c.parent_id=b.id and c.tenant_id=b.tenant_id where a.tenant_id='A' and (b.name='筛选原件' or c.name='筛选原件')`,
    )
    expect(count).toBe('2')
    await login(p)
    await p.getByRole('link', { name: '文件夹', exact: true }).click()
    await button(p, '筛选').click()
    await p.getByLabel('添加关联条件', { exact: true }).last().selectOption('walk')
    const depth = p.getByLabel('最多层数', { exact: true })
    const name = p.locator('.rule input')
    const rows = p.locator('tbody tr')
    await expect(depth).toHaveValue('16')
    await depth.selectOption('1')
    await name.fill('筛选原件')
    await button(p, '完成').click()
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText('筛选分卷')
    await button(p, '筛选 1').click()
    await depth.selectOption('2')
    await button(p, '完成').click()
    await expect(rows).toHaveCount(Number(count))
    await openViews(p)
    await p.getByPlaceholder('视图名称').fill('递归目录')
    await button(p, '保存当前视图').click()
    await expect(p.getByPlaceholder('视图名称')).toHaveCount(0)
    await p.reload()
    await openViews(p)
    await button(p, '递归目录').click()
    await expect(rows).toHaveCount(2)
    await button(p, '筛选 1').click()
    await expect(depth).toHaveValue('2')
    await p.getByLabel('遍历方向').selectOption('parents')
    await name.fill('筛选总目录')
    await button(p, '完成').click()
    await expect(rows).toHaveCount(2)
    await expect(rows.filter({ hasText: '筛选原件' })).toHaveCount(1)
    await openViews(p)
    await button(p, '删除视图 递归目录').click()
  } finally {
    for (const id of ids.reverse()) await run(`mutation{folders(id:${id},delete:true){id}}`)
  }
})
test('策略新增默认值区分省略和显式值，校验冲突与暂停', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const ids = (
    await admin('mutation{policies(insert:[{name:"CreateDefaults"},{name:"OtherDefaults"}]){id}}')
  ).data.policies.map((x: { id: string }) => x.id)
  const [first, second] = ids
  const set = async (next: string[], before: string[]) => {
    expect(
      (
        await admin(
          `mutation{setAccountPolicies(changes:[{id:"editor",ids:[${next}],expectedIds:[${before}]}])}`,
        )
      ).errors,
    ).toBeUndefined()
  }
  const stock = () =>
    sql("select stock from app_products where tenant_id='A' and name='默认库存样品'")
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '新增默认值', exact: true }).click()
    await button(p, '新增').click()
    await p.getByLabel('所属策略').selectOption({ label: 'CreateDefaults' })
    const collection = p.getByLabel('默认值集合')
    const field = p.getByLabel('默认值字段')
    await collection.selectOption('authors')
    await field.selectOption('bio')
    await p.getByLabel('默认文本').fill('不应写入')
    await collection.selectOption('products')
    await field.selectOption('stock')
    await expect(p.getByLabel('默认文本')).toHaveCount(0)
    await p.getByLabel('默认整数').fill('12')
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(
      sql(
        `select integer_value from app_field_defaults where policy_id=${first} and text_value is null`,
      ),
    ).toBe('12')
    await button(p, '新增').click()
    await p.getByLabel('所属策略').selectOption({ label: 'CreateDefaults' })
    await collection.selectOption('products')
    await field.selectOption('categoryId')
    await expect(p.getByLabel('默认整数')).toHaveCount(0)
    await p.getByLabel('默认分类').selectOption({ label: '旅行' })
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(
      sql(
        `select category_id from app_field_defaults where policy_id=${first} and field_name='categoryId'`,
      ),
    ).toBe('2')
    expect((await editor('{fieldDefaults{id}}')).errors).toBeTruthy()
    expect(
      (
        await admin(
          `mutation{fieldDefaults(insert:[{policy:{connect:${first}},collection:"authors",fieldName:"bio",textValue:"未填写介绍",integerValue:null},{policy:{connect:${second}},collection:"products",fieldName:"stock",textValue:null,integerValue:21}]){id}}`,
        )
      ).errors,
    ).toBeUndefined()
    await set([first], [])
    const sample = 'mutation{products(insert:{name:"默认库存样品",price:8}){id stock}}'
    const created = await editor(sample)
    expect(created.errors).toBeUndefined()
    expect(stock()).toBe('12')
    expect(sql("select category_id from app_products where name='默认库存样品'")).toBe('2')
    expect(
      (
        await editor(
          'mutation{products(insert:[{name:"选择分类",price:8,category:{connect:1}},{name:"清空分类",price:8,category:null}]){id}}',
        )
      ).errors,
    ).toBeUndefined()
    expect(
      sql(
        "select count(*) from app_products where (name='选择分类' and category_id=1) or (name='清空分类' and category_id is null)",
      ),
    ).toBe('2')
    const unchanged = await editor(
      `mutation{products(id:${created.data.products[0].id},update:{price:9}){stock}}`,
    )
    expect(unchanged.errors).toBeUndefined()
    expect(stock()).toBe('12')
    const authors = await editor(
      'mutation{authors(insert:[{name:"默认作者"},{name:"空白作者",bio:null}]){name bio}}',
    )
    expect(authors.data.authors).toEqual([
      { name: '默认作者', bio: '未填写介绍' },
      { name: '空白作者', bio: null },
    ])
    await set(ids, [first])
    expect((await editor(sample)).errors[0].message).toContain('invalid insert default for stock')
    expect(
      (await editor('mutation{products(insert:{name:"显式零库存",price:8,stock:0}){id}}')).errors,
    ).toBeUndefined()
    expect(sql("select stock from app_products where name='显式零库存'")).toBe('0')
    expect(
      (
        await admin(
          `mutation{policies(id:${second},update:{state:"paused"}){id} validations(insert:{policy:{connect:${first}},collection:"products",fieldName:"stock",operation:"create",rule:"minimum",threshold:15}){id}}`,
        )
      ).errors,
    ).toBeUndefined()
    expect((await editor(sample)).errors[0].message).toContain('validation minimum stock 15')
    expect(sql("select count(*) from app_products where name='默认库存样品'")).toBe('1')
    expect(
      (await admin(`mutation{policies(id:${first},update:{state:"paused"}){id}}`)).errors,
    ).toBeUndefined()
    expect(
      (await editor('mutation{products(insert:{name:"暂停默认库存",price:8}){id}}')).errors,
    ).toBeUndefined()
    expect(sql("select stock from app_products where name='暂停默认库存'")).toBe('0')
  } finally {
    for (const id of ids) await admin(`mutation{policies(id:${id},delete:true){id}}`)
    expect(sql(`select count(*) from app_field_defaults where policy_id in (${ids})`)).toBe('0')
  }
})

test('文章分类、作者授权与草稿限制同时生效', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const reader = (q: string) => graphql(p, env.CMS_READER_TOKEN!, q)
  const role = sql("select role from app_accounts where id='reader'")
  const id = (await admin('mutation{policies(insert:{name:"ArticleScope"}){id}}')).data.policies[0]
    .id
  try {
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '策略权限', exact: true }).click()
    for (const op of ['read', 'create', 'update']) {
      const en = op === 'update'
      if (en) await button(p, 'English').click()
      await button(p, en ? 'Create' : '新增').click()
      const form = p.getByRole('dialog')
      await form
        .getByLabel(en ? 'Policy' : '所属策略', { exact: true })
        .selectOption({ label: 'ArticleScope' })
      const collection = form.getByLabel(en ? 'Collection' : '授权集合')
      await collection.selectOption('articles')
      const author = form.getByLabel(en ? 'Allowed author' : '授权作者')
      await expect(author.locator('option:checked')).toHaveText(en ? 'All authors' : '全部作者')
      if (en) {
        await author.selectOption({ label: '周禾' })
        await collection.selectOption('products')
        await expect(author).toHaveCount(0)
        await collection.selectOption('articles')
        await expect(author.locator('option:checked')).toHaveText('All authors')
      }
      await form.getByLabel(en ? 'Allowed action' : '允许操作').selectOption(op)
      await form.getByLabel(en ? 'Allowed category' : '授权分类').selectOption({ label: '旅行' })
      await author.selectOption({ label: '林安' })
      await button(p, en ? 'Save' : '保存').click()
      await expect(form).toHaveCount(0)
      if (en) await button(p, '简体中文').click()
    }
    expect(
      sql(
        `select count(*) from app_permissions where policy_id=${id} and category_id=2 and author_id=1 and collection='articles'`,
      ),
    ).toBe('3')
    expect(
      (
        await admin(`mutation{
   accounts(id:"reader",update:{role:null}){id}
   setAccountPolicies(changes:[{id:"reader",ids:[${id}],expectedIds:[]}])
   articles(insert:{title:"其他分类草稿",category:{connect:1},author:{connect:1}}){id}
  }`)
      ).errors,
    ).toBeFalsy()
    expect(
      (await reader('mutation{articles(insert:{title:"授权分类草稿"}){id}}')).errors,
    ).toBeFalsy()
    expect(
      sql("select category_id from app_articles where author_id=1 and title='授权分类草稿'"),
    ).toBe('2')
    expect(
      (
        await reader(
          'mutation{articles(where:{title:{in:["其他分类草稿","授权分类草稿"]}},update:{body:"限定内容"}){id}}',
        )
      ).errors,
    ).toBeFalsy()
    expect(
      sql("select count(*) from app_articles where title='授权分类草稿' and body='限定内容'"),
    ).toBe('1')
    expect(
      sql("select count(*) from app_articles where title='其他分类草稿' and body='限定内容'"),
    ).toBe('0')
    const first = sql("select id from app_articles where title='授权分类草稿'")
    const second = sql("select id from app_articles where title='其他分类草稿'")
    expect(
      (
        await admin(`mutation{
          permissions(insert:{policy:{connect:${id}},collection:"translations",operation:"read"}){id}
          translations(insert:[
            {article:{connect:${first}},locale:"fr",title:"旅行译文"}
            {article:{connect:${second}},locale:"fr",title:"设计译文"}
          ]){id}
        }`)
      ).errors,
    ).toBeFalsy()
    await button(p, '切换账号').click()
    await login(p, env.CMS_READER_TOKEN)
    await p.getByRole('link', { name: '文章', exact: true }).click()
    await expect(p.locator('tbody')).toContainText('授权分类草稿')
    await expect(p.locator('tbody')).not.toContainText('其他分类草稿')
    expect(
      (
        await admin(
          `mutation{permissions(where:{policyId:{eq:${id}},operation:{eq:"read"},collection:{eq:"articles"}},update:{category:{connect:1}}){id}}`,
        )
      ).errors,
    ).toBeFalsy()
    await expect(p.locator('tbody')).toContainText('其他分类草稿')
    await expect(p.locator('tbody')).not.toContainText('授权分类草稿')
    await p.goto('/#/translations')
    await expect(p.locator('tbody')).toContainText('设计译文')
    await expect(p.locator('tbody')).not.toContainText('旅行译文')
    expect(
      (
        await admin(
          `mutation{permissions(where:{policyId:{eq:${id}},operation:{eq:"read"},collection:{eq:"articles"}},update:{category:{connect:2}}){id}}`,
        )
      ).errors,
    ).toBeFalsy()
    await expect(p.locator('tbody')).toContainText('旅行译文')
    await expect(p.locator('tbody')).not.toContainText('设计译文')
  } finally {
    expect(
      (
        await admin(`mutation{
   accounts(id:"reader",update:{role:${JSON.stringify(role)}}){id}
   policies(id:${id},delete:true){id}
   articles(where:{title:{in:["其他分类草稿","授权分类草稿"]}},delete:true){id}
  }`)
      ).errors,
    ).toBeFalsy()
  }
})

test('只写文章仅显示新增表单且提交不回读', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const reader = (q: string) => graphql(p, env.CMS_READER_TOKEN!, q)
  const role = sql("select role from app_accounts where id='reader'")
  const id = (await admin('mutation{policies(insert:{name:"WriteOnly"}){id}}')).data.policies[0].id
  try {
    expect(
      (
        await admin(`mutation{
      permissions(insert:{policy:{connect:${id}},collection:"articles",operation:"create",fieldName:"title"}){id}
      accounts(id:"reader",update:{role:null}){id}
      setAccountPolicies(changes:[{id:"reader",ids:[${id}],expectedIds:[]}])
    }`)
      ).errors,
    ).toBeFalsy()
    expect((await reader('{articles{id}}')).errors).toBeTruthy()
    expect((await reader('mutation{articles(insert:{title:"只写投稿"}){id}}')).errors).toBeTruthy()
    const operations: string[] = []
    p.on('request', (r) => {
      if (r.method() === 'POST' && r.url().endsWith('/graphql'))
        operations.push(r.postDataJSON().query)
    })
    await p.goto('/')
    await p.getByPlaceholder('访问令牌').fill(env.CMS_READER_TOKEN!)
    await button(p, '进入工作台').click()
    await p.getByRole('link', { name: '文章', exact: true }).click()
    await expect(p.getByText('仅可新增记录，提交后无法查看。')).toBeVisible()
    await expect(p.locator('tbody')).toHaveCount(0)
    await button(p, '新增').click()
    await p.getByLabel('文章标题').fill('只写投稿')
    await expect(p.getByRole('combobox', { name: '分类', exact: true })).toHaveCount(0)
    await button(p, '保存').click()
    await expect(p.getByLabel('文章标题')).toHaveCount(0)
    expect(sql("select count(*) from app_articles where title='只写投稿' and tenant_id='A'")).toBe(
      '1',
    )
    await p.goto('/#/articles/1')
    await expect(p).toHaveURL(/#\/articles$/)
    await button(p, 'English').click()
    await expect(button(p, 'Create')).toBeVisible()
    expect(operations.filter((q) => /\barticles\s*\(/.test(q))).toEqual([
      expect.stringContaining('returnRows:false'),
    ])
  } finally {
    expect(
      (
        await admin(`mutation{
      accounts(id:"reader",update:{role:${JSON.stringify(role)}}){id}
      policies(id:${id},delete:true){id}
      articles(where:{title:{eq:"只写投稿"}},delete:true){id}
    }`)
      ).errors,
    ).toBeFalsy()
  }
})

test('混合字段权限允许提交价格且列表、详情、导出均不可见', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const reader = (query: string) => graphql(p, env.CMS_READER_TOKEN!, query)
  const role = sql("select role from app_accounts where id='reader'")
  const id = (await admin('mutation{policies(insert:{name:"MixedFields"}){id}}')).data.policies[0]
    .id
  try {
    const rights = await admin(`mutation{
      permissions(insert:[
        {policy:{connect:${id}},collection:"products",operation:"read",fieldName:"name"}
        {policy:{connect:${id}},collection:"products",operation:"create",fieldName:"name"}
        {policy:{connect:${id}},collection:"products",operation:"create",fieldName:"price"}
      ]){id}
      accounts(id:"reader",update:{role:null}){id}
      setAccountPolicies(changes:[{id:"reader",ids:[${id}],expectedIds:[]}])
    }`)
    expect(rights.errors).toBeFalsy()
    expect((await reader('{products{price}}')).errors).toBeTruthy()
    expect(
      (await reader('mutation{products(insert:{name:"混合报价",price:10}){price}}')).errors,
    ).toBeTruthy()
    await login(p, env.CMS_READER_TOKEN)
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await expect(p.locator('thead')).toContainText('商品名')
    await expect(p.locator('thead')).not.toContainText('价格')
    await button(p, '新增').click()
    await p.getByLabel('商品名').fill('混合报价')
    await p.getByLabel('价格').fill('786')
    await expect(p.getByRole('dialog').getByLabel('库存')).toHaveCount(0)
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(sql("select price from app_products where name='混合报价'")).toBe('786')
    const byPrice =
      '{products(search:"786",where:{name:{eq:"混合报价"}}){id} matched:products(search:"786",where:{name:{eq:"混合报价"}}){countRows}}'
    expect(validate(schema, parse(byPrice))).toEqual([])
    expect((await admin(byPrice)).data.products).toHaveLength(1)
    expect((await reader(byPrice)).data).toEqual({
      products: [],
      matched: [{ countRows: '0' }],
    })
    expect((await reader('{products(where:{price:{eq:786}}){id}}')).errors).toBeTruthy()
    await p.getByPlaceholder('搜索 商品').fill('786')
    await expect(p.getByText('没有记录', { exact: true })).toBeVisible()
    await p.getByPlaceholder('搜索 商品').fill('混合报价')
    await p.getByText('混合报价', { exact: true }).click()
    await expect(p.getByRole('dialog')).toBeVisible()
    await expect(p.getByRole('dialog').getByLabel('价格')).toHaveCount(0)
    await p.keyboard.press('Escape')
    await expect(p.getByRole('dialog')).toHaveCount(0)
    await button(p, '更多操作').click()
    const download = p.waitForEvent('download')
    await p.getByText('导出所选或本页 CSV').click()
    const { readFileSync } = await import('node:fs')
    const csv = readFileSync(await (await download).path(), 'utf8')
    expect(csv).toContain('混合报价')
    expect(csv).not.toMatch(/price|786/)
    expect(
      (
        await admin(
          'mutation{products(where:{name:{eq:"混合报价"}},update:{name:"混合报价更新",price:788}){id}}',
        )
      ).errors,
    ).toBeFalsy()
    await expect(p.getByText('混合报价更新', { exact: true })).toBeVisible()
    await expect(p.locator('tbody')).not.toContainText('788')
    await p.locator('input[accept=".csv"]').setInputFiles({
      name: 'items.csv',
      mimeType: 'text/csv',
      buffer: Buffer.from('name,price\n混合导入,785'),
    })
    await expect.poll(() => sql("select price from app_products where name='混合导入'")).toBe('785')
  } finally {
    expect(
      (
        await admin(`mutation{
      accounts(id:"reader",update:{role:${JSON.stringify(role)}}){id}
      policies(id:${id},delete:true){id}
      products(where:{name:{in:["混合报价","混合报价更新","混合导入"]}},delete:true){id}
    }`)
      ).errors,
    ).toBeFalsy()
  }
})

test('批量账号策略保留半选，统一分配与撤销，冲突全部回滚', async ({ page: p }) => {
  p.setDefaultTimeout(6000)
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const create = await admin(
    'mutation{policies(insert:[{name:"分批甲"},{name:"分批乙"}]){id name}}',
  )
  expect(create.errors).toBeFalsy()
  const [a, b] = ['分批甲', '分批乙'].map(
    (name) => create.data.policies.find((r: { name: string }) => r.name === name).id,
  )
  const existing = (policy: string) =>
    sql(`select account_id from app_account_policies where policy_id=${policy} order by account_id`)
  const requests: string[] = []
  let mixed = false
  p.on('request', (r) => {
    if (r.method() !== 'POST' || !r.url().endsWith('/graphql')) return
    const { query, variables } = r.postDataJSON()
    if (query.startsWith('query Members(')) {
      expect(variables.ids).toHaveLength(2)
      requests.push('read')
    } else if (query.startsWith('mutation Edit(') && query.includes('Policies(changes:')) {
      expect(query.match(/:set(?:Account|Role)Policies\(changes:/g)).toHaveLength(mixed ? 2 : 1)
      const groups = Object.values(variables) as { id: string }[][]
      expect(groups).toHaveLength(mixed ? 2 : 1)
      expect(groups.map((rows) => rows.map((r) => r.id).sort())).toEqual(
        mixed
          ? [
              ['editor', 'reader'],
              ['1', '2'],
            ]
          : requests.length === 7
            ? [['1', '2']]
            : [['editor', 'reader']],
      )
      requests.push('save')
    }
  })
  const select = async (roles = false) => {
    const table = roles ? 'app_roles' : 'app_accounts'
    const count = Number(sql(`select count(*) from ${table} where tenant_id='A'`))
    if (count > 10) await p.getByLabel('每页条数').selectOption('100')
    await expect(p.locator('tbody tr')).toHaveCount(count)
    for (const id of ['reader', 'editor']) {
      const name = roles ? id : sql(`select name from app_accounts where id='${id}'`)
      await p.getByRole('checkbox', { name, exact: true }).check()
    }
    await button(p, '访问策略').click()
    await expect(p.getByText(/半选项仅关联部分记录/)).toBeVisible()
  }
  const box = (name: string) => p.getByRole('dialog').getByRole('checkbox', { name, exact: true })
  const save = async () => {
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toBeHidden()
  }
  try {
    expect(
      (
        await admin(
          `mutation{setAccountPolicies(changes:[{id:"reader",ids:[${a}],expectedIds:[]}])}`,
        )
      ).errors,
    ).toBeFalsy()
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '账号管理', exact: true }).click()
    await select()
    await expect(box('分批甲')).toHaveJSProperty('indeterminate', true)
    await box('分批乙').check()
    await save()
    expect(existing(a)).toBe('reader')
    expect(existing(b)).toBe('editor\nreader')
    await select()
    await box('分批甲').click()
    await box('分批乙').uncheck()
    await save()
    expect(existing(a)).toBe('editor\nreader')
    expect(existing(b)).toBe('')
    await select()
    await box('分批乙').check()
    expect(
      (
        await admin(
          `mutation{setAccountPolicies(changes:[{id:"reader",ids:[],expectedIds:[${a}]}])}`,
        )
      ).errors,
    ).toBeFalsy()
    await button(p, '保存').click()
    await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
    expect(existing(a)).toBe('editor')
    expect(existing(b)).toBe('')
    await button(p, '取消').last().click()
    await p.getByRole('link', { name: '角色管理', exact: true }).click()
    await select(true)
    await box('分批乙').check()
    await save()
    expect(sql(`select role_id from app_role_policies where policy_id=${b} order by role_id`)).toBe(
      '1\n2',
    )
    expect(
      sql('select count(*) from app_role_policies where role_id in (1,2) and role_id=policy_id'),
    ).toBe('2')
    expect(requests).toEqual(Array(4).fill(['read', 'save']).flat())
    mixed = true
    const addAccounts = async () => {
      await p.getByRole('button', { name: /同时编辑.*账号管理/ }).click()
      for (const id of ['reader', 'editor'])
        await box(sql(`select name from app_accounts where id='${id}'`)).check()
      await button(p, '应用').click()
    }
    await select(true)
    await box('分批甲').check()
    await addAccounts()
    await expect(box('分批乙')).toHaveJSProperty('indeterminate', true)
    await expect(box('分批甲')).toBeChecked()
    await save()
    expect(existing(a)).toBe('editor\nreader')
    expect(existing(b)).toBe('')
    for (const policy of [a, b])
      expect(
        sql(`select role_id from app_role_policies where policy_id=${policy} order by role_id`),
      ).toBe('1\n2')
    expect(requests.slice(-3)).toEqual(['read', 'read', 'save'])
    const ruleIds = (kind: string) =>
      sql(`select id from app_${kind}_policies where policy_id=${a} order by ${kind}_id`).split(
        '\n',
      )
    const accounts = ruleIds('account')
    const roles = ruleIds('role')
    expect(new Set([...accounts, ...roles]).size).toBe(4)
    for (const id of [...accounts, ...roles])
      expect(id).toMatch(/^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/)
    const rules = `{accountPolicies(id:"${accounts[0]}"){id accountId policyId} rolePolicies(id:"${roles[0]}"){id roleId policyId}}`
    const read = await admin(rules)
    expect(read.errors).toBeFalsy()
    const integer = env.CMS_TEST_DRIVER ? Number : String
    expect(read.data.accountPolicies).toEqual([
      { id: accounts[0], accountId: 'editor', policyId: integer(a) },
    ])
    expect(read.data.rolePolicies).toEqual([
      { id: roles[0], roleId: integer(1), policyId: integer(a) },
    ])
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, rules)).errors).toBeTruthy()
    for (const root of ['rolePolicies', 'accountPolicies']) {
      const args = schema
        .getMutationType()!
        .getFields()
        [root].args.map((arg) => arg.name)
      expect(args).toContain('changes')
      expect(args).not.toContain('insert')
      expect(args).not.toContain('delete')
    }
    const order = (first: number, second: number, prior: string) =>
      `mutation{accountPolicies(changes:[
        {id:"${accounts[0]}",expected:{sort:{${prior}}},patch:{sort:${first}}},
        {id:"${accounts[1]}",expected:{sort:{${prior}}},patch:{sort:${second}}}
      ]){id sort}}`
    const initial = order(2, 1, 'isNull:true')
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, initial)).errors).toBeTruthy()
    expect((await admin(initial)).errors).toBeFalsy()
    const sorted = await admin(
      `{accountPolicies(where:{policyId:{eq:${JSON.stringify(integer(a))}}},orderBy:{sort:asc}){id sort}}`,
    )
    expect(sorted.errors).toBeFalsy()
    expect(sorted.data.accountPolicies).toEqual([
      { id: accounts[1], sort: 1 },
      { id: accounts[0], sort: 2 },
    ])
    expect((await admin(order(3, 4, 'eq:2'))).errors).toBeTruthy()
    const storedOrder = () =>
      sql(`select sort from app_account_policies where policy_id=${a} order by account_id`)
    expect(storedOrder()).toBe('2\n1')
    expect(
      (await admin(`mutation{accountPolicies(id:"${accounts[0]}",update:{policyId:${b}}){id}}`))
        .errors,
    ).toBeTruthy()
    await select(true)
    await addAccounts()
    await box('分批甲').uncheck()
    expect(
      (
        await admin(
          `mutation{setRolePolicies(changes:[{id:2,ids:[2,${a}],expectedIds:[2,${a},${b}]}])}`,
        )
      ).errors,
    ).toBeFalsy()
    await button(p, '保存').click()
    await expect(p.getByText('关联记录已变更，请重新打开后再编辑。')).toBeVisible()
    expect(existing(a)).toBe('editor\nreader')
    expect(sql(`select role_id from app_role_policies where policy_id=${a} order by role_id`)).toBe(
      '1\n2',
    )
    expect(sql(`select role_id from app_role_policies where policy_id=${b}`)).toBe('1')
    expect(storedOrder()).toBe('2\n1')
    expect(ruleIds('account')).toEqual(accounts)
    expect(ruleIds('role')).toEqual(roles)
    await button(p, '取消').last().click()
    await p.goto(`/#/accountPolicies/${accounts[0]}`)
    const sort = p.getByRole('dialog').getByLabel('排序值')
    await expect(sort).toHaveValue('2')
    await sort.fill('5')
    await save()
    expect(storedOrder()).toBe('5\n1')
    expect(ruleIds('account')).toEqual(accounts)
    const meta = '{cms{name canDelete deleteAction}}'
    const rule = (c: { name: string }) => c.name === 'accessRules'
    expect((await admin(meta)).data.cms.find(rule)).toMatchObject({
      canDelete: true,
      deleteAction: 'deleteAccessRules',
    })
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, meta)).data.cms.find(rule)).toBeUndefined()
    const allIds = [...accounts, ...roles].sort()
    const ruleType = schema.getType('AccessRules')
    if (!isObjectType(ruleType)) throw new Error('Missing access rule type')
    for (const field of ['accountId', 'roleId', 'policyId'])
      expect(String(ruleType.getFields()[field].type).replace(/!$/, '')).toBe('ID')
    const filter = `where:{policyId:{eq:${JSON.stringify(a)}}}`
    const page = (offset: number) =>
      `{accessRules(${filter},orderBy:{id:asc},limit:2,offset:${offset}){id policyName accountId roleId sort}}`
    const firstPage = await admin(page(0))
    expect(firstPage.errors).toBeFalsy()
    const rows = [...firstPage.data.accessRules, ...(await admin(page(2))).data.accessRules]
    expect(rows.map((row) => row.id)).toEqual(allIds)
    expect(rows.find((row) => row.id === accounts[0])).toMatchObject({
      accountId: 'editor',
      roleId: null,
      sort: 5,
      policyName: '分批甲',
    })
    expect(rows.find((row) => row.id === roles[0])).toMatchObject({
      accountId: null,
      roleId: '1',
      sort: null,
      policyName: '分批甲',
    })
    const remove = (...ids: string[]) => `mutation{deleteAccessRules(ids:${JSON.stringify(ids)})}`
    const both = remove(accounts[0], roles[0])
    for (const doc of [page(0), both])
      expect((await graphql(p, env.CMS_EDITOR_TOKEN!, doc)).errors).toBeTruthy()
    const other = sql("select id from app_role_policies where tenant_id='B' limit 1")
    expect(other).toBeTruthy()
    const byId = await admin(
      `{local:accessRules(id:"${roles[1]}"){id} foreign:accessRules(id:"${other}"){id}}`,
    )
    expect(byId.errors).toBeFalsy()
    expect(byId.data).toEqual({ local: [{ id: roles[1] }], foreign: [] })
    for (const doc of [
      remove(),
      remove(accounts[0], accounts[0]),
      remove(roles[0], other),
      `mutation{a:deleteAccessRules(ids:["${accounts[0]}","${roles[0]}"]) b:deleteAccessRules(ids:["${accounts[0]}"])}`,
    ])
      expect((await admin(doc)).errors).toBeTruthy()
    expect(ruleIds('account')).toEqual(accounts)
    expect(ruleIds('role')).toEqual(roles)
    await p.goto('/#/accessRules')
    const selected = p.locator('tbody tr').filter({ hasText: '分批甲' })
    await expect(selected).toHaveCount(4)
    for (const box of await selected.getByRole('checkbox').all()) await box.check()
    await button(p, '删除').click()
    await button(p, '确认删除').click()
    await expect(selected).toHaveCount(0)
    expect(existing(a)).toBe('')
    expect(sql(`select id from app_role_policies where policy_id=${a}`)).toBe('')
    expect(sql(`select id from app_role_policies where id='${other}'`)).toBe(other)
    expect(sql(`select role_id from app_role_policies where policy_id=${b}`)).toBe('1')
    const last = sql(`select id from app_role_policies where policy_id=${b}`)
    expect((await admin(remove(last))).data.deleteAccessRules).toBe(true)
    expect(sql(`select count(*) from app_role_policies where policy_id=${b}`)).toBe('0')
  } finally {
    expect(
      (await admin(`mutation{policies(where:{id:{in:[${a},${b}]}},delete:true){id}}`)).errors,
    ).toBeFalsy()
  }
})

test('访问规则按 UUID 转移、批量改策略、清空排序和冲突回滚', async ({ page: p }) => {
  p.setDefaultTimeout(6500)
  const admin = (q: Operation) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const created = await admin(
    'mutation{policies(insert:[{name:"转移甲"},{name:"转移乙"}]){id name}}',
  )
  expect(created.errors).toBeFalsy()
  const [a, b] = ['转移甲', '转移乙'].map((name) =>
    String(created.data.policies.find((x: { name: string }) => x.name === name).id),
  )
  const insert = (items: string) =>
    `mutation{createAccessRules(items:${items}){id policy{name} role{name} account{id} sort}}`
  const patch = (ids: string[], input: string) =>
    `mutation{updateAccessRules(changes:[${ids.map((id) => `{id:"${id}",patch:${input}}`).join(',')}]){id policy{name}}}`
  const owner = (id: string, source: 'role' | 'account') =>
    sql(`select ${source}_id from app_${source}_policies where id='${id}'`)
  const rule = (id: string) => sql(`select policy_id from app_access_rules where id='${id}'`)
  const order = (id: string) =>
    sql(`select sort from app_access_rules where id='${id}' and sort is not null`)
  const form = p.getByRole('dialog')
  const save = async () => {
    await button(p, '保存').click()
    await expect(form).toBeHidden()
  }
  try {
    const pair = insert(
      `[{roleId:1,policyId:${a},sort:7},{accountId:"reader",policyId:${a},sort:4}]`,
    )
    expect(validate(schema, parse(pair))).toEqual([])
    expect(
      validate(schema, parse(`mutation{createAccessRules(items:[{policyId:${a},roleId:1}])}`)),
    ).not.toHaveLength(0)
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, pair)).errors).toBeTruthy()
    for (const bad of [
      `{policyId:${a}}`,
      `{roleId:1,accountId:"editor",policyId:${a}}`,
      `{roleId:4,policyId:${a}}`,
      `{accountId:"other",policyId:${a}}`,
      `{roleId:1,policyId:4}`,
      `{roleId:1,policyId:${a},sort:2147483648}`,
      `[{roleId:1,policyId:${a}},{accountId:"other",policyId:${a}}]`,
    ]) {
      expect((await admin(insert(bad))).errors).toBeTruthy()
    }
    expect(sql(`select count(*) from app_access_rules where policy_id=${a}`)).toBe('0')
    const result = await admin(pair)
    expect(result.errors).toBeFalsy()
    const [roleRule, userRule] = result.data.createAccessRules
    expect(roleRule).toMatchObject({
      role: { name: 'reader' },
      account: null,
      policy: { name: '转移甲' },
      sort: 7,
    })
    expect(userRule).toMatchObject({
      role: null,
      account: { id: 'reader' },
      policy: { name: '转移甲' },
      sort: 4,
    })
    const [r, u] = [roleRule.id, userRule.id]
    expect(owner(r, 'role')).toBe('1')
    expect(owner(u, 'account')).toBe('reader')
    expect(order(r)).toBe('7')
    const change = patch([u, r], `{policyId:${b}}`)
    expect(validate(schema, parse(change))).toEqual([])
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, change)).errors).toBeTruthy()
    const changed = await admin(change)
    expect(changed.errors).toBeFalsy()
    expect(changed.data.updateAccessRules).toEqual(
      [u, r].map((id) => ({ id, policy: { name: '转移乙' } })),
    )
    expect(rule(r)).toBe(b)
    expect(rule(u)).toBe(b)
    expect(order(u)).toBe('4')
    for (const bad of [
      '{}',
      '{accountId:null}',
      '{policyId:null}',
      '{roleId:4}',
      '{roleId:1}',
      '{policyId:4}',
    ]) {
      expect((await admin(patch([u], bad))).errors).toBeTruthy()
    }
    expect((await admin(patch([r, u], '{accountId:"editor",sort:9}'))).errors).toBeTruthy()
    expect(owner(r, 'role')).toBe('1')
    expect(owner(u, 'account')).toBe('reader')
    expect(order(u)).toBe('4')
    expect(
      (await admin(patch([r], '{accountId:"editor",roleId:null,sort:null}'))).errors,
    ).toBeFalsy()
    expect(owner(r, 'account')).toBe('editor')
    expect(owner(r, 'role')).toBe('')
    expect(order(r)).toBe('')
    expect(
      (
        await admin(
          `mutation{updateAccessRules(changes:[{id:"${r}",patch:{sort:42}},{id:"${u}",patch:{sort:6},expected:{accountId:"reader",policyId:${b},sort:3}}]){id}}`,
        )
      ).errors,
    ).toBeTruthy()
    expect(order(u)).toBe('4')
    expect(order(r)).toBe('')
    expect((await admin(patch([r, r], '{sort:2}'))).errors).toBeTruthy()
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.goto('/#/accessRules/' + r)
    await expect(form.getByLabel('账号', { exact: true })).toHaveValue('editor')
    await form.getByLabel('主体类型').selectOption('roleId')
    await form.getByLabel('角色', { exact: true }).selectOption('2')
    await form.getByLabel('排序值').fill('2147483647')
    await save()
    expect(owner(r, 'role')).toBe('2')
    expect(owner(r, 'account')).toBe('')
    expect(rule(r)).toBe(b)
    expect(order(r)).toBe('2147483647')
    const rows = p.locator('tbody tr').filter({ hasText: '转移乙' })
    await expect(rows).toHaveCount(2)
    for (const box of await rows.getByRole('checkbox').all()) await box.check()
    await button(p, '批量编辑').click()
    await form.getByLabel('访问策略', { exact: true }).selectOption(a)
    await form.getByLabel('修改排序值').check()
    await form.getByLabel(/排序值.*角色 2/).fill('')
    await form.getByLabel(/排序值.*账号 reader/).fill('-77')
    await save()
    expect(rule(r)).toBe(a)
    expect(rule(u)).toBe(a)
    expect(order(r)).toBe('')
    expect(order(u)).toBe('-77')
    await button(p, '新增').click()
    await form.getByLabel('账号', { exact: true }).selectOption('editor')
    await form.getByLabel('访问策略', { exact: true }).selectOption(b)
    await form.getByLabel('排序值').fill('17')
    await save()
    expect(
      sql(`select sort from app_account_policies where policy_id=${b} and account_id='editor'`),
    ).toBe('17')
  } finally {
    expect(
      (await admin(`mutation{policies(where:{id:{in:[${a},${b}]}},delete:true){id}}`)).errors,
    ).toBeFalsy()
  }
})

test('公开访问规则按本站的字段与分类授权读写，转移和撤销即时生效', async ({ page: p, request }) => {
  const admin = (q: Operation) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const guest = async (query: string) =>
    (await request.post('/graphql', { data: { query } })).json()
  const read = '{products(orderBy:{id:asc}){id name}}'
  const created = await admin('mutation{policies(insert:{name:"访客商品"}){id}}')
  expect(created.errors).toBeFalsy()
  const id = created.data.policies[0].id
  const input = `{roleId:null,accountId:null,policyId:${id}}`
  const add = `mutation{createAccessRules(items:${input}){id}}`
  const seed = await admin(
    'mutation{products(insert:{name:"公开库存",category:{connect:3},stock:5,price:8}){id}}',
  )
  expect(seed.errors).toBeFalsy()
  const product = seed.data.products[0].id
  const write = `mutation{products(id:${product},update:{stock:11}){id}}`
  try {
    const rights = await admin(`mutation{permissions(insert:[
      {policy:{connect:${id}},collection:"products",operation:"read",fieldName:"name",category:{connect:3}}
      {policy:{connect:${id}},collection:"products",operation:"update",fieldName:"stock",category:{connect:3}}
    ]){id}}`)
    expect(rights.errors).toBeFalsy()
    expect((await guest(read)).errors).toBeTruthy()
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.goto('/#/accessRules')
    await button(p, '新增').click()
    const form = p.getByRole('dialog')
    await form.getByLabel('主体类型').selectOption('public')
    await expect(form).toContainText('未登录访客')
    await form.getByLabel('访问策略', { exact: true }).selectOption(String(id))
    await form.getByLabel('排序值').fill('-2147483648')
    await button(p, '保存').click()
    await expect(form).toBeHidden()
    await expect(p.locator('tbody tr').filter({ hasText: '访客商品' })).toContainText('公开访问')
    const key = sql(`select id from app_public_policies where policy_id=${id} and sort=-2147483648`)
    expect(key).toMatch(/^[0-9a-f-]{36}$/)
    const verify = async () => {
      const res = await guest(read)
      expect(res.errors).toBeFalsy()
      expect(res.data.products.map((x: { name: string }) => x.name).join('\n')).toBe(
        sql("select name from app_products where category_id=3 and tenant_id='A' order by id"),
      )
    }
    await verify()
    for (const state of ['paused', 'active']) {
      expect(
        (await admin(`mutation{policies(id:${id},update:{state:"${state}"}){id}}`)).errors,
      ).toBeFalsy()
      if (state === 'paused') expect((await guest(read)).errors).toBeTruthy()
      else await verify()
    }
    expect((await admin(add)).errors).toBeTruthy()
    for (const q of [
      '{products{price}}',
      '{accessRules{id}}',
      '{accounts{id}}',
      `mutation{products(id:${product},update:{price:11}){id}}`,
      add,
    ])
      expect((await guest(q)).errors).toBeTruthy()
    expect((await guest(write)).errors).toBeFalsy()
    expect(sql(`select stock from app_products where id=${product}`)).toBe('11')
    expect(
      sql(
        `select count(*) from app_events where collection='products' and item_id=${product} and event='UPDATE' and actor is null and operation_id is not null`,
      ),
    ).toBe('1')
    await p.goto('/#/accessRules/' + key)
    await expect(form.getByLabel('主体类型')).toHaveValue('public')
    await form.getByLabel('主体类型').selectOption('roleId')
    await form.getByLabel('角色', { exact: true }).selectOption('1')
    await button(p, '保存').click()
    await expect(form).toBeHidden()
    expect((await guest(read)).errors).toBeTruthy()
    expect(sql(`select role_id from app_role_policies where id='${key}'`)).toBe('1')
    expect(
      (
        await admin(
          `mutation{updateAccessRules(changes:[{id:"${key}",patch:${input}}]){id policy{name}}}`,
        )
      ).errors,
    ).toBeFalsy()
    await verify()
    expect((await admin(`mutation{deleteAccessRules(ids:["${key}"])}`)).errors).toBeFalsy()
    expect((await guest(read)).errors).toBeTruthy()
    expect((await guest(write)).errors).toBeTruthy()
  } finally {
    expect(
      (
        await admin(
          `mutation{products(id:${product},delete:true){id} policies(id:${id},delete:true){id}}`,
        )
      ).errors,
    ).toBeFalsy()
  }
})

test('跨字段搜索按文本、编号和排序值匹配访问规则', async ({ page: p }) => {
  const admin = (q: Operation) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const name = 'MiXeD%_规则'
  const created = await admin(`mutation{policies(insert:{name:"${name}"}){id}}`)
  const id = created.data.policies[0].id
  try {
    const result = await admin(`mutation{createAccessRules(items:[
      {roleId:1,policyId:${id},sort:1987654321}
      {accountId:"reader",policyId:${id},sort:-1987654321}
    ]){id sort}}`)
    expect(result.errors).toBeFalsy()
    const uuid = sql(`select id from app_account_policies where policy_id=${id}`)
    expect(result.data.createAccessRules[1].id).toBe(uuid)
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.goto('/#/accessRules')
    const search = p.getByPlaceholder('搜索 访问规则')
    const rows = p.locator('tbody tr')
    const lookup = `query { accessRules(search:"mixed%_", where:{ownerKind:{eq:"account"}}){id} }`
    expect(validate(schema, parse(lookup))).toEqual([])
    expect((await admin(lookup)).data.accessRules).toEqual([{ id: uuid }])
    expect(validate(schema, parse('{accessRules(search:"mixed"){searchRank}}'))).not.toHaveLength(0)
    await search.fill('mixed%_')
    await expect(rows).toHaveCount(2)
    await expect(rows.filter({ hasText: name })).toHaveCount(2)
    await search.fill('01987654321')
    await expect(p.getByText('没有记录', { exact: true })).toBeVisible()
    await search.fill('1987654321')
    await expect(rows).toHaveCount(1)
    await expect(rows).not.toContainText('-1987654321')
    await search.fill(uuid)
    await expect(rows).toContainText('-1987654321')
    await search.fill('9223372036854775808')
    await expect(p.getByText('没有记录', { exact: true })).toBeVisible()
    await search.fill('-1987654321')
    await expect(rows).toHaveCount(1)
    await expect(rows).toContainText('-1987654321')
    await rows.getByText(name).first().click()
    await expect(p).toHaveURL(new RegExp('accessRules/' + uuid + '$'))
  } finally {
    expect(
      (await admin(`mutation{policies(where:{id:{eq:${id}}},delete:true){id}}`)).errors,
    ).toBeFalsy()
  }
})

test('按条件修改和撤销访问规则，核对数量及整批回滚', async ({ page: p }) => {
  const admin = (q: Operation) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const created = await admin('mutation{policies(insert:{name:"条件批次"}){id}}')
  const id = created.data.policies[0].id
  const physical = () =>
    ['role', 'account', 'public'].map((source) =>
      sql(`select sort from app_${source}_policies where policy_id=${id}`),
    )
  try {
    const made = await admin(
      `mutation{createAccessRules(items:[{roleId:1,policyId:${id},sort:1},{accountId:"reader",policyId:${id},sort:2},{roleId:null,accountId:null,policyId:${id},sort:3}]){id}}`,
    )
    expect(made.errors).toBeFalsy()
    const ids = made.data.createAccessRules.map((r: { id: string }) => r.id).sort()
    const edit = `mutation EditByQuery($where:AccessRulesWhere!,$patch:AccessRulePatch!,$n:Int!){updateAccessRules(where:$where,patch:$patch,expectedCount:$n){id sort policy{name}}}`
    const revoke = `mutation RevokeByQuery($where:AccessRulesWhere!,$n:Int!){deleteAccessRules(search:"条件批次",where:$where,expectedCount:$n)}`
    for (const q of [edit, revoke]) expect(validate(schema, parse(q))).toEqual([])
    const where = { policy: { name: { eq: '条件批次' } }, sort: { gte: 1 } }
    const change = {
      query: edit,
      variables: { where, patch: { sort: 42 }, n: 3 },
    }
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, change)).errors).toBeTruthy()
    const filter = `where:{policyId:{eq:${id}}}`
    for (const q of [
      { query: edit, variables: { ...change.variables, n: 2 } },
      `mutation{updateAccessRules(${filter}){id}}`,
      `mutation{updateAccessRules(${filter},patch:{}){id}}`,
      `mutation{updateAccessRules(changes:[{id:"${ids[0]}",patch:{sort:-1}}],${filter},patch:{sort:42}){id}}`,
      `mutation{updateAccessRules(${filter},patch:{sort:42}){id} deleteAccessRules(${filter},expectedCount:1)}`,
    ])
      expect((await admin(q)).errors).toBeTruthy()
    expect(physical()).toEqual(['1', '2', '3'])
    const page = `mutation{updateAccessRules(${filter},orderBy:{sort:descNullsLast},offset:1,limit:1,expectedCount:1,patch:{sort:11}){id sort}}`
    expect(validate(schema, parse(page))).toEqual([])
    const accountKey = sql(`select id from app_account_policies where policy_id=${id}`)
    expect((await admin(page)).data.updateAccessRules).toEqual([{ id: accountKey, sort: 11 }])
    expect(physical()).toEqual(['1', '11', '3'])
    const related = `mutation{updateAccessRules(search:"条件批次",${filter},orderBy:{account:{id:ascNullsFirst}},offset:2,limit:1,expectedCount:1,patch:{sort:12}){id sort}}`
    expect(validate(schema, parse(related))).toEqual([])
    expect((await admin(related)).data.updateAccessRules).toEqual([{ id: accountKey, sort: 12 }])
    expect(physical()).toEqual(['1', '12', '3'])
    const result = await admin(change)
    expect(result.errors).toBeFalsy()
    expect(result.data.updateAccessRules).toEqual(
      ids.map((id: string) => ({ id, sort: 42, policy: { name: '条件批次' } })),
    )
    expect(physical()).toEqual(['42', '42', '42'])
    const empty = await admin(
      `mutation{updateAccessRules(where:{policyId:{eq:${id}},sort:{eq:1}},patch:{sort:0}){id}}`,
    )
    expect(empty.data.updateAccessRules).toEqual([])
    const del = {
      query: revoke,
      variables: {
        where: { policyId: { eq: id }, ownerKind: { in: ['role', 'account'] } },
        n: 2,
      },
    }
    expect((await graphql(p, env.CMS_EDITOR_TOKEN!, del)).errors).toBeTruthy()
    expect((await admin(del)).data.deleteAccessRules).toBe(true)
    expect(physical()).toEqual(['', '', '42'])
    const restored = await admin(
      `mutation{createAccessRules(items:[{roleId:1,policyId:${id},sort:1},{accountId:"reader",policyId:${id},sort:2}]){id}}`,
    )
    expect(restored.errors).toBeFalsy()
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.goto('/#/accessRules')
    await p.getByPlaceholder('搜索 访问规则').fill('条件批次')
    await button(p, '编辑筛选结果').click()
    const dialog = p.getByRole('dialog')
    await expect(dialog).toContainText('将修改全部筛选结果 (3)')
    await dialog.getByLabel('修改排序值').check()
    await dialog.getByRole('spinbutton').fill('56')
    await button(p, '保存').click()
    await expect(dialog).toBeHidden()
    expect(physical()).toEqual(['56', '56', '56'])
    await button(p, '删除筛选结果').click()
    await expect(dialog).toContainText('确认永久删除全部筛选结果？ (3)')
    await button(p, '确认删除').click()
    await expect(dialog).toBeHidden()
    expect(physical()).toEqual(['', '', ''])
    expect(sql(`select count(*) from app_access_rules where policy_id=${id}`)).toBe('0')
  } finally {
    expect(
      (await admin(`mutation{policies(where:{id:{eq:${id}}},delete:true){id}}`)).errors,
    ).toBeFalsy()
  }
})

test('跨批筛选固定全部目标，末批冲突回滚且工作台可修改和撤销 201 条', async ({ page: p }) => {
  const admin = (q: Operation) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const name = '跨批规则校验'
  const predicate =
    "policy_id in (select id from app_policies where name like '跨批规则校验%' and tenant_id='A')"
  const count = (where: string) =>
    sql(`select count(*) from app_role_policies where ${predicate} and ${where}`)
  const keys: string[] = []
  try {
    for (const start of [0, 100, 200]) {
      const inputs = Array.from(
        { length: Math.min(100, 201 - start) },
        (_, i) => `{name:"${name}${start + i}"}`,
      )
      const created = await admin(`mutation{policies(insert:[${inputs.join(',')}]){id}}`)
      expect(created.errors).toBeFalsy()
      const items = created.data.policies.map((r: { id: string }, i: number) => ({
        roleId: 1,
        policyId: r.id,
        sort: start + i,
      }))
      const made = await admin({
        query: 'mutation($items:[AccessRuleInput!]!){createAccessRules(items:$items){id}}',
        variables: { items },
      })
      expect(made.errors).toBeFalsy()
      keys.push(...made.data.createAccessRules.map((r: { id: string }) => r.id))
    }
    const last = sql(`select policy_id from app_role_policies where id='${keys[200]}'`)
    const duplicate = await admin(
      `mutation{createAccessRules(items:{accountId:"reader",policyId:${last}}){id}}`,
    )
    expect(duplicate.errors).toBeFalsy()
    const select = `search:"${name}",where:{sort:{gte:0}},orderBy:{sort:asc},expectedCount:201`
    const failed = await admin(
      `mutation{updateAccessRules(${select},patch:{accountId:"reader"}){id}}`,
    )
    expect(failed.errors).toBeTruthy()
    expect(count('role_id=1')).toBe('201')
    expect(
      (
        await admin(
          `mutation{deleteAccessRules(ids:["${duplicate.data.createAccessRules[0].id}"])}`,
        )
      ).errors,
    ).toBeFalsy()
    const update = `mutation{updateAccessRules(${select},patch:{sort:-1}){id sort}}`
    expect(validate(schema, parse(update))).toEqual([])
    const changed = await admin(update)
    expect(changed.errors).toBeFalsy()
    expect(changed.data.updateAccessRules).toEqual(keys.map((id) => ({ id, sort: -1 })))
    expect(count('sort=-1')).toBe('201')
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.goto('/#/accessRules')
    await p.getByPlaceholder('搜索 访问规则').fill(name)
    await button(p, '编辑筛选结果').click()
    const dialog = p.getByRole('dialog')
    await expect(dialog).toContainText('将修改全部筛选结果 (201)')
    await dialog.getByLabel('修改排序值').check()
    await dialog.getByRole('spinbutton').fill('561')
    await button(p, '保存').click()
    await expect(dialog).toBeHidden()
    expect(count('sort=561')).toBe('201')
    await button(p, '删除筛选结果').click()
    await expect(dialog).toContainText('确认永久删除全部筛选结果？ (201)')
    await button(p, '确认删除').click()
    await expect(dialog).toBeHidden()
    expect(count('role_id=1')).toBe('0')
  } finally {
    sql(`delete from app_policies where name like '${name}%' and tenant_id='A'`)
  }
})

test('嵌套批量新增允许逐行省略字段并保留文章顺序', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const query = `mutation {
    authors(insert:{name:"分批写入作者",articles:[
      {title:"首篇"},{title:"次篇",body:"正文"},{title:"末篇"}
    ]}){id articles(orderBy:{id:asc}){id title body status}}
  }`
  expect(validate(schema, parse(query))).toEqual([])
  const result = await admin(query)
  expect(result.errors).toBeFalsy()
  const { id, articles } = result.data.authors[0]
  try {
    expect(
      articles.map(({ title, body, status }: Record<string, string | null>) => [
        title,
        body,
        status,
      ]),
    ).toEqual([
      ['首篇', null, 'draft'],
      ['次篇', '正文', 'draft'],
      ['末篇', null, 'draft'],
    ])
    expect(
      sql(`select title from app_articles where author_id=${id} and tenant_id='A' order by id`),
    ).toBe('首篇\n次篇\n末篇')
  } finally {
    expect(
      (await admin(`mutation{articles(where:{author:{id:{eq:${id}}}},delete:true){id}}`)).errors,
    ).toBeFalsy()
    expect((await admin(`mutation{authors(id:${id},delete:true){id}}`)).errors).toBeFalsy()
  }
})

test('嵌套表单创建作者、文章和译本，末层失败保留输入', async ({ page: p }) => {
  const operations: unknown[] = []
  let choices = 0
  p.on('request', (r) => {
    if (r.resourceType() !== 'fetch') return
    const { query, variables } = r.postDataJSON()
    if (query.startsWith('query Choices')) choices++
    if (query.startsWith('mutation Change')) operations.push(variables.data)
  })
  await login(p)
  await p.getByRole('link', { name: '作者', exact: true }).click()
  await button(p, '新增').click()
  await p.getByLabel('姓名').fill('嵌套作者')
  const add = button(p, '添加文章')
  await expect(add).toBeVisible()
  const before = choices
  let resume!: () => void
  const waiting = new Promise<void>((resolve) => {
    resume = resolve
  })
  await p.route('**/graphql', async (route) => {
    if (route.request().postDataJSON()?.query?.startsWith('query Choices')) await waiting
    await route.continue()
  })
  await add.click()
  try {
    await expect(button(p, '保存')).toBeDisabled()
  } finally {
    resume()
  }
  const first = p.getByRole('group', { name: '文章 1', exact: true })
  await first.getByLabel('文章标题').fill('嵌套第一篇')
  await expect(first.getByRole('combobox', { name: '作者' })).toHaveCount(0)
  await first.getByRole('combobox', { name: '分类' }).selectOption({ label: '旅行' })
  await add.click()
  await add.click()
  await button(p, '移除 文章 2').click()
  const second = p.getByRole('group', { name: '文章 2', exact: true })
  await second.getByLabel('文章标题').fill('嵌套第二篇')
  expect(choices - before).toBe(1)
  await second.getByRole('button', { name: '添加内容翻译' }).click()
  await second.getByLabel('译文语言').selectOption('en')
  await button(p, '保存').click()
  await expect(p.locator('.panel [role=alert]')).toContainText('文章 2 → 内容翻译 1 · 请填写必填项')
  await expect(p.locator('fieldset[aria-invalid=true] legend')).toHaveText('内容翻译 1')
  expect(operations).toHaveLength(0)
  await second.getByLabel('译文标题').fill('   ')
  await expect(p.locator('fieldset[aria-invalid=true]')).toHaveCount(0)
  await button(p, '保存').click()
  await expect(p.locator('.panel [role=alert]')).toContainText('文章 2 → 内容翻译 1')
  await expect(p.locator('fieldset[aria-invalid=true] legend')).toHaveText('内容翻译 1')
  await expect(first.getByLabel('文章标题')).toHaveValue('嵌套第一篇')
  expect(sql("select count(*) from app_authors where name='嵌套作者'")).toBe('0')
  expect(sql("select count(*) from app_articles where title in ('嵌套第一篇','嵌套第二篇')")).toBe(
    '0',
  )
  await second.getByLabel('译文标题').fill('Nested article')
  await button(p, '保存').click()
  await expect(p.getByLabel('姓名')).toHaveCount(0)
  expect(operations).toHaveLength(2)
  const id = sql("select id from app_authors where name='嵌套作者' and tenant_id='A'")
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  try {
    expect(operations[1]).toEqual({
      name: '嵌套作者',
      articles: [
        { title: '嵌套第一篇', category: { connect: '2' } },
        {
          title: '嵌套第二篇',
          translations: [{ locale: 'en', title: 'Nested article' }],
        },
      ],
    })
    expect(
      sql(
        `select a.title,coalesce(a.category_id,0),coalesce(t.title,'-') from app_articles a left join app_translations t on t.article_id=a.id and t.tenant_id=a.tenant_id where a.author_id=${id} and a.tenant_id='A' order by a.id`,
      ),
    ).toBe('嵌套第一篇|2|-\n嵌套第二篇|0|Nested article')
    const query = `mutation Revise($id:ID!,$links:AuthorsRelatedUpdates!){
      authors(id:$id,update:{bio:"关联修订"},related:$links){
        bio articles(orderBy:{id:asc}){title body translations{title}}
      }
    }`
    const doc = parse(query)
    expect(validate(schema, doc)).toEqual([])
    const revise = (locale: string) => {
      const variables = {
        id,
        links: {
          articles: {
            where: {
              or: [{ title: { eq: '嵌套第一篇' } }, { title: { eq: '嵌套第二篇' } }],
            },
            update: { body: '联合修订' },
            related: {
              translations: {
                where: {
                  and: [{ locale: { eq: locale } }, { not: { title: { eq: '保留' } } }],
                },
                update: { title: 'Revised article' },
              },
            },
          },
        },
      }
      expect(
        getVariableValues(
          schema,
          (doc.definitions[0] as OperationDefinitionNode).variableDefinitions!,
          variables,
        ).errors,
      ).toBeUndefined()
      return graphql(p, env.CMS_EDITOR_TOKEN!, { query, variables })
    }
    const state = () =>
      sql(
        `select coalesce(u.bio,'-'),coalesce(a.body,'-'),coalesce(t.title,'-') from app_authors u join app_articles a on a.author_id=u.id left join app_translations t on t.article_id=a.id where u.id=${id} order by a.id`,
      )
    const original = state()
    expect((await revise('de')).errors[0].message).toContain('related update requires')
    expect(state()).toBe(original)
    const saved = await revise('en')
    expect(saved.errors).toBeUndefined()
    expect(saved.data.authors).toEqual([
      {
        bio: '关联修订',
        articles: [
          { title: '嵌套第一篇', body: '联合修订', translations: [] },
          {
            title: '嵌套第二篇',
            body: '联合修订',
            translations: [{ title: 'Revised article' }],
          },
        ],
      },
    ])
    expect(state()).toBe('关联修订|联合修订|-\n关联修订|联合修订|Revised article')
    await p.goto('/#/authors/' + id)
    await p.getByRole('button', { name: /联合编辑.*文章.*作者/ }).click()
    const articles = p.locator('[data-edit="articles"]')
    await articles.getByText(/嵌套第一篇/).click()
    await articles.getByText(/嵌套第二篇/).click()
    await articles.getByLabel('正文', { exact: true }).fill('表单正文')
    await articles.getByLabel('发布日期').fill('2028-02-29')
    await articles.getByRole('button', { name: /单独填写.*嵌套第二篇/ }).click()
    const override = articles.getByRole('group', { name: /嵌套第二篇/ })
    await override.getByLabel('正文', { exact: true }).fill('单独正文')
    await override.getByLabel('发布日期').fill('2028-03-01')
    const dates = () =>
      sql(`select coalesce(date,'-') from app_articles where author_id=${id} order by id`)
    await articles.getByRole('button', { name: /联合编辑.*内容翻译/ }).click()
    const translations = articles.locator('[data-edit="translations"]')
    await translations.getByText(/Revised article/).click()
    await translations.getByLabel('译文标题').fill('Form title')
    await p.getByLabel('介绍', { exact: true }).fill('表单介绍')
    const secondID = sql(`select id from app_articles where author_id=${id} and title='嵌套第二篇'`)
    const overwrite = (body: string) =>
      admin(`mutation{articles(id:${secondID},update:{body:"${body}"}){id}}`)
    const history = () =>
      sql(
        `select (select count(*) from app_activity where article_id in (select id from app_articles where author_id=${id}) and event='UPDATE'),(select count(*) from app_translation_history where translation_id in (select id from app_translations where article_id=${secondID}) and event='UPDATE')`,
      )
    expect(history()).toBe('2|1')
    expect((await overwrite('并发正文')).errors).toBeUndefined()
    const submitted = p.waitForRequest(
      (r) =>
        r.url().endsWith('/graphql') && r.postDataJSON()?.query?.startsWith('mutation Change('),
    )
    await button(p, '保存').click()
    const body = (await submitted).postDataJSON()
    const updateDoc = parse(body.query)
    expect(validate(schema, updateDoc)).toEqual([])
    expect(
      getVariableValues(
        schema,
        (updateDoc.definitions[0] as OperationDefinitionNode).variableDefinitions!,
        body.variables,
      ).errors,
    ).toBeUndefined()
    expect(body.variables.related.articles.changes).toMatchObject([
      { patch: { body: '表单正文' }, expected: { body: { eq: '联合修订' } } },
      {
        id: secondID,
        patch: { body: '单独正文' },
        expected: { body: { eq: '联合修订' } },
      },
    ])
    await expect(p.locator('.panel [role=alert]')).toContainText(`文章 #${secondID} · 记录已变更`)
    await expect(override.getByLabel('正文', { exact: true })).toHaveValue('单独正文')
    await expect(translations.getByLabel('译文标题')).toHaveValue('Form title')
    expect(state()).toBe('关联修订|联合修订|-\n关联修订|并发正文|Revised article')
    expect(history()).toBe('3|1')
    expect(dates()).toBe('-\n-')
    const compare = p.getByRole('region', { name: '对比关联记录' })
    const latest = compare.getByRole('button', { name: /查看最新值/ })
    const accept = compare.getByRole('button', { name: /以最新值为基准/ })
    await latest.click()
    await expect(compare.locator('dd')).toHaveText(['联合修订', '并发正文', '单独正文'])
    const hidden = await admin(
      'mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"access",fieldName:"body"}){id}}',
    )
    const hiddenID = hidden.data.restrictions[0].id
    try {
      await latest.click()
      await expect(compare.getByRole('alert')).toBeVisible()
      await expect(compare.locator('dd')).toHaveCount(0)
      await expect(accept).toHaveCount(0)
      await expect(override.getByLabel('正文', { exact: true })).toHaveValue('单独正文')
    } finally {
      await admin(`mutation{restrictions(id:${hiddenID},delete:true){id}}`)
    }
    await latest.click()
    await expect(compare.locator('dd')).toHaveText(['联合修订', '并发正文', '单独正文'])
    expect((await overwrite('再次修改')).errors).toBeUndefined()
    await accept.click()
    await expect(compare).toHaveCount(0)
    await button(p, '保存').click()
    await latest.click()
    await expect(compare.locator('dd')).toHaveText(['并发正文', '再次修改', '单独正文'])
    expect(state()).toBe('关联修订|联合修订|-\n关联修订|再次修改|Revised article')
    expect(history()).toBe('4|1')
    await accept.click()
    await expect(translations.getByLabel('译文标题')).toHaveValue('Form title')
    await button(p, '保存').click()
    await expect(p.getByLabel('姓名')).toHaveCount(0)
    expect(state()).toBe('表单介绍|表单正文|-\n表单介绍|单独正文|Form title')
    expect(history()).toBe('6|2')
    expect(dates()).toBe('2028-02-29\n2028-03-01')
    // Keep the latest article body without writing the article itself.
    await p.goto('/#/authors/' + id)
    await p.getByRole('button', { name: /联合编辑.*文章.*作者/ }).click()
    await articles.getByText(/嵌套第二篇/).click()
    await articles.getByLabel('正文', { exact: true }).fill('放弃的正文')
    await articles.getByRole('button', { name: /联合编辑.*内容翻译/ }).click()
    await translations.getByText(/Form title/).click()
    await translations.getByLabel('译文标题').fill('Translated only')
    await p.getByLabel('介绍', { exact: true }).fill('仅改译文')
    expect((await overwrite('远端正文')).errors).toBeUndefined()
    await button(p, '保存').click()
    await latest.click()
    await compare.getByRole('checkbox', { name: '采用最新值' }).click()
    await compare.getByRole('button', { name: /应用所选值/ }).click()
    await expect(articles.getByText(/已采用最新值.*远端正文/)).toBeVisible()
    const guarded = p.waitForRequest(
      (r) => r.resourceType() === 'fetch' && !!r.postDataJSON()?.variables?.related?.articles,
    )
    await button(p, '保存').click()
    const { changes: guards } = (await guarded).postDataJSON().variables.related.articles
    expect(guards).toEqual([{ id: secondID, patch: {}, expected: { authorId: { eq: id } } }])
    await expect(p.getByLabel('姓名')).toHaveCount(0)
    expect(history()).toBe('7|3')
    expect(state()).toBe('仅改译文|表单正文|-\n仅改译文|远端正文|Translated only')
    const deny = await admin(
      'mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"update",fieldName:"body"}){id}}',
    )
    const rule = deny.data.restrictions[0].id
    try {
      await p.reload()
      await p.getByRole('link', { name: '作者', exact: true }).waitFor()
      await p.goto('/#/authors/' + id)
      await p.getByRole('button', { name: /联合编辑.*文章.*作者/ }).click()
      await articles.getByText(/嵌套第一篇/).click()
      await expect(articles.getByLabel('文章标题')).toBeVisible()
      await expect(articles.getByLabel('正文', { exact: true })).toHaveCount(0)
      expect((await revise('en')).errors).toBeTruthy()
      expect(history()).toBe('7|3')
      expect(state()).toBe('仅改译文|表单正文|-\n仅改译文|远端正文|Translated only')
    } finally {
      await admin(`mutation{restrictions(id:${rule},delete:true){id}}`)
    }
  } finally {
    await admin(`mutation{articles(where:{author:{id:{eq:${id}}}},delete:true){id}}`)
    await admin(`mutation{authors(id:${id},delete:true){id}}`)
  }
})

test('嵌套表单按新增权限隐藏字段和反向入口，取消清空草稿', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const ids: string[] = []
  const restrict = async (field: string) => {
    const result = await admin(
      `mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"create",fieldName:"${field}"}){id}}`,
    )
    expect(result.errors).toBeFalsy()
    ids.push(result.data.restrictions[0].id)
  }
  try {
    await restrict('body')
    await login(p)
    await p.getByRole('link', { name: '作者', exact: true }).click()
    await button(p, '新增').click()
    await button(p, '添加文章').click()
    await expect(p.getByLabel('文章标题')).toBeVisible()
    await expect(p.getByLabel('正文')).toHaveCount(0)
    await p.getByLabel('文章标题').fill('未提交的子项')
    await button(p, '取消').click()
    await button(p, 'English').click()
    await button(p, 'Create').click()
    await expect(button(p, 'Add Articles')).toBeVisible()
    await expect(p.getByRole('group', { name: 'Articles 1' })).toHaveCount(0)
    await p.setViewportSize({ width: 390, height: 844 })
    await button(p, 'Add Articles').click()
    await expect(p.getByRole('group', { name: 'Articles 1' })).toBeVisible()
    expect(
      await p.locator('.panel .body').evaluate((el) => el.scrollWidth <= el.clientWidth),
    ).toBeTruthy()
    await restrict('authorId')
    await p.reload()
    await expect(p.getByRole('dialog')).toBeVisible()
    await expect(button(p, 'Add Articles')).toHaveCount(0)
    const denied = await graphql(
      p,
      env.CMS_EDITOR_TOKEN!,
      'mutation{authors(insert:{name:"未授权的父项",articles:[{title:"受限的子项"}]}){id}}',
    )
    expect(denied.errors?.length).toBeGreaterThan(0)
    expect(sql("select count(*) from app_authors where name='未授权的父项'")).toBe('0')
  } finally {
    if (ids.length)
      expect(
        (await admin(`mutation{restrictions(where:{id:{in:[${ids.join(',')}]}},delete:true){id}}`))
          .errors,
      ).toBeFalsy()
  }
})

test('调整归属跨页移入与移出，原归属变化时整批拒绝', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const prefix = '归属批次'
  const author = (await admin('mutation{authors(insert:{name:"移入目标作者"}){id}}')).data
    .authors[0].id
  const rows = Array.from(
    { length: 54 },
    (_, i) =>
      `{title:"${prefix}${i}"${i === 0 ? ',author:{connect:' + author + '}' : i === 53 ? ',author:{connect:1}' : ''}}`,
  )
  const added = await admin(`mutation{articles(insert:[${rows.join(',')}]){id}}`)
  expect(added.errors).toBeFalsy()
  const ids = added.data.articles.map((r: { id: string }) => r.id)
  const read = () =>
    sql(
      `select title,coalesce(author_id,0) from app_articles where tenant_id='A' and title in ('归属批次0','归属批次1','归属批次53') order by id`,
    )
  try {
    await login(p)
    const pick = async () => {
      await p.goto('/#/authors/' + author)
      await p.getByRole('button', { name: /查看引用.*文章.*作者/ }).click()
      await button(p, '调整归属 · 文章 / 作者').click()
      const filtered = p.waitForResponse(
        (r) =>
          r.url().endsWith('/graphql') &&
          r.request().postDataJSON()?.variables?.where?.title?.contains === prefix,
      )
      await p.getByPlaceholder('搜索 移入').fill(prefix)
      await filtered
      await p.getByRole('checkbox', { name: /归属批次1 未关联/ }).check()
      await button(p, '加载更多').click()
      await p.getByRole('checkbox', { name: /归属批次53 作者 #/ }).check()
      await p.getByRole('checkbox', { name: '归属批次0', exact: true }).check()
    }
    await pick()
    const last = sql("select id from app_articles where title='归属批次53' and tenant_id='A'")
    expect(
      (await admin(`mutation{articles(id:${last},update:{author:{connect:2}}){id}}`)).errors,
    ).toBeFalsy()
    await button(p, '保存').click()
    await expect(p.getByRole('alert')).toContainText('记录已变更或不可用')
    expect(read()).toBe(`归属批次0|${author}\n归属批次1|0\n归属批次53|2`)
    await button(p, '取消').click()
    await pick()
    await button(p, '保存').click()
    await expect(p.getByRole('dialog')).toHaveCount(0)
    expect(read()).toBe(`归属批次0|0\n归属批次1|${author}\n归属批次53|${author}`)
    const revoke = await admin(
      'mutation{restrictions(insert:{role:"editor",collection:"articles",operation:"update",fieldName:"authorId"}){id}}',
    )
    expect(revoke.errors).toBeFalsy()
    try {
      await p.goto('/#/authors/' + author)
      await p.reload()
      await p.getByRole('button', { name: /查看引用.*文章.*作者/ }).click()
      await expect(p.getByRole('link', { name: '归属批次53', exact: true })).toBeVisible()
      await expect(button(p, '调整归属 · 文章 / 作者')).toHaveCount(0)
      const denied = await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        `mutation{articles(changes:[{id:${last},patch:{author:null},expected:{authorId:{eq:${author}}}}]){id}}`,
      )
      expect(denied.errors?.[0].message).toBe('access denied')
      expect(read()).toBe(`归属批次0|0\n归属批次1|${author}\n归属批次53|${author}`)
    } finally {
      expect(
        (
          await admin(
            `mutation{restrictions(id:${revoke.data.restrictions[0].id},delete:true){id}}`,
          )
        ).errors,
      ).toBeFalsy()
    }
  } finally {
    expect(
      (await admin(`mutation{articles(where:{id:{in:[${ids.join(',')}]}},delete:true){id}}`))
        .errors,
    ).toBeFalsy()
    expect((await admin(`mutation{authors(id:${author},delete:true){id}}`)).errors).toBeFalsy()
  }
})

test('同一子表的双外键按推荐方向创建和回读', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  await login(p)
  await p.getByRole('link', { name: '作者', exact: true }).click()
  await button(p, '新增').click()
  await p.getByLabel('姓名').fill('双向推荐作者')
  const send = '推荐关系 / 推荐人'
  const receive = '推荐关系 / 被推荐人'
  await button(p, '添加' + send).click()
  await button(p, '添加' + receive).click()
  for (const [direction, other, who, reason] of [
    [send, '被推荐人', '林安', '向外推荐'],
    [receive, '推荐人', '周禾', '收到推荐'],
  ]) {
    const row = p.getByRole('group', { name: direction + ' 1', exact: true })
    await expect(row.getByRole('combobox')).toHaveCount(1)
    await row.getByRole('combobox', { name: other, exact: true }).selectOption({ label: who })
    await row.getByLabel('推荐理由').fill(reason)
  }
  await button(p, '保存').click()
  await expect(p.getByRole('dialog')).toHaveCount(0)
  const id = sql("select id from app_authors where name='双向推荐作者' and tenant_id='A'")
  const read = () =>
    sql(
      `select note,sender_id,recipient_id from app_recommendations where tenant_id='A' and (sender_id=${id} or recipient_id=${id}) order by sender_id`,
    )
  try {
    expect(read()).toBe(`收到推荐|2|${id}\n向外推荐|${id}|1`)
    await p.goto('/#/authors/' + id)
    for (const [direction, reason] of [
      [send, '向外推荐'],
      [receive, '收到推荐'],
    ]) {
      const open = button(p, '查看引用 · ' + direction)
      await open.click()
      await expect(open.locator('..').getByRole('link')).toHaveText(reason)
    }
    await button(p, '调整归属 · ' + send).click()
    await expect(p.getByText('移入', { exact: true })).toBeVisible()
    await expect(p.getByText('移出', { exact: true })).toHaveCount(0)
    const denied = await admin(
      'mutation{authors(insert:{name:"跨租户推荐",recommendationsBySender:[{recipient:{connect:4},note:"不可见作者"}]}){id}}',
    )
    expect(denied.errors?.[0].message).toBe('relation target unavailable')
    expect(denied.errors[0].extensions.inputPath).toEqual([
      'insert',
      0,
      'recommendationsBySender',
      0,
    ])
    expect(sql("select count(*) from app_authors where name='跨租户推荐'")).toBe('0')
  } finally {
    expect(
      (
        await admin(
          `mutation{recommendations(where:{or:[{senderId:{eq:${id}}},{recipientId:{eq:${id}}}]},delete:true){id}}`,
        )
      ).errors,
    ).toBeFalsy()
    expect((await admin(`mutation{authors(id:${id},delete:true){id}}`)).errors).toBeFalsy()
  }
})

test('分类联合编辑商品的数字、布尔和空值，保留未改规格', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const created = await admin(`mutation{categories(insert:{name:"联合分类",products:[
 {name:"单项甲",price:8,stock:3,specs:{material:"纸",weightGrams:10,recyclable:true}},
 {name:"单项乙",price:9,stock:4,specs:{material:"铜",recyclable:false}}
 ]}){id}}`)
  expect(created.errors).toBeUndefined()
  const id = created.data.categories[0].id
  try {
    const a = sql("select id from app_products where name='单项甲'")
    const b = sql("select id from app_products where name='单项乙'")
    const specs = (key: string) => JSON.parse(sql('select specs from app_products where id=' + key))
    const prices = () =>
      sql(`select price,stock from app_products where category_id=${id} order by price`)
    await login(p)
    await p.goto('/#/categories/' + id)
    await p.getByLabel('分类名称').fill('更新分类')
    await p.getByRole('button', { name: /联合编辑.*商品.*分类/ }).click()
    const products = p.locator('[data-edit="products"]')
    await products.getByText(/单项甲/).click()
    await products.getByText(/单项乙/).click()
    await products.getByLabel('价格', { exact: true }).fill('1')
    await products.getByLabel('价格', { exact: true }).clear()
    await products.getByLabel('库存', { exact: true }).fill('0')
    await products.getByRole('button', { name: '清空 · 材质' }).click()
    await products.getByRole('button', { name: '不修改 · 材质' }).click()
    await products.getByLabel('重量（克）').fill('0')
    await products.getByLabel('可回收').selectOption('false')
    await products.getByRole('button', { name: /单独填写.*单项乙/ }).click()
    const own = products.getByRole('group', { name: /单项乙/ })
    await own.getByLabel('库存', { exact: true }).fill('7')
    await own.getByLabel('可回收').selectOption('true')
    await own.getByLabel('可回收').selectOption({ label: '使用共用值' })
    await own.getByLabel('可回收').selectOption({ label: '清空' })
    expect(
      (
        await admin(
          `mutation{products(id:${a},update:{mergeSpecs:{recyclable:false,weightGrams:22}}){id}}`,
        )
      ).errors,
    ).toBeUndefined()
    const sent = p.waitForRequest(
      (r) => r.resourceType() === 'fetch' && !!r.postDataJSON()?.variables?.related?.products,
    )
    await button(p, '保存').click()
    const { changes } = (await sent).postDataJSON().variables.related.products
    expect(changes.map((c: { patch: unknown }) => c.patch)).toEqual([
      { stock: 0, mergeSpecs: { weightGrams: 0, recyclable: false } },
      { stock: 7, mergeSpecs: { weightGrams: 0, recyclable: null } },
    ])
    expect(changes[1].expected.specs).toEqual({
      weightGrams: { isNull: true },
      recyclable: { eq: false },
    })
    const compare = p.getByRole('region', { name: '对比关联记录' })
    await compare.getByRole('button', { name: /查看最新值/ }).click()
    await expect(compare.locator('dl').filter({ hasText: '可回收' }).locator('dd')).toHaveText([
      '是',
      '否',
      '否',
    ])
    await expect(compare.locator('dl').filter({ hasText: '重量' }).locator('dd')).toHaveText([
      '10',
      '22',
      '0',
    ])
    expect(prices()).toBe('8|3\n9|4')
    expect(sql('select name from app_categories where id=' + id)).toBe('联合分类')
    const useWeight = compare.locator('dl').filter({ hasText: '重量' }).getByRole('checkbox')
    await useWeight.click()
    await compare.getByRole('button', { name: /应用所选值/ }).click()
    await expect(products.getByText(/已采用最新值.*22/)).toBeVisible()
    expect(
      (await admin(`mutation{products(id:${a},update:{mergeSpecs:{weightGrams:23}}){id}}`)).errors,
    ).toBeUndefined()
    const submitted = () =>
      p.waitForRequest(
        (r) => r.resourceType() === 'fetch' && !!r.postDataJSON()?.variables?.related?.products,
      )
    const retry = submitted()
    await button(p, '保存').click()
    const [first] = (await retry).postDataJSON().variables.related.products.changes
    expect(first.patch).toEqual({
      stock: 0,
      mergeSpecs: { recyclable: false },
    })
    expect(first.expected.specs).toEqual({ recyclable: { eq: false } })
    await expect(products).toHaveCount(0)
    expect(prices()).toBe('8|0\n9|7')
    expect(specs(a)).toEqual({
      material: '纸',
      weight_grams: 23,
      recyclable: false,
    })
    expect(specs(b)).toEqual({
      material: '铜',
      weight_grams: 0,
      recyclable: null,
    })
    expect(sql('select name from app_categories where id=' + id)).toBe('更新分类')

    // Dropping a leaf must not shift the conflict location for the next item.
    await p.goto('/#/categories/' + id)
    await p.getByLabel('分类名称').fill('保留最新')
    await p.getByRole('button', { name: /联合编辑.*商品.*分类/ }).click()
    await products.getByText(/单项甲/).click()
    await products.getByText(/单项乙/).click()
    await products.getByLabel('库存', { exact: true }).fill('10')
    const remote = (key: string, n: number) =>
      admin(`mutation{products(id:${key},update:{stock:${n}}){id}}`)
    expect((await remote(a, 11)).errors).toBeUndefined()
    expect((await remote(b, 13)).errors).toBeUndefined()
    const latest = compare.getByRole('button', { name: /查看最新值/ })
    const keep = compare.getByRole('checkbox', { name: '采用最新值' })
    const apply = compare.getByRole('button', { name: /应用所选值/ })
    await button(p, '保存').click()
    const reads: unknown[] = []
    p.on('request', (r) => {
      if (r.resourceType() !== 'fetch') return
      const { query, variables } = r.postDataJSON()
      if (/^query \w+Window\(/.test(query) && query.includes('rows:products('))
        reads.push(variables.where.or)
    })
    await latest.click()
    await expect(compare.locator('dd')).toHaveText(['0', '11', '10', '7', '13', '10'])
    expect(reads).toEqual([[a, b].map((key) => ({ id: { eq: key }, categoryId: { eq: id } }))])
    const firstStock = compare
      .locator('dl')
      .filter({ hasText: `#${a} · 库存` })
      .getByRole('checkbox')
    await expect(latest).toContainText('商品 2 条')
    const moveProduct = (category: string) =>
      admin(`mutation{products(id:${b},update:{category:{connect:${category}}}){id}}`)
    expect((await moveProduct('2')).errors).toBeUndefined()
    try {
      await latest.click()
      await expect(compare.getByRole('alert')).toContainText('原关联已不可用')
      await expect(compare.locator('dd')).toHaveCount(0)
      await expect(apply).toHaveCount(0)
      await expect(products.getByLabel('库存', { exact: true })).toHaveValue('10')
    } finally {
      expect((await moveProduct(id)).errors).toBeUndefined()
    }
    await latest.click()
    await firstStock.click()
    await latest.click()
    await expect(firstStock).not.toBeChecked()
    await firstStock.click()
    await apply.click()
    expect((await remote(b, 12)).errors).toBeUndefined()
    const filtered = submitted()
    await button(p, '保存').click()
    const remaining = (await filtered).postDataJSON().variables.related.products.changes
    expect(remaining).toHaveLength(1)
    expect(remaining[0]).toMatchObject({
      id: b,
      patch: { stock: 10 },
      expected: { stock: { eq: 13 } },
    })
    await expect(latest).toContainText('#' + b)
    await latest.click()
    await expect(compare.locator('dd')).toHaveText(['13', '12', '10'])
    await keep.click()
    await apply.click()
    const parent = p.waitForRequest(
      (r) =>
        r.resourceType() === 'fetch' && r.postDataJSON()?.query?.startsWith('mutation Change('),
    )
    await button(p, '保存').click()
    expect((await parent).postDataJSON().variables.related).toBeUndefined()
    await expect(products).toHaveCount(0)
    expect(prices()).toBe('8|11\n9|12')
    expect(sql('select name from app_categories where id=' + id)).toBe('保留最新')
  } finally {
    await admin(
      `mutation{products(where:{category:{id:{eq:${id}}}},delete:true){id} categories(id:${id},delete:true){id}}`,
    )
  }
})
test('扩展管理同步整包和子项，禁用流程操作后撤销送审', async ({ page: p }) => {
  const admin = (query: string) => graphql(p, env.CMS_ADMIN_TOKEN!, query)
  const editor = (query: string) => graphql(p, env.CMS_EDITOR_TOKEN!, query)
  const query = '{extensions{id name kind enabled bundle partialFlag}}'
  expect((await editor(query)).errors?.[0].message).toBe('access denied')
  const list = (await admin(query)).data.extensions
  expect(list).toHaveLength(4)
  const key = (name: string) => list.find((r: { name: string }) => r.name === name).id
  const toggle = (name: string, enabled: boolean) =>
    `updateExtension(id:"${key(name)}",enabled:${enabled})`
  const state = () =>
    sql("SELECT name,enabled FROM app_extensions WHERE tenant_id='A' ORDER BY name")
  const original = 'notify|1\nrequireBody|1\nrequireDate|1\nreviewChecks|1'
  expect(state()).toBe(original)
  expect((await editor(`mutation{${toggle('notify', false)}}`)).errors?.[0].message).toBe(
    'access denied',
  )
  const remove = `deleteExtension(id:"${key('notify')}")`
  expect((await admin(`mutation{${toggle('reviewChecks', false)} ${remove}}`)).errors).toHaveLength(
    1,
  )
  expect(state()).toBe(original)
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '扩展管理', exact: true }).click()
  const control = (name: string) => p.getByRole('switch', { name, exact: true })
  const click = async (name: string, on: boolean) => {
    await control(name).click()
    await expect(control(name)).toHaveAttribute('aria-checked', String(on))
    await expect(control(name)).toBeEnabled()
  }
  try {
    await click('reviewChecks', false)
    expect(state()).toBe('notify|1\nrequireBody|0\nrequireDate|0\nreviewChecks|0')
    await click('requireBody', true)
    expect(state()).toBe('notify|1\nrequireBody|1\nrequireDate|0\nreviewChecks|1')
    await click('requireBody', false)
    expect(state()).toBe('notify|1\nrequireBody|0\nrequireDate|0\nreviewChecks|0')
    await click('reviewChecks', true)
    expect(state()).toBe(original)
    await click('notify', false)
    const id = (await editor('mutation{articles(insert:{title:"扩展停用回滚"}){id}}')).data
      .articles[0].id
    const submit = () => editor(`mutation{submitReview(id:${id})}`)
    expect((await submit()).errors).toHaveLength(1)
    expect(sql('SELECT status FROM app_articles WHERE id=' + id)).toBe('draft')
    for (const table of ['runs', 'notifications'])
      expect(sql('SELECT count(*) FROM app_'  + table + (table === 'runs' ? " WHERE collection='articles' AND item_id=" : ' WHERE article_id=') + id)).toBe('0')
    await click('notify', true)
    expect((await submit()).data.submitReview).toBe(true)
    expect(sql('SELECT count(*) FROM app_runs WHERE item_id=' + id)).toBe('1')
    expect(
      Number(sql('SELECT count(*) FROM app_notifications WHERE article_id=' + id)),
    ).toBeGreaterThan(0)
    await button(p, 'English').click()
    await expect(p.getByRole('heading', { name: 'Bundles' })).toBeVisible()
  } finally {
    await admin(
      `mutation{checks:${toggle('reviewChecks', true)} notifications:${toggle('notify', true)}}`,
    )
    expect(state()).toBe(original)
  }
})
test('扩展管理拒绝拆分锁定包，只移除本租户缺失包及其子项', async ({ page: p }) => {
  const parent = '68be2eb5-926f-42c2-8ab2-27add8154041'
  const missing = '68be2eb5-926f-42c2-8ab2-27add8154042'
  const other = '68be2eb5-926f-42c2-8ab2-27add8154043'
  const entry = '68be2eb5-926f-42c2-8ab2-27add8154044'
  const stale = '68be2eb5-926f-42c2-8ab2-27add8154045'
  const ids = [parent, missing, other, entry, stale].map((id) => "'" + id + "'").join(',')
  const state = () =>
    sql(`SELECT name,enabled FROM app_extensions WHERE id IN (${ids}) ORDER BY name`)
  const mutate = (args: string, token = env.CMS_ADMIN_TOKEN!) =>
    graphql(p, token, `mutation{${args}}`)
  sql(`INSERT INTO app_extensions(id,tenant_id,name,kind,bundle,source,release_tag,enabled,partial_flag) VALUES
 ('${parent}','A','fixed','bundle',NULL,'local','1.0.0',1,0),
 ('${entry}','A','fixedEntry','operation','${parent}','local','1.0.0',1,0),
 ('${missing}','A','absent',NULL,NULL,'local','1.0.0',0,0),
 ('${stale}','A','absentEntry','operation','${missing}','local','1.0.0',0,0),
 ('${other}','B','foreignPackage',NULL,NULL,'local','1.0.0',1,0)`)
  try {
    const before = 'absent|0\nabsentEntry|0\nfixed|1\nfixedEntry|1\nforeignPackage|1'
    for (const args of [
      `updateExtension(id:"${entry}",enabled:false)`,
      `deleteExtension(id:"${parent}")`,
      `deleteExtension(id:"${other}")`,
      `updateExtension(id:"${missing}",enabled:true)`,
    ]) {
      expect((await mutate(args)).errors).toHaveLength(1)
    }
    expect(
      (await mutate(`deleteExtension(id:"${missing}")`, env.CMS_EDITOR_TOKEN!)).errors[0].message,
    ).toBe('access denied')
    expect(state()).toBe(before)
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '扩展管理', exact: true }).click()
    await expect(p.getByRole('switch', { name: 'fixedEntry', exact: true })).toBeDisabled()
    await expect(p.getByText('foreignPackage')).toHaveCount(0)
    await expect(p.getByText('absentEntry')).toHaveCount(0)
    await button(p, '移除配置').click()
    await button(p, '取消').click()
    expect(state()).toBe(before)
    await button(p, '移除配置').click()
    await button(p, '确认移除').click()
    await expect(p.getByText('absent', { exact: true })).toHaveCount(0)
    expect(state()).toBe('fixed|1\nfixedEntry|1\nforeignPackage|1')
  } finally {
    sql(`DELETE FROM app_extensions WHERE id IN (${ids})`)
  }
})
test('扩展市场查询省略零偏移，翻页保留已提交筛选，重查后复位', async ({ page: p }) => {
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '扩展管理', exact: true }).click()
  await button(p, '扩展市场').click()
  const sent: Record<string, unknown>[] = []
  await p.route('**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON()
    if (!query?.includes('query Registry(')) return route.continue()
    sent.push(variables)
    const data = Array.from({ length: variables.offset ? 1 : 12 }, (_, i) => ({
      id: String(i),
      name: 'panel-' + (i + 1 + (variables.offset ?? 0)),
      type: 'panel',
      description: null,
      verified: false,
      sandbox: true,
      publisher: { username: 'team', verified: true },
      totalDownloads: 12,
      license: null,
      hostVersion: '11',
      lastUpdated: null,
    }))
    await route.fulfill({
      json: { data: { registryExtensions: { data, meta: { filterCount: 13 } } } },
    })
  })
  await p.getByPlaceholder('搜索扩展').fill('a&b')
  await p.getByPlaceholder('发布者', { exact: true }).fill('team')
  await p.getByLabel('扩展类型').selectOption('panel')
  await p.getByLabel('扩展排序').selectOption('recent')
  const all = env.CMS_MARKETPLACE_TRUST === 'all'
  if (all) await p.getByText('仅沙箱扩展', { exact: true }).click()
  else {
    await expect(p.getByText('市场仅提供沙箱扩展')).toBeVisible()
    await expect(p.getByText('仅沙箱扩展', { exact: true })).toHaveCount(0)
  }
  await button(p, '搜索市场').click()
  await expect(p.locator('article')).toHaveCount(12)
  const filters = {
    limit: 12,
    search: 'a&b',
    by: 'team',
    type: 'panel',
    sort: 'recent',
    ...(all ? { sandbox: true } : {}),
  }
  expect(sent).toEqual([filters])
  await p.getByPlaceholder('搜索扩展').fill('next')
  await button(p, '下一页').click()
  await expect(p.locator('article')).toHaveCount(1)
  await expect(p.locator('article')).toContainText('panel-13')
  expect(sent[1]).toEqual({ ...filters, offset: 12 })
  await expect(button(p, '下一页')).toBeDisabled()
  await button(p, '搜索市场').click()
  await expect(p.locator('article')).toHaveCount(12)
  expect(sent[2]).toEqual({ ...filters, search: 'next' })
  await expect(button(p, '上一页')).toBeDisabled()
})
test('扩展详情切换版本、维护者和发布者，返回时保留筛选', async ({ page: p }) => {
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '扩展管理', exact: true }).click()
  await button(p, '扩展市场').click()
  const user = { id: '1ed33490-e710-477b-9125-e2e0cdc6d881', username: 'team', verified: true }
  const maintainer = {
    id: '1ed33490-e710-477b-9125-e2e0cdc6d882',
    username: 'maintainer',
    verified: false,
  }
  const item = {
    id: '1ed33490-e710-477b-9125-e2e0cdc6d883',
    name: 'test-bundle',
    type: 'bundle',
    totalDownloads: 20,
    publisher: user,
  }
  const versions = ['2.0.0', '1.0.0'].map((version, i) => ({
    version,
    id: version,
    verified: false,
    hostVersion: i ? '^10.1' : '^11.4',
    publisher: user,
    fileCount: i + 1,
    unpackedSize: 256,
    license: 'MIT',
    publishDate: '2026-01-01',
    bundled: [{ type: 'panel', name: 'stats-' + version }],
    maintainers: i ? null : [{ accountsId: maintainer }],
  }))
  const requests: string[] = []
  await p.route('**/graphql', async (route) => {
    const { query, variables } = route.request().postDataJSON()
    if (query?.includes('query Registry(')) {
      requests.push('list-' + (variables.by ?? variables.search))
      return route.fulfill({
        json: { data: { registryExtensions: { meta: { filterCount: 1 }, data: [item] } } },
      })
    }
    if (query?.includes('query Details(')) {
      requests.push('detail-' + variables.id)
      return route.fulfill({
        json: {
          data: {
            registryExtensionLimit:
              requests.filter((r) => r.startsWith('detail-')).length === 1 ? -1 : 1,
            registryExtension: {
              ...item,
              versions,
              downloads: [{ date: '2026-01-01', count: 7 }],
              readme:
                '### Release notes\n\n<b>example</b>\n\n[Home](https://example.invalid/)\n\n![Preview](https://example.invalid/photo.png)',
            },
          },
        },
      })
    }
    if (query?.includes('query Publisher(')) {
      requests.push('profile-' + variables.id)
      const person = variables.id === user.id ? user : maintainer
      return route.fulfill({
        json: {
          data: { registryAccount: { ...person, githubName: 'Profile ' + person.username } },
        },
      })
    }
    await route.continue()
  })
  await p.getByPlaceholder('搜索扩展').fill('stats')
  await button(p, '搜索市场').click()
  await button(p, item.name).click()
  await expect(p.getByRole('heading', { name: 'Release notes' })).toBeVisible()
  await expect(p.getByRole('link', { name: 'Home', exact: true })).toHaveAttribute(
    'target',
    '_blank',
  )
  await expect(p.getByRole('link', { name: 'Preview', exact: true })).toHaveAttribute(
    'href',
    'https://example.invalid/photo.png',
  )
  await expect(p.locator('.markdown img')).toHaveCount(0)
  await expect(p.getByText('<b>example</b>', { exact: true })).toBeVisible()
  await expect(p.getByText('^11.4', { exact: true })).toBeVisible()
  await expect(p.getByText('版本范围包含 Directus 11.17.4')).toBeVisible()
  await p.getByRole('img', { name: '2026-01-01 · 7', exact: true }).hover()
  await expect(p.getByRole('tooltip')).toHaveText('2026-01-01 · 7')
  await button(p, 'maintainer').click()
  await expect(p.getByText('Profile maintainer')).toBeVisible()
  await button(p, '返回扩展详情').click()
  await p.getByLabel('扩展版本').selectOption({ label: '1.0.0' })
  await expect(p.getByText('^10.1', { exact: true })).toBeVisible()
  await expect(p.getByText('无法确认兼容 Directus 11.17.4')).toBeVisible()
  await expect(button(p, '安装扩展包')).toBeEnabled()
  await expect(p.getByText('stats-1.0.0 · panel')).toBeVisible()
  await expect(button(p, 'maintainer')).toHaveCount(0)
  await button(p, '返回搜索结果').click()
  await expect(p.getByPlaceholder('搜索扩展')).toHaveValue('stats')
  await button(p, item.name).click()
  await expect(p.getByText('已达到扩展数量上限（1）')).toBeVisible()
  await expect(button(p, '安装扩展包')).toBeDisabled()
  await button(p, 'team ✓').click()
  await expect(p.getByText('Profile team')).toBeVisible()
  await button(p, '查看此发布者的扩展').click()
  await expect(button(p, item.name)).toBeVisible()
  expect(requests).toEqual([
    'list-stats',
    'detail-' + item.id,
    'profile-' + maintainer.id,
    'detail-' + item.id,
    'profile-' + user.id,
    'list-' + user.id,
  ])
})

if (env.CMS_TEST_REGISTRY === '1')
  test('真实市场安装、保留禁用状态重装和卸载', async ({ page: p }) => {
    test.setTimeout(90000)
    const name = 'directus-extension-magnolia-dependency-checker'
    const id = '512faeb6-9ecb-45b1-a8e4-a74ee5e002ff'
    const archive = execFileSync('curl', [
          '-fsS',
          '--max-time',
          '15',
          '--max-filesize',
          '1048576',
          'https://registry.directus.io/download/' + id + '?sandbox=true',
        ])
    const hash = createHash('sha256').update(archive).digest('hex')
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.getByRole('link', { name: '扩展管理', exact: true }).click()
    await button(p, '扩展市场').click()
    await p.getByPlaceholder('搜索扩展').fill(name)
    await button(p, '搜索市场').click()
    await button(p, name).click({ timeout: 15000 })
    await p.getByLabel('扩展版本').selectOption({ label: '1.0.2' }, { timeout: 15000 })
    await button(p, '安装扩展包').click()
    await button(p, '取消').click()
    expect(sql('SELECT count(*) FROM app_extension_packages')).toBe('0')
    await button(p, '安装扩展包').click()
    await button(p, '确认安装').click()
    await expect(button(p, '重新安装')).toBeVisible({ timeout: 20000 })
    const check = () => {
      expect(
        sql(
          `SELECT archive_hash FROM app_extension_packages WHERE version_id='${id}' AND tenant_id='A'`,
        ),
      ).toBe(hash)
      if(env.CMS_EXTENSIONS_LOCATION === 's3'){
       const namespace=sql('SELECT namespace FROM app_store')
       const tenant=createHash('sha256').update('A').digest('hex')
       const folder=join(env.CMS_TEST_BUCKET_DIR!, 'gql2sql',namespace,tenant,'extensions',hash)
       const manifest=execFileSync('tar',['-xzOf','-','package/package.json'],{input:archive})
       expect(readFileSync(join(folder,'package.json')).equals(manifest)).toBe(true)
       expect(JSON.parse(manifest.toString())).toMatchObject({name,version:'1.0.2'})
      }
    }
    const toggle = p.getByRole('switch', { name, exact: true })
    await expect(toggle).toBeChecked()
    await toggle.click()
    await expect(toggle).not.toBeChecked()
    check()
    await button(p, '重新安装').click()
    await button(p, '确认重装').click()
    await expect(button(p, '确认重装')).toHaveCount(0, { timeout: 20000 })
    check()
    await expect(toggle).not.toBeChecked()
    expect(sql(`SELECT enabled FROM app_extensions WHERE name='${name}' AND tenant_id='A'`)).toBe(
      '0',
    )
    await button(p, '卸载').click()
    await button(p, '确认卸载').click()
    await expect(button(p, '重新安装')).toHaveCount(0)
    expect(sql('SELECT count(*) FROM app_extension_packages')).toBe('0')
    expect(sql("SELECT count(*) FROM app_extensions WHERE source='registry'")).toBe('0')
  })


test('流程分支按入口跳转、回读真实路径，循环和缺失目标撤销全部动作', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  await login(p, env.CMS_ADMIN_TOKEN)
  const create = await admin(
    'mutation{flows(insert:{name:"分支检查",entryStep:20,event:"submitReview",state:"active"}){id entryStep}}',
  )
  expect(create.errors).toBeFalsy()
  const flow = create.data.flows[0].id
  expect(create.data.flows).toEqual([{ id: flow, entryStep: 20 }])
  const add = async (step: number, fields: string) => {
    const r = await admin(
      `mutation{operations(insert:{flow:{connect:${flow}},step:${step},${fields}}){id}}`,
    )
    expect(r.errors).toBeFalsy()
    return r.data.operations[0].id
  }
  const article = async (body: string) =>
    (await editor(`mutation{articles(insert:{title:"分支验证",body:"${body}"}){id}}`)).data
      .articles[0].id
  const submit = (id: string) => editor(`mutation{submitReview(id:${id})}`)
  try {
    const branch = await add(20, 'kind:"requireBody",resolveStep:30')
    const fallback = await add(10, 'kind:"notify",role:"reader"')
    await add(30, 'kind:"notify",role:"editor"')
    await p.goto('/#/operations/' + branch)
    await expect(p.getByLabel('成功后步骤')).toHaveValue('30')
    await p.getByLabel('条件不满足时步骤').fill('10')
    await button(p, '保存').click()
    await expect
      .poll(() => sql('SELECT reject_step FROM app_operations WHERE id=' + branch))
      .toBe('10')
    for (const [body, target, recipient, status] of [
      ['', 10, 'reader', 'reject'],
      ['有正文', 30, 'editor', 'resolve'],
    ] as const) {
      const id = await article(body)
      const recipients = sql(
        `SELECT id FROM app_accounts WHERE tenant_id='A' AND status='active' AND role IN ('publisher','${recipient}')`,
      ).split('\n').sort()
      expect(recipients).toContain('publisher')
      expect(recipients).toContain(recipient)
      expect((await submit(id)).data).toEqual({ submitReview: true })
      expect(
        sql('SELECT recipient FROM app_notifications WHERE article_id=' + id).split('\n').sort(),
      ).toEqual(recipients)
      const expected = [
        { position: 1, kind: 'requireBody', step: 20, status },
        { position: 2, kind: 'notify', step: target, status: 'resolve' },
      ]
      const where = ` WHERE flow_name='分支检查' AND item_id=${id}`
      const run = sql('SELECT id FROM app_runs' + where)
      expect(JSON.parse(sql('SELECT trace FROM app_runs' + where))).toEqual(expected)
      const query = `{runs(id:${run}){trace(orderBy:{position:ascNullsLast}){position step kind status} rejected:trace(where:{status:{eq:"reject"}}){countRows}}}`
      expect((await admin(query)).data.runs).toEqual([
        { trace: expected, rejected: [{ countRows: status === 'reject' ? '1' : '0' }] },
      ])
      expect((await editor(query)).errors).toHaveLength(1)
      await p.goto('/#/runs/' + run)
      await expect(p.getByRole('heading', { name: '执行路径' })).toBeVisible()
      await expect(p.getByText('20 · 检查正文非空', { exact: true })).toBeVisible()
      await expect(p.getByText(target + ' · 发送通知', { exact: true })).toBeVisible()
      await expect(p.getByText('条件不满足', { exact: true })).toHaveCount(
        status === 'reject' ? 1 : 0,
      )
    }
    const id = await article('')
    for (const next of [20, 99]) {
      expect(
        (
          await admin(
            `mutation{operations(id:${fallback},update:{resolveStep:${next}}){resolveStep}}`,
          )
        ).data.operations,
      ).toEqual([{ resolveStep: next }])
      const res = await submit(id)
      expect(res.errors).toHaveLength(1)
      expect(res.data).toBeFalsy()
      expect(
        sql(
          `SELECT status,(SELECT count(*) FROM app_notifications WHERE article_id=${id}),(SELECT count(*) FROM app_runs WHERE item_id=${id}) FROM app_articles WHERE id=${id}`,
        ),
      ).toBe('draft|0|0')
    }
    await p.goto('/#/operations/' + branch)
    await p.getByLabel('操作类型').selectOption('notify')
    await expect(p.getByLabel('条件不满足时步骤')).toHaveCount(0)
    await p.getByLabel('通知角色').selectOption('reader')
    await button(p, '保存').click()
    await expect
      .poll(() =>
        sql(
          `SELECT count(*) FROM app_operations WHERE id=${branch} AND kind='notify' AND role='reader' AND reject_step IS NULL AND resolve_step=30`,
        ),
      )
      .toBe('1')
  } finally {
    expect((await admin(`mutation{flows(id:${flow},delete:true){id}}`)).errors).toBeFalsy()
  }
})

test('沙箱操作从扩展加载，保存 JSON 参数并展示异步结果', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const key = 'ac0fb45c-cfb1-4636-95ce-2922eff00413'
  const dir = mkdtempSync(join(tmpdir(), 'cms-operation-'))
  let flow: string | undefined
  let second: string | undefined
  try {
    mkdirSync(join(dir, 'package'))
    writeFileSync(
      join(dir, 'package', 'package.json'),
      JSON.stringify({
        name: 'demo-operation',
        version: '1.0.0',
        'directus:extension': {
          type: 'operation',
          sandbox: { enabled: true },
          path: { api: 'api.js' },
        },
      }),
    )
    writeFileSync(
      join(dir, 'package', 'api.js'),
      'export default {id:"demoSum",async handler(o){if(o.reject)throw Error();if(o.echo)return o.echo;return {sum:o.a+o.b}}}',
    )
    const tar = gzipSync(
      execFileSync('tar', ['-cf', '-', 'package'], {
        cwd: dir,
        env: { ...env, COPYFILE_DISABLE: '1' },
      }),
    )
    const hash = createHash('sha256').update(tar).digest('hex')
    const hex = tar.toString('hex')
    const blob = env.CMS_TEST_DRIVER === 'pgx' ? `decode('${hex}','hex')` : `X'${hex}'`
    sql(`INSERT INTO app_extensions(id,tenant_id,name,kind,source,release_tag,enabled,partial_flag,operation_key)
      VALUES('${key}','A','demo-operation','operation','registry','1.0.0',1,0,'demoSum')`)
    sql(`INSERT INTO app_extension_packages(installation,tenant_id,extension_id,version_id,archive_hash,payload)
      VALUES('${key}','A','${key}','${key}','${hash}',${blob})`)
    await login(p, env.CMS_ADMIN_TOKEN)
    flow = (
      await admin(
        'mutation{flows(insert:{name:"求和",entryStep:1,event:"submitReview",state:"active"}){id}}',
      )
    ).data.flows[0].id
    const op = (
      await admin(
        `mutation{operations(insert:{flow:{connect:${flow}},step:1,kind:"requireBody",resolveStep:2}){id}}`,
      )
    ).data.operations[0].id
    for (const fields of [
      'step:2,outputKey:"subtotal",resolveStep:3,options:{a:"{{ $last.sum }}",b:"{{startSum.sum}}"}',
      'step:3,rejectStep:4,options:{reject:true}',
      'step:4,resolveStep:5,options:{a:"{{subtotal.sum}}",b:1}',
      'step:5,options:{echo:["{{4.sum}}","{{1.sum}}"]}',
    ]) {
      const added = await admin(
        `mutation{operations(insert:{flow:{connect:${flow}},kind:"demoSum",${fields}}){id}}`,
      )
      expect(added.errors).toBeFalsy()
      expect(added.data.operations).toHaveLength(1)
    }
    await p.goto('/#/operations/' + op)
    await p.getByLabel('操作类型').selectOption('demoSum', { timeout: 5000 })
    await p.getByLabel('输出键').fill('subtotal')
    await expect(p.getByText('此流程已使用该输出键。')).toBeVisible()
    await expect(button(p, '保存')).toBeDisabled()
    await p.getByLabel('输出键').fill('startSum')
    await expect(button(p, '保存')).toBeEnabled()
    await p.getByLabel('操作参数').fill('{"a":12,"b":7}')
    await button(p, '保存').click()
    await expect.poll(() => sql('SELECT kind FROM app_operations WHERE id=' + op)).toBe('demoSum')
    expect(JSON.parse(sql('SELECT options FROM app_operations WHERE id=' + op))).toEqual({
      a: 12,
      b: 7,
    })
    expect(sql('SELECT output_key FROM app_operations WHERE id=' + op)).toBe('startSum')
    const duplicate = await admin(
      `mutation{operations(id:${op},update:{outputKey:"subtotal"}){id}}`,
    )
    expect(duplicate.errors).toHaveLength(1)
    expect(duplicate.data).toBeNull()
    expect(sql('SELECT output_key FROM app_operations WHERE id=' + op)).toBe('startSum')
    second = (
      await admin(
        'mutation{flows(insert:{name:"上下文",entryStep:1,event:"submitReview",state:"active"}){id}}',
      )
    ).data.flows[0].id
    const echo = await admin(
      `mutation{operations(insert:{flow:{connect:${second}},step:1,outputKey:"subtotal",kind:"demoSum",options:{echo:["{{ $trigger }}","{{ $last.keys[0] }}","{{ $accountability }}","{{startSum}}","{{subtotal}}","{{ $env }}"]}}){id outputKey}}`,
    )
    expect(echo.errors).toBeFalsy()
    expect(echo.data.operations).toEqual([{ id: expect.any(String), outputKey: 'subtotal' }])
    const id = (await editor('mutation{articles(insert:{title:"求和测试"}){id}}')).data.articles[0]
      .id
    const res = await editor(`mutation{submitReview(id:${id})}`)
    expect(res.errors).toBeFalsy()
    expect(res.data).toEqual({ submitReview: true })
    const where = ` WHERE flow_name='求和' AND item_id=${id}`
    const run = sql('SELECT id FROM app_runs' + where)
    const readTrace = (where: string) =>
      JSON.parse(
        env.CMS_TEST_DRIVER === 'mysql'
          ? Buffer.from(
              sql('SELECT HEX(CAST(trace AS CHAR)) FROM app_runs' + where),
              'hex',
            ).toString()
          : sql('SELECT trace FROM app_runs' + where),
      )
    expect(readTrace(where)).toEqual([
      {
        position: 1,
        step: 1,
        outputKey: 'startSum',
        kind: 'demoSum',
        status: 'resolve',
        result: '{"sum":19}',
      },
      {
        position: 2,
        step: 2,
        outputKey: 'subtotal',
        kind: 'demoSum',
        status: 'resolve',
        result: '{"sum":38}',
      },
      { position: 3, step: 3, kind: 'demoSum', status: 'reject' },
      {
        position: 4,
        step: 4,
        kind: 'demoSum',
        status: 'resolve',
        result: '{"sum":39}',
      },
      {
        position: 5,
        step: 5,
        kind: 'demoSum',
        status: 'resolve',
        result: '[39,"undefined"]',
      },
    ])
    const contextTrace = readTrace(` WHERE flow_name='上下文' AND item_id=${id}`)
    const expectedContext = [
      {
        collection: 'articles',
        event: 'submitReview',
        keys: [id],
        payload: { status: 'review' },
      },
      id,
      {
        admin: false,
        role: sql("SELECT id FROM app_roles WHERE tenant_id='A' AND name='editor'"),
        user: 'editor',
      },
      'undefined',
      'undefined',
      'undefined',
    ]
    expect(contextTrace).toEqual([
      {
        position: 1,
        step: 1,
        outputKey: 'subtotal',
        kind: 'demoSum',
        status: 'resolve',
        result: expect.any(String),
      },
    ])
    expect(JSON.parse(contextTrace[0].result)).toEqual(expectedContext)
    expect(
      (await admin(`mutation{operations(id:${op},update:{outputKey:null}){id outputKey}}`)).data
        .operations,
    ).toEqual([{ id: op, outputKey: null }])
    const snapshot = `{runs(id:${run}){trace(orderBy:{position:ascNullsLast}){step outputKey}}}`
    expect((await admin(snapshot)).data.runs).toEqual([
      {
        trace: [
          { step: 1, outputKey: 'startSum' },
          { step: 2, outputKey: 'subtotal' },
          { step: 3, outputKey: null },
          { step: 4, outputKey: null },
          { step: 5, outputKey: null },
        ],
      },
    ])
    expect((await editor(snapshot)).errors).toHaveLength(1)
    await p.goto('/#/runs/' + run)
    await expect(p.getByText('startSum', { exact: true })).toBeVisible()
    await expect(p.getByText('{"sum":39}', { exact: true })).toBeVisible()
    await expect(p.getByText('{"sum":19}', { exact: true })).toBeVisible()
    const manual = (
      await admin('mutation{flows(insert:{name:"集合回显",event:"manual",state:"active"}){id}}')
    ).data.flows[0].id
    try {
      const add = await admin(
        `mutation{operations(insert:{flow:{connect:${manual}},step:1,kind:"demoSum",options:{echo:"{{ $trigger.body }}"}}){id}}`,
      )
      expect(add.errors).toBeFalsy()
      const list = '{manualFlowsOnArticles{id} manualFlowsOnProducts{id} manualFlowsOnTags{id}}'
      expect((await admin(list)).data).toEqual({
        manualFlowsOnArticles: [{ id: manual }],
        manualFlowsOnProducts: [],
        manualFlowsOnTags: [],
      })
      for (const targets of ['[]', '["products","products"]', '["accounts"]']) {
        expect(
          (await admin(`mutation{flows(id:${manual},update:{targets:${targets}}){id}}`)).errors,
        ).toHaveLength(1)
      }
      await p.goto('/#/flows/' + manual)
      const location = p.getByRole('combobox', { name: '显示位置', exact: true })
      await location.selectOption('item')
      await expect(p.getByLabel('记录选择')).toHaveCount(0)
      const target = p.getByLabel('目标集合', { exact: true })
      await target.selectOption(['products', 'tags'])
      await button(p, '保存').click()
      const targetColumn = env.CMS_TEST_DRIVER === 'pgx' ? 'array_to_json(targets)' : 'targets'
      const readTargets = () => sql(`SELECT ${targetColumn} FROM app_flows WHERE id=${manual}`)
      await expect.poll(readTargets).toContain('products')
      expect(JSON.parse(readTargets())).toEqual(['products', 'tags'])
      expect((await admin(list)).data).toEqual({
        manualFlowsOnArticles: [],
        manualFlowsOnProducts: [{ id: manual }],
        manualFlowsOnTags: [{ id: manual }],
      })
      const log = " WHERE flow_name='集合回显' AND tenant_id='A'"
      const product = sql("SELECT MIN(id) FROM app_products WHERE tenant_id='A'")
      const foreign = sql("SELECT MIN(id) FROM app_products WHERE tenant_id='B'")
      for (const op of [
        `triggerFlowOnArticles(id:${manual},keys:[${id}])`,
        `triggerFlowOnProducts(id:${manual},keys:[${product},${foreign}])`,
      ])
        expect((await admin(`mutation{${op}}`)).errors).toHaveLength(1)
      expect(sql('SELECT count(*) FROM app_runs' + log)).toBe('0')
      expect(sql('SELECT location FROM app_flows WHERE id=' + manual)).toBe('item')
      expect((await admin(`mutation{flows(id:${manual},update:{location:"ITEM"}){id}}`)).errors).toHaveLength(1)
      await p.goto('/#/products')
      await button(p, '手动触发').click()
      await expect(p.getByText('暂无可用流程').first()).toBeVisible()
      await expect(button(p, '执行 集合回显')).toHaveCount(0)
      await p.goto('/#/products/' + product)
      await button(p, '手动触发').click()
      await button(p, '执行 集合回显').click()
      await expect
        .poll(() => sql('SELECT collection,item_id,actor FROM app_runs' + log))
        .toBe('products|' + product + '|admin')
      expect(JSON.parse(readTrace(log)[0].result)).toEqual({
        collection: 'products',
        keys: [product],
      })
      const tag = sql("SELECT MIN(id) FROM app_tags WHERE tenant_id='A'")
      const result = await admin(`mutation{triggerFlowOnTags(id:${manual},keys:[${tag}])}`)
      expect(result.errors).toBeFalsy()
      expect(JSON.parse(result.data.triggerFlowOnTags)).toEqual({
        collection: 'tags',
        keys: [tag],
      })
      expect(sql('SELECT count(*) FROM app_runs' + log)).toBe('2')
      const empty = `mutation{triggerFlowOnProducts(id:${manual},keys:[])}`
      expect((await admin(empty)).errors).toHaveLength(1)
      await p.goto('/#/flows/' + manual)
      await expect(location).toHaveValue('item')
      await location.selectOption('collection')
      await p.getByLabel('记录选择').selectOption('optional')
      await button(p, '保存').click()
      await expect
        .poll(() => sql('SELECT selection_mode FROM app_flows WHERE id=' + manual))
        .toBe('optional')
      expect(
        (await admin('{manualFlowsOnProducts{id optional location}}')).data.manualFlowsOnProducts,
      ).toEqual([{ id: manual, optional: true, location: 'collection' }])
      expect((await graphql(p, env.CMS_OTHER_TOKEN!, empty)).errors).toHaveLength(1)
      await p.goto('/#/products/' + product)
      await button(p, '手动触发').click()
      await expect(p.getByText('暂无可用流程').first()).toBeVisible()
      await expect(button(p, '执行 集合回显')).toHaveCount(0)
      await p.goto('/#/products')
      await button(p, '手动触发').click()
      await button(p, '执行 集合回显').click()
      const noKeys = log + " AND collection='products' AND item_id IS NULL"
      await expect.poll(() => sql('SELECT item_ids FROM app_runs' + noKeys)).toBe('[]')
      expect(JSON.parse(readTrace(noKeys)[0].result)).toEqual({
        collection: 'products',
        keys: [],
      })
      expect(sql('SELECT count(*) FROM app_runs' + log)).toBe('3')
    } finally {
      expect((await admin(`mutation{flows(id:${manual},delete:true){id}}`)).errors).toBeFalsy()
    }
  } finally {
    rmSync(dir, { recursive: true, force: true })
    if (second)
      expect((await admin(`mutation{flows(id:${second},delete:true){id}}`)).errors).toBeFalsy()
    if (flow)
      expect((await admin(`mutation{flows(id:${flow},delete:true){id}}`)).errors).toBeFalsy()
    sql(`DELETE FROM app_extensions WHERE id='${key}'`)
  }
})
test('流程目录按说明发现已授权流程，修改和暂停后重新读取', async ({ page: p, browser }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  const menu = '{manualFlowsOnArticles{id name description tags}}'
  const search =
    '{flows(search:"catalog integration workflow",orderBy:{id:asc},limit:5){id name description tags}}'
  const created = await admin(
    'mutation{flows(insert:[{name:"catalog_integration_workflow",description:"Catalog integration workflow",tags:["integration","catalog"],event:"manual",state:"active"},{name:"其他流程",event:"manual",state:"active"},{name:"隐藏流程",description:"内部备注",tags:[],event:"manual",state:"paused"}]){id name description tags}}',
  )
  expect(created.errors).toBeUndefined()
  expect(created.data.flows).toEqual([
    {
      id: expect.any(String),
      name: 'catalog_integration_workflow',
      description: 'Catalog integration workflow',
      tags: ['integration', 'catalog'],
    },
    { id: expect.any(String), name: '其他流程', description: null, tags: null },
    { id: expect.any(String), name: '隐藏流程', description: '内部备注', tags: [] },
  ])
  const [first, second, hidden] = created.data.flows
  const ids = [first.id, second.id, hidden.id].join(',')
  const storedTags = () =>
    JSON.parse(
      sql(
        'SELECT ' +
          (env.CMS_TEST_DRIVER === 'pgx' ? 'array_to_json(tags)' : 'tags') +
          ' FROM app_flows WHERE id=' +
          first.id,
      ),
    )
  const tagged = (condition: string) =>
    `{flows(where:{id:{in:[${ids}]},tags:{${condition}}},orderBy:{id:asc}){id name description tags}}`
  const other = await browser.newPage()
  try {
    expect(storedTags()).toEqual(['integration', 'catalog'])
    expect(await admin(tagged('containsAll:["catalog","integration"]'))).toEqual({
      data: { flows: [first] },
    })
    expect(await admin(tagged('containedIn:[]'))).toEqual({ data: { flows: [hidden] } })
    expect(await admin(tagged('isNull:true'))).toEqual({ data: { flows: [second] } })
    expect((await editor(tagged('overlaps:["integration"]'))).errors).toHaveLength(1)
    expect(await admin(search)).toEqual({ data: { flows: [first] } })
    expect((await editor('{manualFlowsOnArticles{description options}}')).errors).toHaveLength(1)
    expect((await editor(search)).errors).toHaveLength(1)
    expect((await editor(menu)).data.manualFlowsOnArticles).toEqual([first, second])
    expect((await graphql(p, env.CMS_OTHER_TOKEN!, menu)).data.manualFlowsOnArticles).toEqual([])
    expect(
      sql(
        "SELECT name,description FROM app_flows WHERE tenant_id='A' AND lower(description) LIKE '%catalog integration workflow%' ORDER BY id LIMIT 5",
      ),
    ).toBe('catalog_integration_workflow|Catalog integration workflow')
    await login(p, env.CMS_ADMIN_TOKEN)
    await p.goto('/#/flows')
    await p.getByPlaceholder('搜索 自动化流程').fill('catalog integration workflow')
    await expect(p.locator('tbody tr')).toHaveCount(1)
    await expect(p.locator('tbody')).toContainText('catalog_integration_workflow')
    await login(other)
    await other.goto('/#/articles')
    await button(other, '手动触发').click()
    const filter = other.getByPlaceholder('搜索流程、说明或标签')
    await filter.fill('内部备注')
    await expect(other.getByText('没有匹配的流程')).toBeVisible()
    await filter.fill('CATALOG integration')
    await expect(button(other, '执行 catalog_integration_workflow')).toBeVisible()
    await expect(button(other, '执行 其他流程')).toHaveCount(0)
    await expect(other.getByText('Catalog integration workflow', { exact: true })).toBeVisible()
    await button(other, '取消执行').click()
    await p.goto('/#/flows/' + first.id)
    await p.getByLabel('流程说明').fill('更新后的说明')
    const tags = p.getByPlaceholder('输入后按回车添加')
    await tags.focus()
    await tags.press('Backspace')
    await tags.press('Backspace')
    await tags.fill('updated')
    await tags.press('Enter')
    await button(p, '保存').click()
    await expect
      .poll(() => sql('SELECT description FROM app_flows WHERE id=' + first.id))
      .toBe('更新后的说明')
    await expect.poll(storedTags).toEqual(['integration', 'updated'])
    expect(await admin(tagged('overlaps:["catalog"]'))).toEqual({ data: { flows: [] } })
    expect((await admin(search)).data.flows).toEqual([])
    await button(other, '手动触发').click()
    await expect(filter).toHaveValue('')
    await filter.fill('UPDATED')
    await expect(button(other, '执行 其他流程')).toHaveCount(0)
    await expect(other.getByText('更新后的说明')).toBeVisible()
    await button(other, '取消执行').click()
    expect(
      (await admin(`mutation{flows(id:${first.id},update:{state:"paused"}){id}}`)).data.flows,
    ).toEqual([{ id: first.id }])
    expect((await editor(menu)).data.manualFlowsOnArticles).toEqual([second])
    await button(other, '手动触发').click()
    await expect(button(other, '执行 其他流程')).toBeVisible()
    await expect(filter).toHaveCount(0)
    await expect(other.getByText('更新后的说明')).toHaveCount(0)
  } finally {
    await other.close()
    await admin(`mutation{flows(where:{id:{in:[${ids}]}},delete:true){id}}`)
    expect(sql(`SELECT count(*) FROM app_flows WHERE id IN (${ids})`)).toBe('0')
  }
})
test('手动触发按文章选择执行一次，拒绝越权并回滚先前通知', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  const editor = (q: string) => graphql(p, env.CMS_EDITOR_TOKEN!, q)
  await login(p)
  const create = await admin(
    'mutation{flows(insert:{name:"手动验收",event:"manual",state:"active"}){id}}',
  )
  expect(create.errors).toBeFalsy()
  const flow = create.data.flows[0].id
  const articles = await editor(
    'mutation{articles(insert:[{title:"手动验收甲",body:"有正文"},{title:"手动验收乙",body:""}]){id title}}',
  )
  expect(articles.errors).toBeFalsy()
  const [a, b] = articles.data.articles.map((r: { id: string }) => r.id)
  const run = (ids: string[], id = flow) =>
    editor(`mutation{triggerFlowOnArticles(id:${id},keys:[${ids.join(',')}])}`)
  const logs = " FROM app_runs WHERE tenant_id='A' AND event='manual' AND flow_name='手动验收'"
  const notes = ` FROM app_notifications WHERE tenant_id='A' AND subject='manual' AND article_id IN (${a},${b})`
  try {
    const steps = await admin(
      `mutation{operations(insert:[{flow:{connect:${flow}},step:1,kind:"notify",role:"reader",resolveStep:2},{flow:{connect:${flow}},step:2,kind:"requireBody"}]){id}}`,
    )
    expect(steps.errors).toBeFalsy()
    expect((await editor('{manualFlowsOnArticles{id name}}')).data.manualFlowsOnArticles).toEqual([
      { id: flow, name: '手动验收' },
    ])
    expect(
      (await graphql(p, env.CMS_OTHER_TOKEN!, '{manualFlowsOnArticles{id name}}')).data
        .manualFlowsOnArticles,
    ).toEqual([])
    for (const keys of [[], [a, a], [a, '13'], [a, '999999'], [a, b]])
      expect((await run(keys)).errors).toBeTruthy()
    expect((await run([a], '1')).errors).toBeTruthy()
    expect(sql('SELECT count(*)' + logs)).toBe('0')
    expect(sql('SELECT count(*)' + notes)).toBe('0')
    await p.goto('/#/articles/' + a)
    await button(p, '手动触发').click()
    await expect(button(p, '执行 手动验收')).toBeVisible()
    await expect(button(p, '确认执行')).toHaveCount(0)
    expect(sql('SELECT count(*)' + logs)).toBe('0')
    await button(p, '执行 手动验收').click()
    await expect.poll(() => sql('SELECT item_id,actor' + logs)).toBe(a + '|editor')
    expect(
      (await editor(`mutation{articles(where:{id:{eq:${b}}},update:{body:"已补齐"}){id}}`)).errors,
    ).toBeFalsy()
    await p.goto('/#/articles')
    await button(p, '手动触发').click()
    await expect(button(p, '执行 手动验收')).toBeDisabled()
    await button(p, '执行 手动验收').locator('..').hover()
    await expect(p.getByRole('tooltip')).toHaveText('请先选择记录')
    await p.getByPlaceholder('搜索 文章').fill('手动验收')
    for (const name of ['手动验收乙', '手动验收甲']) await p.getByRole('checkbox', { name }).check()
    await button(p, '手动触发').click()
    await button(p, '执行 手动验收').click()
    await expect.poll(() => sql('SELECT count(*)' + logs)).toBe('2')
    for (const name of ['手动验收乙', '手动验收甲']) await expect(p.getByRole('checkbox', { name })).not.toBeChecked()
    expect(JSON.parse(sql('SELECT item_ids' + logs + ' AND item_id IS NULL'))).toEqual([b, a])
    const recipients = sql(
      "SELECT id FROM app_accounts WHERE tenant_id='A' AND role='reader' AND status='active' ORDER BY id",
    ).split('\n')
    expect(recipients).toContain('reader')
    expect(
      sql('SELECT article_id,recipient' + notes + ' ORDER BY article_id,recipient').split('\n'),
    ).toEqual([a, b].flatMap((id, i) => recipients.flatMap((r) => Array(2 - i).fill(id + '|' + r))))
    expect(
      sql(`SELECT count(*) FROM app_articles WHERE id IN (${a},${b}) AND status='draft'`),
    ).toBe('2')
    expect(
      (await admin(`mutation{flows(where:{id:{eq:${flow}}},update:{state:"paused"}){id}}`)).errors,
    ).toBeFalsy()
    expect((await run([a])).errors).toBeTruthy()
    expect(sql('SELECT count(*)' + logs)).toBe('2')
  } finally {
    await admin(`mutation{flows(where:{id:{eq:${flow}}},delete:true){id}}`)
    await editor(`mutation{articles(where:{id:{in:[${a},${b}]}},delete:true){id}}`)
  }
})

test('手动流程确认表单配置、取消与校验', async ({ page: p }) => {
  const admin = (q: string) => graphql(p, env.CMS_ADMIN_TOKEN!, q)
  await login(p, env.CMS_ADMIN_TOKEN)
  const flow = (
    await admin('mutation{flows(insert:{name:"确认验收",event:"manual",state:"active"}){id}}')
  ).data.flows[0].id
  const id = (await admin('mutation{articles(insert:{title:"确认表单验收",body:"测试正文"}){id}}'))
    .data.articles[0].id
  const logs = " FROM app_runs WHERE tenant_id='A' AND event='manual' AND flow_name='确认验收'"
  try {
    expect(
      (
        await admin(
          `mutation{operations(insert:{flow:{connect:${flow}},step:1,kind:"requireBody"}){id}}`,
        )
      ).errors,
    ).toBeFalsy()
    for (const fields of [
      '{field:"keys",type:"string"}',
      '{field:"a",type:"string"},{field:"a",type:"integer"}',
      '{field:"x",type:"invalid"}',
    ]) {
      expect(
        (
          await admin(
            `mutation{flows(where:{id:{eq:${flow}}},update:{confirmation:{fields:[${fields}]}}){id}}`,
          )
        ).errors,
      ).toBeTruthy()
    }
    await p.goto('/#/flows/' + flow)
    const confirm = p.getByRole('checkbox', {
      name: '执行前确认',
      exact: true,
    })
    await expect(confirm).not.toBeChecked()
    await confirm.check()
    await p.getByPlaceholder('确认说明').fill('请确认本次提交')
    await button(p, '添加参数').click()
    await p.getByPlaceholder('参数名').fill('reason')
    await p.getByPlaceholder('显示名称').fill('提交原因')
    await p.getByRole('checkbox', { name: '必填', exact: true }).check()
    const calendar = [
      ['day', '日期', 'date', '2028-02-29', '2027-02-29'],
      ['hour', '时间', 'time', '00:00', '24:00'],
      ['appointment', '日期时间', 'dateTime', '2028-02-29T13:40', '2028-02-29T13:40Z'],
    ]
    for (const [key, label, type] of calendar) {
      await button(p, '添加参数').click()
      await p.getByPlaceholder('参数名').last().fill(key)
      await p.getByPlaceholder('显示名称').last().fill(label)
      await p.getByLabel('参数类型').last().selectOption(type)
    }
    await button(p, '保存').click()
    await expect
      .poll(() => sql('SELECT confirmation FROM app_flows WHERE id=' + flow))
      .toContain('reason')
    for (const values of [
      '{}',
      '{reason:"  "}',
      '{reason:false}',
      '{reason:"ok",collection:"other"}',
      '{reason:"ok",keys:[2]}',
      ...calendar.map(([key, , , , invalid]) => `{reason:"ok",${key}:"${invalid}"}`),
    ]) {
      expect(
        (await admin(`mutation{triggerFlowOnArticles(id:${flow},keys:[${id}],values:${values})}`))
          .errors,
      ).toBeTruthy()
    }
    await p.goto('/#/articles/' + id)
    await button(p, '手动触发').click()
    await button(p, '确认验收…').click()
    await expect(p.getByText('请确认本次提交', { exact: true })).toBeVisible()
    await expect(button(p, '确认执行')).toBeDisabled()
    await p.getByLabel('提交原因').fill('取消提交')
    await button(p, '取消执行').click()
    expect(sql('SELECT count(*)' + logs)).toBe('0')
    await button(p, '手动触发').click()
    await button(p, '确认验收…').click()
    await expect(p.getByLabel('提交原因')).toHaveValue('')
    await p.getByLabel('提交原因').fill('确认提交')
    for (const [, label, , value] of calendar) {
      await p.getByLabel(label, { exact: true }).fill(value)
    }
    const payload = p.waitForRequest(
      (req) =>
        req.url().endsWith('/graphql') && req.postData()?.includes('mutation TriggerFlow') === true,
    )
    await button(p, '确认执行').click()
    expect((await payload).postDataJSON().variables.values).toEqual({
      reason: '确认提交',
      day: '2028-02-29',
      hour: '00:00',
      appointment: '2028-02-29T13:40',
    })
    await expect.poll(() => sql('SELECT item_id,actor' + logs)).toBe(id + '|admin')
    await p.goto('/#/flows/' + flow)
    await expect(confirm).toBeChecked()
    await confirm.uncheck()
    await expect(p.getByPlaceholder('确认说明')).toHaveCount(0)
    await confirm.check()
    await expect(p.getByPlaceholder('确认说明')).toHaveValue('')
    await expect(p.getByPlaceholder('参数名')).toHaveCount(0)
    await button(p, '保存').click()
    const config = 'SELECT confirmation FROM app_flows WHERE id=' + flow
    await expect.poll(() => sql(config)).toBe('{}')
    expect(
      (await admin(`mutation{triggerFlowOnArticles(id:${flow},keys:[${id}],values:{extra:1})}`))
        .errors,
    ).toHaveLength(1)
    await p.goto('/#/articles/' + id)
    await button(p, '手动触发').click()
    await button(p, '确认验收…').click()
    await expect(button(p, '确认执行')).toBeEnabled()
    await button(p, '取消执行').click()
    expect(sql('SELECT count(*)' + logs)).toBe('1')
    await button(p, '手动触发').click()
    await button(p, '确认验收…').click()
    await button(p, '确认执行').click()
    await expect.poll(() => sql('SELECT count(*)' + logs)).toBe('2')
    expect(
      sql(
        'SELECT count(*)' + logs + " AND actor='admin' AND collection='articles' AND item_id=" + id,
      ),
    ).toBe('2')
    await p.goto('/#/flows/' + flow)
    await expect(confirm).toBeChecked()
    await confirm.uncheck()
    await button(p, '保存').click()
    await expect
      .poll(() => sql('SELECT count(confirmation) FROM app_flows WHERE id=' + flow))
      .toBe('0')
    await p.goto('/#/articles/' + id)
    await button(p, '手动触发').click()
    await expect(button(p, '执行 确认验收')).toBeVisible()
  } finally {
    await admin(`mutation{flows(where:{id:{eq:${flow}}},delete:true){id}}`)
    await admin(`mutation{articles(id:${id},delete:true){id}}`)
  }
})

test('服务状态只向管理员展示依赖详情，切换账号后清除', async ({ page: p, baseURL }) => {
  const query =
    '{ping serverInfo{version readOnly queryLimit{default max}} serverHealth{status releaseId serviceId checks{name componentType status responseTimeMs thresholdMs}}}'
  const hidden = {
    ping: 'pong',
    serverHealth: { status: 'ok', releaseId: null, serviceId: null, checks: null },
  }
  const visitor = await p.request.post('/graphql', { data: { query } })
  expect(await visitor.json()).toEqual({ data: { ...hidden, serverInfo: null } })
  const names = ['database']
  if (env.CMS_S3_ENDPOINT) names.push('assets')
  const response = await graphql(p, env.CMS_ADMIN_TOKEN!, query)
  expect(response.errors).toBeUndefined()
  const info = response.data.serverHealth
  expect(info.status).toBe('ok')
  expect(info.serviceId).toBe(baseURL + '/')
  expect(info.releaseId).toBeTruthy()
  const serverInfo = { version: info.releaseId, readOnly: false, queryLimit: { default: 50, max: 200 } }
  expect(response.data.serverInfo).toEqual(serverInfo)
  expect(await graphql(p, env.CMS_EDITOR_TOKEN!, query)).toEqual({ data: { ...hidden, serverInfo } })
  expect(info.checks.map((c: { name: string }) => c.name)).toEqual(names)
  for (const item of info.checks) {
    expect(item.status).toBe('ok')
    expect(item.responseTimeMs).toBeGreaterThanOrEqual(0)
    expect(item.thresholdMs).toBe(1000)
    expect(item.componentType).toBe(item.name === 'database' ? 'datastore' : 'objectstore')
  }
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '数据概览' }).click()
  await button(p, '检查服务状态').click()
  const panel = p.getByRole('region', { name: '服务状态' })
  await expect(panel).toContainText('数据库 · 正常')
  if (env.CMS_S3_ENDPOINT) await expect(panel).toContainText('对象存储 · 正常')
  await button(p, '切换账号').click()
  await login(p)
  await p.getByRole('link', { name: '数据概览' }).click()
  await button(p, '检查服务状态').click()
  await expect(panel).toContainText('正常')
  await expect(panel).not.toContainText('数据库')
  await expect(panel).not.toContainText(baseURL!)
  await expect(panel).toContainText('默认条数 50 · 每页上限 200')
  await button(p, 'English').click()
  await expect(p.getByRole('region', { name: 'Service health' })).toContainText('Healthy')
  await expect(p.getByRole('region', { name: 'Service health' })).toContainText('Maximum page size 200')
})

test('补货提醒分别审核流程与投递，收件人收到一封邮件后可撤回批准', async ({ page: p }) => {
  const email = 'stock-review@example.invalid'
  const token = await inviteReader(p, email, '库存读者', crypto.randomUUID())
  const id = sql("SELECT id FROM app_accounts WHERE email='" + email + "'")
  const events = " FROM app_stock_events WHERE owner_ref='" + id + "'"
  const notices = " FROM app_notifications WHERE recipient='" + id + "'"
  const { smtp, messages } = await mailbox()
  try {
    await login(p, token)
    await p.goto('/#/notifications')
    const toggle = p.getByRole('switch', { name: '邮件通知' })
    await toggle.click()
    await expect(toggle).toBeChecked()
    await button(p, '补货提醒').click()
    const mixed = await graphql(p, token, `mutation {
      createStockWatch
      ...Review
    } fragment Review on Mutation {
      accept:reviewStockAction(keys:["pending"],expectedActionHash:"unknown",decision:approve){id}
    }`)
    expect(mixed.data ?? null).toBeNull()
    expect(mixed.errors.map((e: { message: string }) => e.message)).toEqual(['exclusive action cannot be combined with other mutations'])
    expect(sql("SELECT count(*) FROM app_stock_watches WHERE owner_ref='" + id + "'")).toBe('0')
    await button(p, '创建提醒').click()
    await expect(button(p, '批准流程')).toBeDisabled()
    await p.getByLabel('模拟低库存商品数').fill('0')
    await button(p, '预览流程').click()
    await expect(p.getByText('预览结果 · 通知 0 · 忽略 1')).toBeVisible()
    await p.getByLabel('模拟低库存商品数').fill('2')
    await button(p, '预览流程').click()
    await expect(p.getByText('预览结果 · 通知 1 · 忽略 0')).toBeVisible()
    const evidence = () => sql("SELECT flow_preview FROM app_stock_watches WHERE owner_ref='" + id + "'")
    const before = evidence()
    await button(p, '批准流程').click()
    await expect(button(p, '撤回流程批准')).toBeVisible()
    expect(evidence()).toBe(before)
    expect(sql('SELECT count(*)' + events)).toBe('0')
    expect(sql('SELECT count(*)' + notices)).toBe('0')
    expect(messages).toHaveLength(0)
    await button(p, '批准通知').click()
    await expect(p.getByText('提醒已启用')).toBeVisible()
    await expect.poll(() => messages.length, { timeout: 15000 }).toBe(1)
    expect(messages[0]).toContain('To: ' + email)
    expect(plainMail(messages[0])).toContain('请查看补货清单')
    expect(sql('SELECT subject' + notices)).toBe('请查看补货清单')
    expect(sql('SELECT delivery_status,delivery_attempts' + events)).toBe('delivered|1')
    const count = sql("SELECT count(*) FROM app_low_stock WHERE tenant_id='A'")
    expect(JSON.parse(sql('SELECT data_json' + events))).toEqual({ lowStock: [{ countRows: count }] })
    const watchState = () => sql("SELECT state,revision FROM app_stock_watches WHERE owner_ref='" + id +
      "' AND approved_hash=action_hash AND approved_flow_hash=flow_hash")
    await button(p, '暂停提醒').click()
    await expect(p.getByText('提醒已暂停')).toBeVisible()
    expect(watchState()).toBe('paused|1')
    await button(p, '关闭').click()
    await button(p, 'English').click()
    await button(p, 'Stock alerts').click()
    await expect(p.getByText('Alerts paused')).toBeVisible()
    await button(p, 'Resume alerts').click()
    await expect(p.getByText('Alerts active')).toBeVisible()
    expect(watchState()).toBe('active|1')
    expect(evidence()).toBe(before)
    await button(p, 'Close').click()
    sql("UPDATE app_stock_watches SET state='error',failure_count=5,fence='stopped' WHERE owner_ref='" + id + "'")
    await button(p, 'Stock alerts').click()
    await expect(p.getByText('Alerts stopped after repeated failures. Check low stock access.')).toBeVisible()
    await button(p, 'Restart alerts').click()
    await expect(p.getByText('Alerts active')).toBeVisible()
    expect(sql("SELECT count(*) FROM app_stock_watches WHERE owner_ref='" + id +
      "' AND state='active' AND failure_count=0 AND retry_at IS NULL AND fence<>'stopped' AND revision=1")).toBe('1')
    await button(p, 'Revoke notification').click()
    await expect(p.getByText('Alerts inactive')).toBeVisible()
    await expect(button(p, 'Revoke flow')).toBeVisible()
    expect(sql("SELECT count(*) FROM app_stock_watches WHERE owner_ref='" + id +
      "' AND approved_flow_hash=flow_hash AND rejected_hash=action_hash AND approved_hash IS NULL")).toBe('1')
    expect(messages).toHaveLength(1)
  } finally {
    await new Promise<void>((resolve) => smtp.close(resolve))
    sql('DELETE' + notices)
    sql("DELETE FROM app_accounts WHERE id='" + id + "'")
  }
})

test('AI 填写仅发送提示和可编辑字段定义，预览后应用并可停止', async ({ page: p, baseURL }) => {
  const original = schema
  const requests: RowForGeneration[] = []
  type RowForGeneration = {
    messages: { role: string; content: string }[]
    response_format: { json_schema: { schema: { required: string[] } } }
  }
  const model = createServer(async (req, res) => {
    let raw = ''
    for await (const part of req) raw += part
    requests.push(JSON.parse(raw))
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    res.flushHeaders()
    if (requests.length > 1) return
    const content = JSON.stringify({ title: '山间来信', body: '清晨有雾。' })
    const data = JSON.stringify({ choices: [{ delta: { content }, finish_reason: 'stop' }] })
    res.end('data: ' + data + '\n\ndata: [DONE]\n\n')
  })
  model.listen(0, '127.0.0.1')
  await once(model, 'listening')
  const addr = model.address()
  if (!addr || typeof addr === 'string') throw Error('model not listening')
  try {
    expect(schema.getMutationType()?.getFields().aiObject).toBeUndefined()
    await withPeer(p, baseURL!, {
      CMS_AI_ENDPOINT: 'http://127.0.0.1:' + addr.port, CMS_AI_MODEL: 'sample',
      CMS_AI_KEY: '',
    }, async (origin) => {
      const endpoint = origin + '/graphql'
      schema = buildClientSchema((await graphql(p, env.CMS_EDITOR_TOKEN!, getIntrospectionQuery(), endpoint)).data)
      await p.goto(origin)
      await p.getByPlaceholder('访问令牌').fill(env.CMS_EDITOR_TOKEN!)
      await button(p, '进入工作台').click()
      await button(p, '新增').click()
      const title = p.getByLabel('文章标题')
      await title.fill('本地旧标题')
      await button(p, 'AI 填写').click()
      await p.getByLabel('生成提示').fill('写一封信')
      await button(p, '生成').click()
      await expect(p.getByText('清晨有雾。', { exact: true })).toBeVisible()
      await expect(title).toHaveValue('本地旧标题')
      expect(requests).toHaveLength(1)
      expect(requests[0].messages).toEqual([{ role: 'user', content: '写一封信' }])
      expect(requests[0].response_format.json_schema.schema.required.sort()).toEqual(['body', 'title'])
      expect(JSON.stringify(requests)).not.toContain('本地旧标题')
      await button(p, '应用到表单').click()
      await expect(title).toHaveValue('山间来信')
      await expect(p.getByLabel('正文')).toHaveValue('清晨有雾。')
      expect(sql("SELECT count(*) FROM app_articles WHERE title='山间来信'")).toBe('0')
      await button(p, 'AI 填写').click()
      await p.getByLabel('生成提示').fill('暂停')
      await button(p, '生成').click()
      await expect.poll(() => requests.length).toBe(2)
      await button(p, '停止生成').click()
      await expect.poll(() => sql("SELECT count(*) FROM __gql2sql_ai_runs WHERE state='cancelled' AND active_key IS NULL")).toBe('1')
      await p.getByRole('dialog').last().getByRole('button', {name:'取消',exact:true}).click()
      await expect(title).toHaveValue('山间来信')
      await p.goto(origin)
      await button(p, 'English').click()
      await button(p, 'Create').click()
      await button(p, 'Fill with AI').click()
      await expect(p.getByLabel('Prompt', {exact:true})).toBeVisible()
      await expect(button(p, 'Generate')).toBeDisabled()
      expect(requests).toHaveLength(2)
    })
  } finally {
    schema = original
    model.closeAllConnections()
    model.close()
  }
})

async function withChat(
  p: Page,
  baseURL: string,
  model: ReturnType<typeof createServer>,
  run: () => Promise<void>,
  name = 'demo',
) {
  const original = schema
  model.listen(0, '127.0.0.1')
  try {
    await once(model, 'listening')
    const addr = model.address()
    if (!addr || typeof addr === 'string') throw Error('model not listening')
    expect(schema.getMutationType()?.getFields().aiChat).toBeUndefined()
    await withPeer(
      p,
      baseURL,
      {
        CMS_AI_ENDPOINT: 'http://127.0.0.1:' + addr.port,
        CMS_AI_MODEL: name,
        CMS_AI_KEY: '',
      },
      async (origin) => {
        schema = buildClientSchema(
          (await graphql(p, env.CMS_EDITOR_TOKEN!, getIntrospectionQuery(), origin + '/graphql'))
            .data,
        )
        const actions = schema.getMutationType()!.getFields()
        const files = actions.aiChat.args.find(arg => arg.name === 'files')
        expect(actions.aiChat.args.some(arg => arg.name === 'file')).toBe(false)
        if (name === 'fixture-pdf') {
          guide(schema, 'cms', 68)
          expect(actions.aiFileUpload).toBeDefined()
          expect(String(files?.type)).toBe('[ID!]')
        } else {
          expect(actions.aiFileUpload).toBeUndefined()
          expect(files).toBeUndefined()
        }
        await p.goto(origin)
        await p.getByPlaceholder('访问令牌').fill(env.CMS_EDITOR_TOKEN!)
        await button(p, '进入工作台').click()
        await run()
      },
    )
  } finally {
    schema = original
    model.closeAllConnections()
    model.close()
  }
}

test('AI 助手跨页恢复对话、保留服务端问答并确认删除', async ({ page: p, baseURL }) => {
  const requests: { role: string; content: string }[][] = []
  let resume!: () => void
  const pending = new Promise<void>((resolve) => (resume = resolve))
  const model = createServer(async (req, res) => {
    let raw = ''
    for await (const chunk of req) raw += chunk
    requests.push(JSON.parse(raw).messages)
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    function send(content: string, stop: boolean) {
      const data = JSON.stringify({
        choices: [{ delta: { content }, finish_reason: stop ? 'stop' : null }],
      })
      res.write('data: ' + data + '\n\n')
    }
    if (requests.length === 1) {
      send('沿着河流', false)
      await pending
      send('向南走。', true)
    } else send('在桥边。', true)
    res.end('data: [DONE]\n\n')
  })
  try {
    await withChat(p, baseURL!, model, async () => {
      await button(p, 'AI 助手').click()
      await p.getByPlaceholder('输入消息').fill('去哪儿？')
      await button(p, '发送').click()
      await expect(p.getByText('沿着河流', { exact: true })).toBeVisible()
      await expect(button(p, '删除对话')).toBeDisabled()
      await p.keyboard.press('Escape')
      await expect(p.getByPlaceholder('输入消息')).toHaveCount(0)
      await button(p, 'AI 助手').click()
      await expect(p.getByText('沿着河流', { exact: true })).toBeVisible()
      resume()
      await expect(p.getByText('沿着河流向南走。', { exact: true })).toBeVisible()
      await p.reload()
      await button(p, 'English').click()
      await button(p, 'AI assistant').click()
      await p.getByLabel('Choose conversation').selectOption({ label: '去哪儿？' })
      await expect(p.getByText('沿着河流向南走。', { exact: true })).toBeVisible()
      await p.getByPlaceholder('Message', { exact: true }).fill('在哪里停？')
      await button(p, 'Send').click()
      await expect(p.getByText('在桥边。', { exact: true })).toBeVisible()
      const first = { role: 'user', content: '去哪儿？' }
      expect(requests).toEqual([
        [first],
        [
          first,
          { role: 'assistant', content: '沿着河流向南走。' },
          { role: 'user', content: '在哪里停？' },
        ],
      ])
      const count = 'SELECT COUNT(*) FROM __gql2sql_ai_runs WHERE thread_id IS NOT NULL'
      await button(p, 'Delete conversation').click()
      await button(p, 'Cancel').click()
      expect(sql(count)).toBe('2')
      await button(p, 'Delete conversation').click()
      await button(p, 'Confirm deletion').click()
      await expect(p.getByText('在桥边。', { exact: true })).toHaveCount(0)
      expect(sql(count)).toBe('0')
      expect(sql('SELECT COUNT(*) FROM __gql2sql_ai_threads')).toBe('0')
    })
  } finally {
    resume()
  }
})

test('AI 工具跨刷新审批只发送已授权的库存，拒绝时不读取', async ({ page: p, baseURL }) => {
  const results: string[] = []
  const model = createServer(async (req, res) => {
    let body = ''
    for await (const chunk of req) body += chunk
    const { messages, tools } = JSON.parse(body)
    const last = messages.at(-1)
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    if (tools?.[0]?.function.name !== 'productStock') return res.end()
    if (last.role === 'tool') results.push(last.content)
    const delta =
      last.role === 'tool'
        ? { content: results.length === 1 ? '已查看库存' : '未查看库存' }
        : {
            tool_calls: [
              {
                index: 0,
                id: 'stock',
                type: 'function',
                function: { name: 'productStock', arguments: '{"id":"1"}' },
              },
            ],
          }
    const finish_reason = last.role === 'tool' ? 'stop' : 'tool_calls'
    res.end(
      'data: ' + JSON.stringify({ choices: [{ delta, finish_reason }] }) + '\n\ndata: [DONE]\n\n',
    )
  })
  await withChat(p, baseURL!, model, async () => {
    await button(p, 'AI 助手').click()
    for (const allow of [true, false]) {
      const mode = p.getByLabel('本次向模型提供库存')
      await expect(mode).toHaveValue('disabled')
      await mode.selectOption('ask')
      await p.getByPlaceholder('输入消息').fill('商品库存')
      await button(p, '发送').click()
      await expect(button(p, '允许一次')).toBeVisible()
      expect(results).toHaveLength(allow ? 0 : 1)
      const pending = () => sql(
        "SELECT n.tenant_id,n.recipient,n.subject,r.state FROM app_notifications n JOIN __gql2sql_ai_runs r ON r.id=n.review_run WHERE n.state='unread' ORDER BY n.id",
      )
      expect(pending()).toBe('A|editor|AI 操作待确认|asking')
      if (allow) {
        await p.reload()
        await button(p, 'AI 助手').click()
        await expect(p.getByLabel('选择对话').locator('option')).toHaveText(['新对话', '商品库存'])
        await button(p, '待确认 · 商品库存').click()
        await expect(p.getByText('{"id":"1"}', { exact: true })).toBeVisible()
      } else {
        await p.goto(new URL('/#/notifications', p.url()).href)
        await p.reload()
        await button(p, 'AI 操作待确认').click()
        await expect(p.getByText('{"id":"1"}', { exact: true })).toBeVisible()
      }
      await button(p, allow ? '允许一次' : '拒绝').click()
      await expect(p.getByText(allow ? '已查看库存' : '未查看库存', { exact: true })).toBeVisible()
      expect(pending()).toBe('')
      expect(sql("SELECT count(*) FROM app_notifications WHERE review_run IS NOT NULL AND state='read' AND recipient='editor'")).toBe(allow ? '1' : '2')
    }
    expect(results).toHaveLength(2)
    expect(JSON.parse(results[0]!)).toEqual({
      products: [
        {
          id: '1',
          stock: Number(sql("SELECT stock FROM app_products WHERE tenant_id='A' AND id=1")),
        },
      ],
    })
    expect(results[1]).toBe('Tool call denied.')
    await button(p, '删除对话').click()
    await button(p, '确认删除').click()
    await expect(p.getByText('未查看库存', { exact: true })).toHaveCount(0)
  })
})

test('AI 上下文仅发送已选页面、记录字段与提示，下一轮清除', async ({ page: p, baseURL }) => {
  const requests: { role: string; content: string }[][] = []
  const model = createServer(async (req, res) => {
    let raw = ''
    for await (const chunk of req) raw += chunk
    requests.push(JSON.parse(raw).messages)
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    const content = '收到第' + requests.length + '次请求'
    res.end(
      'data: ' +
        JSON.stringify({ choices: [{ delta: { content }, finish_reason: 'stop' }] }) +
        '\n\ndata: [DONE]\n\n',
    )
  })
  await withChat(p, baseURL!, model, async () => {
    await p.getByRole('link', { name: '商品', exact: true }).click()
    await button(p, 'AI 助手').click()
    await expect(button(p, '附上媒体库 PDF')).toHaveCount(0)
    await button(p, '添加上下文 (0/10)').click()
    await p.getByLabel('附上当前页面').check()
    await p.getByLabel('引用记录').selectOption('1')
    await p
      .getByRole('dialog', { name: '添加上下文' })
      .getByRole('checkbox', { name: '库存', exact: true })
      .check()
    await p.getByPlaceholder('可视元素标识（可选）').fill('card')
    await button(p, '添加').click()
    for (const text of ['不要发送', '简洁回答']) {
      await button(p, '添加上下文 (1/10)').click()
      await p.getByLabel('上下文来源').selectOption('')
      await p.getByPlaceholder('补充提示').fill(text)
      await button(p, '添加').click()
      if (text === '不要发送') await button(p, '移除 ' + text).click()
    }
    await p.getByPlaceholder('输入消息').fill('看一下')
    await button(p, '发送').click()
    await expect(p.getByText('收到第1次请求', { exact: true })).toBeVisible()
    await expect(button(p, '添加上下文 (0/10)')).toBeVisible()
    expect(requests[0]).toHaveLength(1)
    expect(JSON.parse(requests[0]![0]!.content)).toEqual({
      prompt: '看一下',
      context: {
        page: { module: 'content', path: '/products', collection: 'products' },
        attachments: [
          {
            collection: 'products',
            id: '1',
            element: 'card',
            fields: ['stock'],
            snapshot: {
              id: '1',
              stock: Number(sql("SELECT stock FROM app_products WHERE tenant_id='A' AND id=1")),
            },
          },
          { prompt: '简洁回答' },
        ],
      },
    })
    await p.getByPlaceholder('输入消息').fill('继续')
    await button(p, '发送').click()
    await expect(p.getByText('收到第2次请求', { exact: true })).toBeVisible()
    expect(requests[1]).toEqual([
      { role: 'user', content: '看一下' },
      { role: 'assistant', content: '收到第1次请求' },
      { role: 'user', content: '继续' },
    ])
    expect(requests).toHaveLength(2)
    await button(p, '删除对话').click()
    await button(p, '确认删除').click()
    await expect(p.getByText('收到第2次请求', { exact: true })).toHaveCount(0)
    await p.keyboard.press('Escape')
    await button(p, 'English').click()
    await button(p, 'AI assistant').click()
    await button(p, 'Add context (0/10)').click()
    await expect(p.getByLabel('Referenced item')).toBeVisible()
    await button(p, 'Cancel').click()
    await expect(p.getByRole('dialog', { name: 'Add context' })).toBeHidden()
    await p.goto(new URL('/#/products/~new', p.url()).href)
    await button(p, 'Add context (0/10)').click()
    const page = p.getByLabel('Include current page')
    await page.check()
    await button(p, 'Add').click()
    await expect(button(p, 'Page · products')).toBeVisible()
  })
})

test('模型多文件按选择顺序发送，重试复用成功引用，下一轮清空', async ({ page: p, baseURL }) => {
  const token = env.CMS_EDITOR_TOKEN!
  const names = ['附件甲', '附件乙']
  const ids: string[] = []
  const uploads: string[] = []
  let aborted = false
  const turns: unknown[] = []
  const pdf = (name: string) => '%PDF-1.4\n' + name + '\n%%EOF'
  const model = createServer(async (req, res) => {
    let raw = ''
    req.setEncoding('utf8')
    for await (const chunk of req) raw += chunk
    if (req.url === '/v1/files') {
      const index = names.findIndex(name => raw.includes(pdf(name)))
      uploads.push(names[index]!)
      if (uploads.length === 4) {
        res.once('close', () => { aborted = true })
        return
      }
      if (uploads.length === 2) {
        res.writeHead(503)
        return res.end()
      }
      return res.end(JSON.stringify({ id: 'file-' + index }))
    }
    expect(req.url).toBe('/v1/chat/completions')
    turns.push(JSON.parse(raw).messages)
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    res.end('data: {"choices":[{"delta":{"content":"文件已读"},"finish_reason":"stop"}]}\n\ndata: [DONE]\n\n')
  })
  try {
    for (const name of names) ids.push(await addAsset(p, token, name, Buffer.from(pdf(name))))
    await withChat(p, baseURL!, model, async () => {
      await button(p, 'AI 助手').click()
      await button(p, '附上媒体库 PDF').click()
      await p.getByLabel('附件甲').check()
      await p.getByLabel('附件甲').uncheck()
      await p.getByLabel('附件乙').check()
      await p.getByLabel('附件甲').check()
      expect(uploads).toEqual([])
      await p.getByPlaceholder('输入消息').fill('摘要')
      await button(p, '发送').click()
      await expect(p.getByText('附件上传失败，请重试。')).toBeVisible()
      expect(uploads).toEqual(['附件乙', '附件甲'])
      expect(turns).toEqual([])
      await button(p, '发送').click()
      await expect(p.getByText('文件已读', { exact: true })).toBeVisible()
      expect(uploads).toEqual(['附件乙', '附件甲', '附件甲'])
      expect(turns).toEqual([[{ role: 'user', content: [
        { type: 'text', text: '摘要' },
        { type: 'file', file: { file_id: 'file-1' } },
        { type: 'file', file: { file_id: 'file-0' } },
      ] }]])
      await p.keyboard.press('Escape')
      await button(p, 'English').click()
      await button(p, 'AI assistant').click()
      await button(p, 'Attach a PDF from media').click()
      await expect(p.getByLabel('附件甲')).not.toBeChecked()
      await expect(p.getByLabel('附件乙')).not.toBeChecked()
      await p.getByPlaceholder('Message').fill('More')
      await button(p, 'Send').click()
      await expect.poll(() => turns.length).toBe(2)
      expect(turns[1]).toEqual([{ role: 'user', content: '摘要' }, { role: 'assistant', content: '文件已读' }, { role: 'user', content: 'More' }])
      expect(uploads).toHaveLength(3)
      await expect(button(p, 'Attach a PDF from media')).toBeVisible()
      await button(p, 'Attach a PDF from media').click()
      await p.getByLabel('附件甲').check()
      await p.getByLabel('附件乙').check()
      await p.getByPlaceholder('Message').fill('Cancel')
      await button(p, 'Send').click()
      await expect.poll(() => uploads.length).toBe(4)
      await p.keyboard.press('Escape')
      await expect.poll(() => aborted).toBe(true)
      expect(turns).toHaveLength(2)
      expect(uploads).toHaveLength(4)
    }, 'fixture-pdf')
  } finally {
    for (const id of ids) await graphql(p, token, `mutation{assets(id:${id},delete:true){id}}`)
  }
})

test('商品按整数主键双向续页，非法位置不返回数据', async ({ page }) => {
  const ids = sql("SELECT id FROM app_products WHERE tenant_id='A' ORDER BY id LIMIT 2").split('\n')
  expect(ids).toHaveLength(2)
  for (const [arg, start, id] of [['after', ids[0], ids[1]], ['before', ids[1], ids[0]]] as const) {
    const query = `query Page($pos:ID!){products(${arg}:$pos,limit:1){id}}`
    expect(validate(schema, parse(query))).toEqual([])
    const read = (pos: string) => graphql(page, env.CMS_ADMIN_TOKEN!, { query, variables: { pos } })
    const result = await read(start!)
    expect(result.errors).toBeFalsy()
    expect(result.data).toEqual({ products: [{ id }] })
    const invalid = await read('not-an-integer')
    expect(invalid.errors?.map((e: Error) => e.message)).toEqual(['invalid or out-of-scope cursor'])
    expect(invalid.data ?? null).toBeNull()
  }
})

test('库存字段纠错后重新授权，撤权不返回缓存数据', async ({ page }) => {
  const admin = (doc: string) => graphql(page, env.CMS_ADMIN_TOKEN!, doc)
  const editor = (doc: string) => graphql(page, env.CMS_EDITOR_TOKEN!, doc)
  const typo = '{products(id:1){id stoc}}'
  const query = '{products(id:1){id stock}}'
  expect(validate(schema, parse(query))).toEqual([])
  const [error] = validate(schema, parse(typo))
  const issue = 'Cannot query field "stoc" on type "Products".'
  expect(error?.message).toBe(issue + ' Did you mean "stock"?')
  expect(validate(schema, parse('{products{sumStock}}'))).toEqual([])
  const invalid = await admin(typo)
  expect(invalid.data ?? null).toBeNull()
  expect(invalid.errors).toEqual([
    { message: issue + ' Did you mean "stock" or "sumStock"?', locations: error!.locations },
  ])
  const stock = Number(sql("SELECT stock FROM app_products WHERE tenant_id='A' AND id=1"))
  const patch = schema.getType('ProductsPatch')
  if (!isInputObjectType(patch)) throw new Error('缺少商品更新输入类型')
  const fields = Object.keys(patch.getFields()).sort()
  const badWrite = 'mutation{products(id:1,update:{stok:42}){id stock}}'
  const fixedWrite = (value: number) => `mutation{products(id:1,update:{stock:${value}}){id stock}}`
  expect(validate(schema, parse(fixedWrite(stock + 1)))).toEqual([])
  expect(validate(schema, parse(badWrite))).toHaveLength(1)
  const failed = await editor(badWrite)
  expect(failed.data ?? null).toBeNull()
  expect(failed.errors).toHaveLength(1)
  expect(failed.errors[0].message).toContain('In field "stok": Unknown field.')
  expect(failed.errors[0].extensions).toEqual({ availableFields: fields.slice(0, 24), remaining: Math.max(0, fields.length - 24) })
  expect(fields).toContain('stock')
  expect(fields).not.toContain('id')
  expect(sql("SELECT stock FROM app_products WHERE tenant_id='A' AND id=1")).toBe(String(stock))
  const expected = { products: [{ id: '1', stock }] }
  expect((await editor(query)).data).toEqual(expected)
  const rule = await admin(
    'mutation{restrictions(insert:{role:"editor",collection:"products",operation:"access",fieldName:"stock"}){id}}',
  )
  expect(rule.errors).toBeFalsy()
  const id = rule.data.restrictions[0].id
  try {
    expect(await editor(typo)).toEqual(invalid)
    const deniedWrite = await editor(fixedWrite(stock + 1))
    expect(deniedWrite.errors?.map((e: Error) => e.message)).toEqual(['access denied'])
    expect(deniedWrite.data ?? null).toBeNull()
    expect(sql("SELECT stock FROM app_products WHERE tenant_id='A' AND id=1")).toBe(String(stock))
    const denied = await editor(query)
    expect(denied.errors?.map((e: Error) => e.message)).toEqual(['access denied'])
    expect(denied.data ?? null).toBeNull()
    expect((await admin(query)).data).toEqual(expected)
  } finally {
    expect((await admin(`mutation{restrictions(id:${id},delete:true){id}}`)).errors).toBeFalsy()
  }
  expect((await editor(query)).data).toEqual(expected)
  try {
    expect((await editor(fixedWrite(stock + 1))).data).toEqual({ products: [{ id: '1', stock: stock + 1 }] })
    expect(sql("SELECT stock FROM app_products WHERE tenant_id='A' AND id=1")).toBe(String(stock + 1))
  } finally {
    expect((await editor(fixedWrite(stock))).data).toEqual(expected)
  }
})

test('50 MiB 上传超过旧上限后断点续传并取消', async ({ page: p }, info) => {
  await login(p)
  const path = info.outputPath('cancel-large.txt')
  writeFileSync(path, '')
  truncateSync(path, fileLimit)
  const resume = 44 * chunkSize
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const offsets: number[] = []
  await p.route('**/graphql', async (route) => {
    const req = route.request()
    if (req.method() !== 'POST' || !req.postDataJSON().query.includes('mutation Chunk('))
      return route.continue()
    const { offset } = req.postDataJSON().variables
    offsets.push(offset)
    if (offset + chunkSize < resume) return route.continue()
    const result = await route.fetch()
    expect((await result.json()).data.uploadChunk).toBe(offset + chunkSize)
    if (offset + chunkSize === resume) return route.abort('connectionreset')
    await held
    await route.fulfill({ response: result })
  })
  await p.getByRole('link', { name: '媒体库' }).click()
  await button(p, '新增').click()
  await p.locator('input[data-asset]').setInputFiles(path)
  await expect(p.getByLabel('名称')).toHaveValue('cancel-large')
  await button(p, '保存').click()
  await expect(p.getByText('上传中断，重新保存可续传。')).toBeVisible({ timeout: 15000 })
  expect(sql('select received from app_uploads')).toBe(String(resume))
  await button(p, '保存').click()
  try {
    await expect.poll(() => sql('select count(*) from app_parts')).toBe('45')
    expect(offsets).toEqual(Array.from({ length: 45 }, (_, i) => i * chunkSize))
    await button(p, '取消上传').click()
    await expect(p.getByText('上传已取消。')).toBeVisible()
    expect(sql('select count(*) from app_parts')).toBe('0')
    expect(sql('select count(*) from app_uploads')).toBe('0')
    expect(sql("select count(*) from app_assets where name='cancel-large'")).toBe('0')
  } finally {
    release()
  }
})
