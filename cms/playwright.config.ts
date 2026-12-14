import { defineConfig } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
const env = process.env
const port = 18750
env.CMS_SMTP_PORT = String(port + 1)
env.CMS_IMPORT_ORIGINS = 'http://127.0.0.1:' + (port + 2)
const origin = 'http://127.0.0.1:' + port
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
    command: `go -C ../examples/cms run . -addr 127.0.0.1:${port} -db "${env.CMS_TEST_DB}"`,
    url: origin,
    timeout: 150000,
  },
})
