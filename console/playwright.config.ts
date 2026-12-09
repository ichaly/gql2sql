import { defineConfig } from '@playwright/test'
export default defineConfig({
  testDir: './tests',
  workers: 1,
  use: { baseURL: 'http://127.0.0.1:18473', extraHTTPHeaders: { 'X-Test-Actor': 'editor' } },
  webServer: {
    command: 'go run ./testdata/demo',
    url: 'http://127.0.0.1:18473/console/',
    reuseExistingServer: false,
  },
})
