import { defineConfig } from '@playwright/test'
const baseURL = 'http://127.0.0.1:' + (process.env.GQL2SQL_TEST_PORT || '18473')
export default defineConfig({
  testDir: './tests',
  workers: 1,
  use: { baseURL, extraHTTPHeaders: { 'X-Test-Actor': 'editor' } },
  webServer: {
    command: 'go run ./testdata/demo',
    url: baseURL + '/console/',
    reuseExistingServer: false,
  },
})
