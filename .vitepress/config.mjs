import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import { withMermaid } from 'vitepress-plugin-mermaid'

const logoFile = readFileSync(new URL('../public/gql2sql.svg', import.meta.url))
const logoVersion = createHash('sha256').update(logoFile).digest('hex').slice(0, 12)
const logoPath = `/gql2sql.svg?v=${logoVersion}`
const base = '/gql2sql/'

const repository = 'https://github.com/ichaly/gql2sql'
const sourceRoot = repository + '/blob/main/'
const sidebar = [
  ['开始使用', [['项目概览', '/'], ['运行示例', '/examples/README'], ['无头 CMS','cms'], ['CMS 设计参考', 'headless-cms-references'], ['配置控制台', 'console'], ['版本存储与接口', 'config-storage'], ['表发现与配置', 'discovery']]],
  ['开发计划与规格', [['阶段与用例目录', 'spec/README'], ['设计基线', 'spec/00-principles'], ['命名与类型', 'spec/01-naming'], ['校验模型', 'spec/schema'], ['能力差异', 'spec/22-compatibility'], ['Directus 功能对照', 'spec/23-directus']]],
  ['查询与关系', [['CRUD 与分页', 'operations'], ['分组与统计', 'stats'], ['本地关联', 'relations'], ['中间表多对多', 'many'], ['关系管理接口', 'admin']]],
  ['数据库', [['数据库元数据', 'catalog'], ['PostgreSQL', 'postgres'], ['MySQL', 'mysql'], ['SQLite', 'sqlite'], ['GORM 与事务', 'transactions']]],
  ['权限与集成', [['身份与租户', 'policy'], ['Casbin 权限', 'auth'], ['扩展字段与业务动作', 'extensions'], ['HTTP 接口', 'http'], ['快照订阅', 'subscriptions'], ['网关组合', 'gateway']]],
  ['缓存与实现', [['查询缓存', 'cache'], ['数据修订时钟', 'change'], ['源码导读', 'source'], ['验证记录', 'verification'], ['GraphJin 用例对照', 'graphjin-compatibility'], ['GraphJin 操作与自省', 'graphjin-operations'], ['GraphJin 逐例索引', 'graphjin-cases'], ['AdventureWorks 业务查询', 'adventureworks']]]
].map(([text, pages]) => ({
  text,
  items: pages.map(([text, link]) => ({ text, link: link.startsWith('/') ? link : '/docs/' + link }))
}))

export default withMermaid({
  mermaid: { htmlLabels: false, flowchart: { nodeSpacing: 18, rankSpacing: 32, padding: 10 } },
  title: 'gql2sql',
  description: '从已有数据库生成 GraphQL schema 的 Go 引擎',
  lang: 'zh-CN',
  base,
  head: [['link', { rel: 'icon', type: 'image/svg+xml', href: base.slice(0, -1) + logoPath }]],
  vite: { optimizeDeps: { entries: [], include: ['mermaid'] } },
  srcExclude: ['AGENTS.md', 'out/**', 'extensions/console/**', 'examples/cms/ui/**', 'tests/graphjin/**', 'tests/.cache/**', 'tests/node_modules/**', 'tests/test-results/**'],
  rewrites: { 'README.md': 'index.md' },
  markdown: {
    config(md) {
      const renderLink = md.renderer.rules.link_open
      md.renderer.rules.link_open = (tokens, index, options, env, renderer) => {
        const token = tokens[index]
        const href = token.attrGet('href')
        // 仓库中的相对源码链接在文档站上跳到 GitHub 对应文件。
        if (href && !/^(?:[a-z]+:|\/\/|#)/i.test(href)) {
          const file = new URL(href, sourceRoot + env.relativePath)
          if (file.origin + file.pathname === sourceRoot + 'README.md') {
            token.attrSet('href', '/' + file.hash)
          } else if (/\.(go|sh|conf|svg|py|tsv|graphql|vue|ts|mjs)$/.test(file.pathname)) {
            token.attrSet('href', file.href)
          }
        }
        return renderLink(tokens, index, options, env, renderer)
      }
    }
  },
  themeConfig: {
    logo: { src: logoPath, alt: '' },
    nav: [
      { text: '文档', link: '/' },
      { text: '示例', link: '/examples/README' },
      { text: 'Gitee', link: 'https://gitee.com/ichaly/gql2sql' },
      { text: 'GitHub', link: repository }
    ],
    sidebar,
    search: {
      provider: 'local',
      options: {
        miniSearch: {
          options: {
            tokenize(text) {
              // MiniSearch 按前缀匹配，为连续中文的每个字建立检索起点。
              const terms = text.match(/\p{Script=Han}+|[a-zA-Z0-9_]+/gu) ?? []
              return terms.flatMap(term => {
                if (!/^\p{Script=Han}/u.test(term)) return [term]
                const characters = Array.from(term)
                return characters.map((_, index) => characters.slice(index).join(''))
              })
            }
          }
        },
        translations: {
          button: { buttonText: '搜索文档', buttonAriaLabel: '搜索文档' },
          modal: {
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
    darkModeSwitchLabel: '切换主题'
  }
})
