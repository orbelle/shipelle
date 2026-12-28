import { defineConfig, devices } from '@playwright/test';

const { SHIPELLE_E2E_URL, SHIPELLE_E2E_FAKE_HOST } = process.env;
if (!SHIPELLE_E2E_URL || !SHIPELLE_E2E_FAKE_HOST) {
  throw new Error('SHIPELLE_E2E_URL and SHIPELLE_E2E_FAKE_HOST are unset: bash tests/e2e/run.sh sets them');
}

export default defineConfig({
  testDir: '.',
  testIgnore: ['live/**'],
  timeout: 60_000,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  use: {
    ...devices['Desktop Chrome'],
    baseURL: SHIPELLE_E2E_URL,
    headless: true,
    launchOptions: {
      args: [`--host-resolver-rules=MAP fakeazure:8090 ${SHIPELLE_E2E_FAKE_HOST}`],
    },
  },
});
