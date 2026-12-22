import { defineConfig, devices } from '@playwright/test';

export default defineConfig({
  testDir: '.',
  testIgnore: ['live/**'],
  timeout: 60_000,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  use: {
    ...devices['Desktop Chrome'],
    baseURL: process.env.SHIPELLE_E2E_URL ?? 'http://127.0.0.1:18080',
    headless: true,
    launchOptions: {
      args: [`--host-resolver-rules=MAP fakeazure:8090 ${process.env.SHIPELLE_E2E_FAKE_HOST ?? '127.0.0.1:18090'}`],
    },
  },
});
