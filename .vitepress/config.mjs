import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { withMermaid } from 'vitepress-plugin-mermaid'

const logoFile = readFileSync(new URL('../public/gql2sql.svg', import.meta.url))
const logoVersion = createHash('sha256').update(logoFile).digest('hex').slice(0, 12)
const logoPath = `/gql2sql.svg?v=${logoVersion}`
const base = '/gql2sql/'

const repository = 'https://github.com/ichaly/gql2sql'
const sourceRoot = repository + '/blob/main/'

function group(text, pages) {
  const items = Object.entries(pages).map(([path, text]) => ({
    text, link: path.startsWith('/') ? path : '/docs/' + path
  }))
  return { text, items }
}

const guide = [
  group('入门指南', {
    '/': '快速开始', 'guide/connect': '接入 Go 项目', discovery: '从表生成 Schema', policy: '身份与权限'
  }),
  group('GraphQL 操作', {
    'guide/read': '查询与筛选', 'guide/page': '排序与游标分页', 'guide/write': '新增、修改与删除',
    relations: '关联查询', many: '多对多关系', stats: '分组与聚合', subscriptions: '实时订阅'
  }),
  group('应用集成', {
    http: 'HTTP 与错误处理', transactions: 'GORM 与事务', auth: 'Casbin 权限', cache: '查询缓存', change: '版本与触发器'
  }),
  group('数据库', { postgres: 'PostgreSQL', mysql: 'MySQL', sqlite: 'SQLite', catalog: '元数据与类型' })
]

const api = [
  group('API 参考', { reference: 'API 速查', operations: '操作与参数', '/README': '项目概览' }),
  group('扩展与管理', {
    extensions: '扩展字段与业务动作', gateway: '网关组合', console: '配置控制台',
    'config-storage': '配置存储与发布', admin: '关系管理接口'
  })
]
const examples = [
  group('示例', { '/examples/README': '商品目录', cms: '无头 CMS', adventureworks: 'AdventureWorks' })
]

const development = [
  group('开发指南', {
    source: '源码导读', 'spec/README': '开发计划与用例', 'spec/00-principles': '设计基线',
    'spec/01-naming': '命名与类型', 'spec/schema': '校验模型', 'spec/core-review': '核心审查'
  }),
  group('测试与验收', {
    '/tests/README': '运行测试', verification: '验证记录', 'spec/v1': 'v1.0 验收', 'spec/v1-performance': '性能基准',
    'spec/sqlite-drivers': '纯 Go 迁移实测'
  }),
  group('能力对照', {
    'spec/graphjin-core': 'GraphJin 核心', 'graphjin-compatibility': '三库用例对照',
    'graphjin-operations': '操作与自省', 'graphjin-cases': '逐例索引', 'spec/22-compatibility': '差异记录',
    'spec/23-directus': 'Directus 功能对照', 'headless-cms-references': 'CMS 设计参考'
  })
]

// 从栏目生成顶部导航、侧栏和选中状态，每个页面只登记一次。
const sidebar = { '/': guide }
const nav = Object.entries({ 指南: guide, 'API 参考': api, 示例: examples, 开发: development }).map(([text, groups]) => {
  const paths = groups.flatMap(group => group.items.map(item => item.link))
  if (groups === development) paths.push('/docs/spec/')
  if (groups !== guide) {
    for (const path of paths) sidebar[path] = groups
  }
  const activeMatch = '^(' + paths.map(path => path.endsWith('/') && path !== '/' ? path : path + '$').join('|') + ')'
  return { text, link: paths[0], activeMatch }
})

export default withMermaid({
  mermaid: { htmlLabels: false, flowchart: { nodeSpacing: 18, rankSpacing: 32, padding: 10 } },
  title: 'gql2sql',
  description: '从已有数据库生成 GraphQL schema 的 Go 引擎',
  lang: 'zh-CN',
  base,
  head: [['link', { rel: 'icon', type: 'image/svg+xml', href: base.slice(0, -1) + logoPath }]],
  vite: { optimizeDeps: { entries: [], include: ['mermaid'] } },
  srcExclude: ['AGENTS.md', 'out/**', 'extensions/console/**', 'examples/cms/ui/**', 'tests/graphjin/**', 'tests/.cache/**', 'tests/node_modules/**', 'tests/test-results/**'],
  markdown: {
    theme: { light: 'github-light-high-contrast', dark: 'github-dark-high-contrast' },
    codeCopyButtonTitle: '复制代码',
    config(md) {
      const renderLink = md.renderer.rules.link_open
      md.renderer.rules.link_open = (tokens, index, options, env, renderer) => {
        const token = tokens[index]
        const href = token.attrGet('href')
        // 仓库中的相对源码链接在文档站上跳到 GitHub 对应文件。
        if (href && !/^(?:[a-z]+:|\/\/|#)/i.test(href)) {
          const file = new URL(href, sourceRoot + env.relativePath)
          if (/\.(go|sh|conf|svg|py|tsv|graphql|vue|ts|mjs)$/.test(file.pathname)) {
            token.attrSet('href', file.href)
          }
        }
        return renderLink(tokens, index, options, env, renderer)
      }
    }
  },
  themeConfig: {
    logo: { src: logoPath, alt: '' },
    nav: [...nav, { text: 'Gitee', link: 'https://gitee.com/ichaly/gql2sql' }],
    socialLinks: [{ icon: 'github', link: repository }],
    sidebar,
    search: {
      provider: 'local',
      options: {
        _render(src, env, md) {
          const html = md.render(src, env)
          if (env.frontmatter?.search === false) return ''
          // 开发记录只索引标题，避免同一用例的历次验收淹没使用指南。
          const path = '/' + env.relativePath.replace(/\.md$/, '')
          if (path.startsWith('/docs/spec/') || sidebar[path] === development) {
            return (html.match(/<h[1-6] .*?<\/h[1-6]>/g) ?? []).join('\n') + '\n'
          }
          return html
        },
        miniSearch: {
          searchOptions: {
            fuzzy: false,
            boost: { title: 8, titles: 2, text: 1 },
            boostDocument(id, term, fields) {
              if (id.includes('/spec/')) return 0.5
              if (id.includes('/guide/') || id.includes('/#')) return 2
              return fields.titles.length ? 1 : 1.8
            }
          },
          options: {
            tokenize(text) {
              // 中文按相邻两字切分，保留 orderBy 等完整标识符。
              const terms = text.match(/\p{Script=Han}+|[a-zA-Z0-9_]+/gu) ?? []
              return terms.flatMap(term => {
                if (term.length < 3 || !/^\p{Script=Han}/u.test(term)) return term
                return Array.from(term.matchAll(/(?=(..))/gu), match => match[1])
              })
            }
          }
        },
        translations: {
          button: { buttonText: '搜索文档', buttonAriaLabel: '搜索文档' },
          modal: {
            displayDetails: '显示详细内容',
            backButtonTitle: '返回',
            noResultsText: '没有找到相关内容',
            resetButtonTitle: '清除搜索',
            footer: { selectText: '选择', navigateText: '切换', closeText: '关闭' }
          }
        }
      }
    },
    outline: { label: '本页目录' },
    docFooter: { prev: '上一篇', next: '下一篇' },
    sidebarMenuLabel: '文档导航',
    returnToTopLabel: '返回顶部',
    darkModeSwitchLabel: '深色模式',
    darkModeSwitchTitle: '切换到深色模式',
    lightModeSwitchTitle: '切换到浅色模式',
    skipToContentLabel: '跳到正文',
    editLink: { pattern: repository + '/edit/main/:path', text: '在 GitHub 上编辑此页' },
    notFound: { title: '没有找到这个页面', quote: '可以搜索文档，或从快速开始继续阅读。', linkText: '返回快速开始' }
  }
})
