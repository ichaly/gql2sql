import { test, expect, type Page } from '@playwright/test'
import { execFileSync } from 'node:child_process'
import {
  buildClientSchema,
  getIntrospectionQuery,
  parse,
  validate,
  getVariableValues,
  type GraphQLSchema,
  type OperationDefinitionNode,
} from 'graphql'
const env = process.env
let schema: GraphQLSchema
test.beforeAll(async ({ request }) => {
  const res = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: { query: getIntrospectionQuery() },
  })
  schema = buildClientSchema((await res.json()).data)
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
test.afterEach(() => {
  expect(failures).toEqual([])
})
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
  return execFileSync('sqlite3', [env.CMS_TEST_DB!, query], opts).trim()
}
async function login(p: Page, token = env.CMS_EDITOR_TOKEN!) {
  await p.goto('/')
  await p.getByPlaceholder('访问令牌').fill(token)
  await p.getByRole('button', { name: '进入工作台' }).click()
  await expect(p.getByText('实时同步')).toBeVisible()
}
const button = (p: Page, name: string) => p.getByRole('button', { name, exact: true })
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
  await button(p, '取消').click()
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
  const change = 'mutation{products(id:1,update:{name:"实时测试"}){id}}'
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
  await expect(p.getByText('实时测试')).toBeVisible()
  expect(
    (
      await query(
        env.CMS_EDITOR_TOKEN!,
        'mutation{a:products(id:1,update:{price:99}){id} b:products(id:2,update:{stock:-1}){id}}',
      )
    ).errors,
  ).toBeTruthy()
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
test('图片经 GraphQL 上传并回读', async ({ page: p, request }) => {
  const result = await request.post('/graphql', {
    headers: { Authorization: 'Bearer ' + env.CMS_EDITOR_TOKEN },
    data: {
      query:
        'mutation{assets(insert:{name:"无效媒体",image:"https://example.invalid/image.png"}){id}}',
    },
  })
  expect((await result.json()).errors?.length).toBeGreaterThan(0)
  expect(sql("select count(*) from app_assets where name='无效媒体'")).toBe('0')
  await login(p)
  await p.getByRole('link', { name: '媒体库' }).click()
  const buffer = await p.locator('.brand').screenshot()
  await button(p, '新增').click()
  await p.getByLabel('名称').fill('工作台')
  await p
    .locator('input[accept^="image/"]')
    .setInputFiles({ name: 'brand.png', mimeType: 'image/png', buffer })
  await expect(p.locator('form img')).toBeVisible()
  await button(p, '保存').click()
  await expect(p.locator('article img')).toBeVisible()
  expect(sql("select image from app_assets where name='工作台'")).toBe(
    'data:image/png;base64,' + buffer.toString('base64'),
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
  await p.locator('.rule select').last().selectOption({ label: '旅行' })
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
    data: { query: 'mutation{setProductTags(id:2,ids:[3])}' },
  })
  expect((await res.json()).errors).toBeTruthy()
  expect(count()).toBe('2')
  await select()
  await button(p, '标签').click()
  await expect(p.getByLabel('精选')).toBeChecked()
  await p.locator('dialog').getByRole('button', { name: '取消' }).click()
  await button(p, '删除').click()
  await button(p, '确认删除').click()
  await expect(p.locator('tbody tr')).toHaveCount(0)
  expect(count()).toBe('0')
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
      await expect(p.locator('a.card').filter({ hasText: label }).locator('strong')).toHaveText(
        count,
      )
    }
    await button(p, '切换账号').click()
    await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  }
})
