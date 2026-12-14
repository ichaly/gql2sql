import { createServer } from 'node:http'
import { once } from 'node:events'
import { readFileSync, unlinkSync } from 'node:fs'
import { join } from 'node:path'
import { createHash } from 'node:crypto'
import { SMTPServer } from 'smtp-server'
import { TOTP } from 'otpauth'
import { test, expect, type Page } from '@playwright/test'
import { execFileSync, spawn } from 'node:child_process'
import {
  buildClientSchema,
  getIntrospectionQuery,
  parse,
  validate,
  getVariableValues,
  type GraphQLSchema,
  type OperationDefinitionNode,
} from 'graphql'
const chunkSize = 192 * 1024,
  fileLimit = 8 * 1024 * 1024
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
test.afterEach(async ({ page }, info) => {
  if ((info.status !== info.expectedStatus || failures.length) && !page.isClosed())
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
  expect((await graphql(p, token, uploadDoc(buffer))).data.uploadChunk).toBe(buffer.length)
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
  await p.locator('article img').click()
  const download = p.waitForEvent('download')
  await p.getByRole('link', { name: '下载原图' }).click()
  const { readFileSync } = await import('node:fs')
  const downloaded = await download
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
test('停用账号终止已打开的编辑会话并阻止读写', async ({ page: p, browser }) => {
  const editor = await browser.newPage()
  await login(editor)
  await button(editor, '新增').click()
  await editor.getByLabel('文章标题').fill('不能提交')
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '账号管理' }).click()
  await expect(p.locator('tbody tr')).toHaveCount(3)
  const set = (state: string) =>
    'mutation{accounts(id:"editor",update:{status:"' + state + '"}){id}}'
  expect(
    (await graphql(p, env.CMS_EDITOR_TOKEN!, set('suspended'))).errors?.length,
  ).toBeGreaterThan(0)
  try {
    await p.getByText('内容编辑', { exact: true }).click()
    await p.getByRole('combobox', { name: '账号状态' }).selectOption('suspended')
    await button(p, '保存').click()
    await expect(editor.getByPlaceholder('访问令牌')).toBeVisible()
    expect(sql("select status from app_accounts where id='editor'")).toBe('suspended')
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
async function openViews(p: Page) {
  await button(p, '更多操作').click()
  await p.getByText('保存与切换视图', { exact: true }).click()
  await expect(p.getByPlaceholder('视图名称')).toBeVisible()
}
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
      (await graphql(p, env.CMS_READER_TOKEN!, 'mutation{deleteBookmark(id:"' + id + '")}')).errors
        ?.length,
    ).toBeGreaterThan(0)
    await p.reload()
    await openViews(p)
    const patch =
      'mutation{saveBookmark(id:"' +
      id +
      '",revision:1,collection:"articles",name:"覆盖",settings:"{}",audience:"private")}'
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
test('持久化仪表盘聚合复用授权字段与单次请求', async ({ page: p }) => {
  await login(p)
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
  let fetches = 0
  p.on('request', (req) => {
    if (req.resourceType() === 'fetch' && req.postDataJSON().query.startsWith('query Indicators'))
      fetches++
  })
  await p.reload()
  await expect(p.getByText(stock, { exact: true })).toBeVisible()
  expect(fetches).toBe(1)
  expect((await graphql(p, env.CMS_OTHER_TOKEN!, '{panels{id} dashboards{id}}')).data).toEqual({
    panels: [],
    dashboards: [],
  })
  await button(p, '删除仪表盘').click()
  await button(p, '确认删除').click()
  await expect(button(p, '添加面板')).toHaveCount(0)
  expect(sql('select count(*) from app_panels')).toBe('0')
})
test('一次性邀请、密码登录、注销及停用时清退持久会话', async ({ page: p, request }) => {
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '账号管理' }).click()
  await button(p, '邀请用户').click()
  await p.getByLabel('姓名').fill('受邀读者')
  const email = 'test-reader@example.invalid'
  await p.getByLabel('邮箱').fill(email)
  await button(p, '生成激活码').click()
  const code = await p.getByLabel('激活码', { exact: true }).inputValue()
  await button(p, '完成').click()
  await expect(p.locator('tbody')).toContainText('受邀读者')
  await button(p, '切换账号').click()
  await button(p, '激活账号').click()
  await p.getByPlaceholder('激活码').fill(code)
  const password = crypto.randomUUID()
  await p.getByPlaceholder(/设置密码/).fill(password)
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
  await set('suspended')
  await expect(p.getByPlaceholder('访问令牌')).toBeVisible()
  await set('active')
  expect((await graphql(p, old, '{articles{id}}')).errors?.[0].message).toBe('session expired')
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
  const add = (kind: string, step: number) =>
    'mutation{operations(insert:{flow:{connect:' +
    flow +
    '},kind:"' +
    kind +
    '",step:' +
    step +
    '}){id}}'
  expect((await editor(add('notifyReader', 1))).errors).toBeTruthy()
  expect((await admin(add('notifyReader', 1))).errors).toBeFalsy()
  expect((await admin(add('requireBody', 2))).errors).toBeFalsy()
  const id = (await editor('mutation{articles(insert:{title:"流程回滚"}){id}}')).data.articles[0].id
  const submit = () => editor('mutation{submitReview(id:' + id + ')}')
  const count = (table: string) =>
    sql('select count(*) from app_' + table + ' where article_id=' + id)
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
  expect(sql('select count(*) from app_runs where article_id=' + next)).toBe('1')
})
test('会话轮换、错误密码保护和改密后清退其他设备的概览页', async ({
  page: p,
  browser,
  request,
}) => {
  const email = 'user-rotate@example.invalid',
    password = crypto.randomUUID(),
    next = crypto.randomUUID()
  const invite = await graphql(
    p,
    env.CMS_ADMIN_TOKEN!,
    'mutation{inviteUser(email:"' + email + '",name:"会话验证",role:"reader")}',
  )
  const activation = await request.post('/graphql', {
    data: {
      query:
        'mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}',
      variables: { code: invite.data.inviteUser, password },
    },
  })
  const first = (await activation.json()).data.acceptInvite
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
  const invite = await graphql(
    p,
    env.CMS_ADMIN_TOKEN!,
    'mutation{inviteUser(email:"' + email + '",name:"账号验证",role:"reader")}',
  )
  const res = await p.request.post('/graphql', {
    data: {
      query:
        'mutation($code:String!,$password:String!){acceptInvite(code:$code,password:$password)}',
      variables: { code: invite.data.inviteUser, password },
    },
  })
  const token = (await res.json()).data.acceptInvite
  await login(p, token)
  return { password, token }
}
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
  test('本机 SMTP 找回密码、未知邮箱隐藏、重置码单次使用和撤销旧会话', async ({
    page: p,
    browser,
  }) => {
    const email = 'recover@example.invalid'
    const { token } = await activated(p, email)
    const messages: string[] = []
    const smtp = new SMTPServer({
      disabledCommands: ['AUTH', 'STARTTLS'],
      onData(stream, _session, done) {
        let text = ''
        stream.on('data', (chunk) => (text += chunk))
        stream.on('end', () => {
          messages.push(text)
          done()
        })
      },
    })
    await new Promise<void>((resolve, reject) => {
      smtp.once('error', reject)
      smtp.listen(Number(env.CMS_SMTP_PORT), '127.0.0.1', resolve)
    })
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
  await login(p, env.CMS_ADMIN_TOKEN)
  await p.getByRole('link', { name: '文章', exact: true }).click()
  await save(p, '团队卡片', '卡片', 'team')
  await save(p, '读者看板', '看板', 'reader')
  const query = '{cms{name defaultView}}'
  const layout = async (token: string) => {
    const rows = (await graphql(p, token, query)).data.cms
    return JSON.parse(rows.find((r: { name: string }) => r.name === 'articles').defaultView)?.layout
  }
  expect(await layout(env.CMS_EDITOR_TOKEN!)).toBe('cards')
  expect(await layout(env.CMS_OTHER_TOKEN!)).toBeUndefined()
  expect(
    (
      await graphql(
        p,
        env.CMS_EDITOR_TOKEN!,
        'mutation{saveBookmark(isDefault:true,collection:"articles",name:"越权",audience:"team",settings:"{}")}',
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
  await denied('mutation{moveFolder(id:' + top + ',parent:' + child + ',previous:' + other + ')}')
  await denied('mutation{moveFolder(id:' + top + ',parent:' + foreign + ',previous:' + other + ')}')
  await denied('mutation{moveFolder(id:' + top + ',previous:null)}')
  await denied('mutation{folders(id:' + top + ',update:{parentId:' + child + '}){id}}')
  expect(sql('select parent_id from app_folders where id=' + top)).toBe(String(other))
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
    query: `query($p:Int!){products(id:${product}){coverDescription sale:discounted(percent:$p)}}`,
    variables: { p: 20 },
  })
  expect(computed.data.products).toEqual([{ coverDescription: '青瓷茶杯正面', sale: 70 }])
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
  const empty = await folder('empty', root)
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
  const names = ids.map((id) => id + '-_same.png')
  expect(await download('打包下载')).toEqual([...names].sort())
  await p.getByRole('link', { name: '文件夹' }).click()
  await p.getByRole('checkbox', { name: 'pack', exact: true }).check()
  const top = root + '-pack/',
    sub = top + child + '-sub/'
  expect(await download('下载文件夹')).toEqual(
    [top, sub, top + empty + '-empty/', top + names[0], sub + names[1]].sort(),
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
    [file + '-metadata.json', raw],
    [image + '-photo.png', png],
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
  await button(p, '保存').click()
  await expect(p.getByText('旅行水壶')).toBeVisible()
  const id = sql("select id from app_products where name='旅行水壶'")
  const specs = () => JSON.parse(sql('select specs from app_products where id=' + id))
  expect(specs()).toEqual({ material: '钛合金', weight_grams: 180 })
  await p.getByPlaceholder('搜索 商品').fill('钛合金')
  await expect(p.locator('tbody tr')).toHaveCount(1)
  await p.getByText('旅行水壶').click()
  await p.getByLabel('重量（克）').fill('165')
  const sent = p.waitForRequest(
    (r) => r.resourceType() === 'fetch' && !!r.postDataJSON()?.variables?.data?.mergeSpecs,
  )
  await button(p, '保存').click()
  const { data, where } = (await sent).postDataJSON().variables
  expect(data).toEqual({ mergeSpecs: { weightGrams: 165 } })
  expect(where.specs).toEqual({ weightGrams: { eq: 180 } })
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
  expect(specs()).toEqual({ material: '钛合金', weight_grams: 165 })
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
  const full = env.CMS_TEST_DRIVER === 'pgx'
  const rows = Array.from({ length: 11 }, (_, i) => `{id:${300 + i},name:"Green Tea ${i}"}`).join(
    ',',
  )
  const result = await graphql(p, env.CMS_EDITOR_TOKEN!, `mutation{tags(insert:[${rows}]){id}}`)
  expect(result.data.tags).toHaveLength(11)
  await p.getByRole('link', { name: '标签', exact: true }).click()
  const query = full ? 'tea green' : 'Green Tea'
  await p.getByPlaceholder(full ? '全文搜索 标签' : '搜索 标签').fill(query)
  await expect(p.locator('tbody tr')).toHaveCount(10)
  await expect(p.getByText('共 11 条', { exact: true })).toBeVisible()
  await expect(p.locator('tbody tr').first()).toContainText('Green Tea')
  await button(p, '下一页').click()
  await expect(p.locator('tbody tr')).toHaveCount(1)
  expect(sql("select count(*) from app_tags where tenant_id='A' and name like 'Green Tea%'")).toBe(
    '11',
  )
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

test('8 MiB 上传下载与替换只发送旧版本摘要', async ({ page: p }) => {
  test.setTimeout(90000)
  await login(p)
  const changes: Record<string, any>[] = []
  let largest = 0,
    parts = 0
  p.on('request', (req) => {
    if (req.resourceType() !== 'fetch') return
    const { query, variables } = req.postDataJSON()
    largest = Math.max(largest, req.postDataBuffer()!.length)
    if (query.includes('mutation Change(')) changes.push(variables)
    if (query.includes('mutation Chunk(')) parts++
  })
  const name = 'large-source'
  const raw = Buffer.alloc(fileLimit, 'a')
  const file = { name: name + '.txt', mimeType: 'text/plain', buffer: raw }
  await p.getByRole('link', { name: '媒体库' }).click()
  await button(p, '新增').click()
  const choose = p.locator('input[data-asset]')
  await choose.setInputFiles({ ...file, buffer: Buffer.alloc(fileLimit + 1) })
  await expect(p.getByText('请选择不超过 8 MiB 的非空文件。')).toBeVisible()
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
  await choose.setInputFiles(file)
  await expect(p.getByLabel('名称')).toHaveValue(name)
  await button(p, '保存').click()
  await p.getByRole('heading', { name, exact: true }).click({ timeout: 45000 })
  const checksum = createHash('sha256')
    .update('data:text/plain;base64,' + raw.toString('base64'))
    .digest('hex')
  expect(sql(`select file_version,file_size from app_assets where name='${name}'`)).toBe(
    checksum + '|' + fileLimit,
  )
  expect(parts).toBe(Math.ceil(fileLimit / chunkSize))
  expect(encoded.length).toBe(parts)
  expect(Math.max(...encoded)).toBe(chunkSize)
  expect(encoded.reduce((sum, n) => sum + n, 0)).toBe(fileLimit)
  const pending = p.waitForEvent('download')
  await p.getByRole('link', { name: '下载文件', exact: true }).click()
  expect(readFileSync(await (await pending).path()).equals(raw)).toBe(true)
  const next = Buffer.from('updated')
  await choose.setInputFiles({ ...file, name: 'new.txt', buffer: next })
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
  await p.locator('input[multiple][type=file]').setInputFiles({
    name: 'not-delivered.txt',
    mimeType: 'text/plain',
    buffer: Buffer.from('unsaved'),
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
})

test('双进程争用上传名额、分片、创建、替换与取消', async ({ page: p, baseURL }, info) => {
  const token = env.CMS_PUBLISHER_TOKEN!
  const addr = '127.0.0.1:' + (Number(new URL(baseURL!).port) + 3)
  const binary = info.outputPath('cms-peer')
  execFileSync('go', ['build', '-o', binary, '.'], { cwd: '../examples/cms' })
  const child = spawn(binary, ['-addr', addr, '-db', env.CMS_TEST_DB!], {
    cwd: '../examples/cms',
    stdio: 'ignore',
  })
  const peer = (op: Operation) => graphql(p, token, op, 'http://' + addr + '/graphql')
  const local = (op: Operation) => graphql(p, token, op)
  const files = Array.from({ length: 9 }, (_, i) => uploadDoc(Buffer.from('slot-' + i)))
  const cancel = (doc: ReturnType<typeof uploadDoc>) =>
    `mutation{cancelUpload(sha256:"${doc.variables.sha256}")}`
  const count = () => sql("SELECT count(*) FROM app_uploads WHERE owner_id='publisher'")
  try {
    await expect
      .poll(
        async () => {
          if (child.exitCode !== null) throw Error('second CMS exited')
          return (await peer('{__typename}').catch(() => null))?.data?.__typename
        },
        { timeout: 10000 },
      )
      .toBe('Query')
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
  } finally {
    if (child.exitCode === null && child.signalCode === null) {
      const exited = once(child, 'exit')
      child.kill()
      await exited
    }
    unlinkSync(binary)
  }
})
