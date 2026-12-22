import { readFileSync } from 'node:fs';
import { defineConfig, devices } from '@playwright/test';

const headerFile = process.env.SHIPELLE_AGENT_HEADER_FILE ?? '';
const header = headerFile ? readFileSync(headerFile, 'utf8').trim() : '';
const [name, ...rest] = header.split(':');

export default defineConfig({
  testDir: './live',
  timeout: 60_000,
  workers: 1,
  retries: 0,
  reporter: [['list']],
  outputDir: process.env.SHIPELLE_AGENT_OUTPUT_DIR ?? 'test-results/live',
  use: {
    ...devices['Desktop Chrome'],
    baseURL: process.env.SHIPELLE_AGENT_BASE_URL,
    headless: true,
    extraHTTPHeaders: header ? { [name.trim()]: rest.join(':').trim() } : {},
  },
});
