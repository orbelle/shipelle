import { test, expect } from '@playwright/test';

const app = process.env.SHIPELLE_AGENT_APP ?? 'hello';
const shots = process.env.SHIPELLE_AGENT_OUTPUT_DIR ?? 'test-results/live';

test('the agent key reads the app Secrets table and Settings read-only, and is refused every write and the API', async ({ page, request }) => {
  await page.goto('/');
  await expect(page.getByTestId('me')).toHaveText('agent (read-only key)');

  await page.goto(`/apps/${app}`);
  const table = page.getByTestId('secrets');
  await expect(table.locator('thead th')).toHaveText(['Key', 'Setting']);
  await expect(table.getByTestId('access-default-text')).toContainText('Default for keys left Inherited');
  const rows = table.getByTestId('secret');
  const n = await rows.count();
  for (let i = 0; i < n; i++) {
    await expect(rows.nth(i).getByTestId('secret-setting-text')).toHaveText(/^(Inherited \((all|operator only)\)|Operator only)$/);
  }
  await expect(page.locator('form[action$="/secrets-access"]')).toHaveCount(0);
  console.log(`app ${app}: Secrets table, ${n} rows read`);
  await page.screenshot({ path: `${shots}/agent-app.png`, fullPage: true });

  await page.goto('/settings');
  await expect(page.getByTestId('effective-value')).toHaveText(/^(allowed|denied)$/);
  await expect(page.getByTestId('settings-readonly')).toBeVisible();
  const global = page.getByTestId('global-access');
  await expect(global.locator('thead th')).toHaveText(['Key', 'Setting']);
  await expect(page.locator('form[action^="/settings"]')).toHaveCount(0);
  console.log(`settings: effective ${await page.getByTestId('effective-value').textContent()}, global table ${await global.getByTestId('secret').count()} rows read`);
  await page.screenshot({ path: `${shots}/agent-settings.png`, fullPage: true });

  const restart = await request.post(`/apps/${app}/restart`, { form: { confirm: app }, headers: { Origin: new URL(page.url()).origin } });
  expect(restart.status()).toBe(403);
  const api = await request.get('/v1/apps', { headers: { 'X-Shipelle-Client': 'e2e' } });
  expect(api.status()).toBe(401);
});
