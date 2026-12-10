import { test, expect, type Page } from '@playwright/test'
async function select(page: Page, label: string, option: string) {
  await page.getByRole('combobox', { name: label, exact: true }).click()
  await page.getByRole('option', { name: option, exact: true }).click()
}

test('桌面端保存草稿、发布和回滚；业务查询显示生效结果', async ({ page, request }) => {
  const schema = async () =>
    (
      await (
        await request.post('/tools/gql/graphql', {
          data: { query: '{__type(name:"Product"){fields{name}}}' },
        })
      ).json()
    ).data.__type.fields.map((f: { name: string }) => f.name)
  await page.goto('/tools/gql/console/resources')
  await page.getByRole('button', { name: 'products', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'products', exact: true })).toBeVisible()
  await expect(page.getByRole('switch', { name: '隐藏 stock' })).toBeVisible()
  await expect(page.locator('main .catalog-comment')).toHaveCount(0)
  const hideTable = page.getByRole('switch', { name: '隐藏整表' })
  const hideCost = page.getByRole('switch', { name: '隐藏 cost_price' })
  await hideTable.check()
  await expect(hideCost).toBeDisabled()
  await hideTable.uncheck()
  await hideCost.check()
  await page.getByRole('button', { name: '保存草稿' }).click()
  await expect(page.getByRole('status')).toContainText('草稿已保存')
  expect(await schema()).toContain('cost_price')
  await page.getByRole('button', { name: '预览发布' }).click()
  await expect(page.getByRole('dialog')).toContainText('Product.cost_price')
  await page.getByRole('button', { name: '确认发布' }).click()
  await expect(page.getByRole('status')).toContainText('配置已发布')
  expect(await schema()).not.toContain('cost_price')
  await page.getByRole('tab', { name: '关系', exact: true }).click()
  await page.getByLabel('公开字段名').fill('category')
  await select(page, '来源列', 'category_id')
  await select(page, '目标表', 'categories')
  await page.getByRole('button', { name: '添加关系' }).click()
  await page.getByRole('button', { name: '预览发布' }).click()
  await page.getByRole('button', { name: '确认发布' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const result = await (
    await request.post('/graphql', { data: { query: '{listProduct{category{name}}}' } })
  ).json()
  expect(result.data.listProduct).toEqual([{ category: { name: '文具' } }])
  await page.getByRole('button', { name: '版本历史', exact: true }).click()
  await page.getByRole('button', { name: '回滚到此版' }).last().click()
  await page.getByRole('button', { name: '确认发布' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  expect(await schema()).not.toContain('category')
})
test('手机深链接和无权限目录', async ({ page, request }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/console/resources')
  await page.getByRole('button', { name: '导航与数据表' }).click()
  await page.getByRole('button', { name: 'products', exact: true }).click()
  await expect(page.getByRole('heading', { name: 'products' })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
  const r = await request.post('/graphql', {
    headers: { 'X-Test-Actor': 'viewer' },
    data: { query: '{engineCatalog(module:"catalog"){name}}' },
  })
  expect((await r.json()).errors[0].message).toContain('denied')
})
test('手机编辑、版本冲突、无效配置不发布', async ({ page, request }) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.goto('/tools/gql/console/settings')
  await expect(page.getByRole('heading', { name: '模块配置' })).toBeVisible()
  await page.getByLabel('订阅刷新间隔（毫秒）').fill('1')
  await page.getByRole('button', { name: '预览发布' }).click()
  await expect(page.getByRole('alert')).toContainText('refresh')
  await page.getByLabel('订阅刷新间隔（毫秒）').fill('1500')
  const post = async (query: string) =>
    (await (await request.post('/graphql', { data: { query } })).json()).data
  const head = (await post('{engineConfig(module:"catalog"){revision}}')).engineConfig.revision
  await post(
    'mutation{saveEngineConfigDraft(input:{module:"catalog",expectedRevision:"' +
      head +
      '",document:{}}){revision}}',
  )
  await page.getByRole('button', { name: '保存草稿' }).click()
  await expect(page.getByRole('alert')).toContainText('其他管理员')
})

test('无外键中间表支持双向查询及集合写入', async ({ page, request }) => {
  await page.goto('/console/resources/products')
  await page.getByRole('tab', { name: '关系', exact: true }).click()
  await select(page, '关系类型', '多对多')
  await page.getByLabel('公开字段名').fill('tags')
  await select(page, '中间表', 'product_tags')
  await select(page, '中间表来源列', 'product_id')
  await select(page, '中间表目标列', 'tag_id')
  await select(page, '目标表', 'tags')
  await page.getByLabel('反向字段名').fill('products')
  await page.getByLabel('集合写入动作（可选）').fill('setProductTags')
  await page.getByRole('button', { name: '添加关系' }).click()
  await page.getByRole('button', { name: '预览发布' }).click()
  await expect(page.getByRole('dialog')).toContainText('Mutation.setProductTags')
  await page.getByRole('button', { name: '确认发布' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  const run = async (query: string) => await (await request.post('/graphql', { data: { query } })).json()
  const read = '{listProduct{tags{name}} listTag{products{name}}}'
  expect((await run(read)).data).toEqual({
    listProduct: [{ tags: [{ name: '新品' }] }],
    listTag: [{ products: [{ name: '铅笔' }] }],
  })
  expect((await run('mutation{setProductTags(id:"1",ids:[])}')).errors).toBeUndefined()
  expect((await run(read)).data.listProduct[0].tags).toEqual([])
})

test('子路径离线加载标志、图标和字段规则，支持多选及恢复继承', async ({ page, baseURL }) => {
  const external: string[] = []
  await page.route(/^https?:/, async (route) => {
    const origin = new URL(route.request().url()).origin
    if (origin === baseURL) return route.continue()
    external.push(origin)
    await route.abort()
  })
  await page.goto('/tools/gql/console/resources/products')
  await expect(page.getByRole('img', { name: 'GQL2SQL' })).toBeVisible()
  expect(
    await page.getByRole('img', { name: 'GQL2SQL' }).evaluate((img) => (img as HTMLImageElement).naturalWidth),
  ).toBeGreaterThan(0)
  await expect(page.locator('nav button svg').first()).toBeVisible()
  await page.getByRole('tab', { name: '规则', exact: true }).click()
  await select(page, '可写字段模式', '指定范围')
  await expect(page.getByLabel('可写字段模式')).toHaveCSS('height', '38px')
  await expect(page.getByLabel('可写字段选项')).toHaveCSS('height', '38px')
  await page.getByLabel('可写字段选项').click()
  await page
    .getByRole('listbox', { name: '可写字段选项' })
    .getByRole('option', { name: 'name', exact: true })
    .click()
  await page.keyboard.press('Escape')
  await expect(page.getByLabel('可写字段选项')).toContainText('name')
  await select(page, '可写字段模式', '继承')
  await expect(page.getByLabel('可写字段选项')).toHaveCount(0)
  expect(external).toEqual([])
})
