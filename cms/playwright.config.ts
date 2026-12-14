import { defineConfig } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { join } from 'node:path'
import { tmpdir } from 'node:os'
const env = process.env
const port = 18750
const origin = 'http://127.0.0.1:' + port
env.CMS_TEST_DB ??= join(tmpdir(), 'cms-' + randomUUID() + '.sqlite')
for (const key of [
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
  use: { screenshot: 'only-on-failure', baseURL: origin, viewport: { width: 1360, height: 930 } },
  webServer: {
    command: `cd .. && go run ./examples/cms -addr 127.0.0.1:${port} -db "${env.CMS_TEST_DB}"`,
    url: origin,
    timeout: 150000,
  },
})
