import { defineConfig } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
const env = process.env
const port = 18750
// 两个进程使用同一份构建产物，避免测试途中重新编译。
const binary = (env.CMS_TEST_BINARY = `../../out/cms-e2e-${port}`)
env.CMS_SMTP_PORT = String(port + 1)
env.CMS_IMPORT_ORIGINS = 'http://127.0.0.1:' + (port + 2)
const origin = 'http://127.0.0.1:' + port
env.CMS_PUBLIC_URL = origin + '/'
env.CMS_INVITE_URLS = origin + '/'
env.CMS_REGISTER_MODE = 'verify'
env.CMS_REGISTER_URLS = origin + '/ ' + origin + '/registration/'
env.CMS_REGISTER_ROLE = 'reader'
env.CMS_REGISTER_EMAIL_FILTER = JSON.stringify({ regex: '.+@example[.]invalid' })
env.CMS_TEST_DB ??= join(tmpdir(), 'cms-' + randomUUID() + '.sqlite')
for (const key of [
  'CMS_ADMIN_TOKEN',
  'CMS_PUBLISHER_TOKEN',
  'CMS_EDITOR_TOKEN',
  'CMS_READER_TOKEN',
  'CMS_OTHER_TOKEN',
])
  env[key] ??= randomUUID()
export default defineConfig({
  testDir: 'tests',
  workers: 1,
  reporter: 'list',
  use: {
    baseURL: origin,
    viewport: { width: 1360, height: 930 },
  },
  webServer: {
    command: `cd ../examples/cms && go build -tags sqlite_fts5,cms_playwright -o "${binary}" . && exec "${binary}" -addr 127.0.0.1:${port} -db "${env.CMS_TEST_DB}"`,
    url: origin,
    timeout: 150000,
  },
})
