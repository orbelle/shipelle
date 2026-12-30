import { test, expect, type Page } from '@playwright/test';
import { execFileSync } from 'node:child_process';

const fake = `http://${process.env.SHIPELLE_E2E_FAKE_HOST}`;
const crossSite = process.env.SHIPELLE_E2E_CROSS_SITE ?? fake.replace('127.0.0.1', 'localhost');

async function appState(page: Page) {
  const r = await page.request.get(`${fake}/debug/app/e2e-app`);
  expect(r.ok()).toBeTruthy();
  return r.json();
}

async function signIn(page: Page) {
  const home = await page.goto('/');
  expect(home?.headers()['referrer-policy']).toBe('same-origin');
  await page.getByTestId('sign-in').click();
  await expect(page).toHaveURL(/^http:\/\/fakeazure:8090\/clerk\/oauth\/authorize\?/);
  await page.getByRole('link', { name: 'Continue as dev@example.com' }).click();
  await expect(page).toHaveURL(/\/$/);
  await expect(page.getByRole('heading', { name: 'Apps' })).toBeVisible();
  await expect(page.getByTestId('me')).toHaveText('dev@example.com');
}

test.describe.configure({ mode: 'serial' });

test('sign in, act on an app and sign out in a browser', async ({ page, browser, baseURL }) => {
  await signIn(page);
  await expect(page.getByRole('link', { name: 'e2e-app', exact: true })).toBeVisible();
  await expect(page.getByTestId('build-version')).toContainText('shipelle v9.9.9');

  await page.getByRole('link', { name: 'e2e-app', exact: true }).click();
  await expect(page).toHaveURL(/\/apps\/e2e-app$/);
  await expect(page.getByTestId('revision').filter({ has: page.locator('td:nth-child(3)', { hasText: /^active$/ }) })).toHaveCount(1);
  await expect(page.getByTestId('revision').filter({ has: page.locator('td:nth-child(3)', { hasText: /^inactive$/ }) })).not.toHaveCount(0);
  const scale = page.getByTestId('scale');
  await scale.getByLabel('min').fill('1');
  await scale.getByLabel('max').fill('2');
  await scale.getByRole('button', { name: 'Scale' }).click();
  await expect(page).toHaveURL(/\/apps\/e2e-app\?done=scale$/);
  await expect(page.getByTestId('notice')).toHaveText('Scale requested.');
  const scaled = await appState(page);
  expect([scaled.min, scaled.max]).toEqual([1, 2]);

  const restart = page.getByTestId('restart');
  await restart.getByRole('checkbox').check();
  await restart.getByRole('button', { name: 'Restart' }).click();
  await expect(page.getByTestId('notice')).toHaveText('Restart requested.');
  expect((await appState(page)).restarts).toBe(scaled.restarts + 1);

  const session = (await page.context().cookies()).find((c) => c.name === 'shipelle_session');
  expect(session).toBeTruthy();

  await page.getByRole('button', { name: 'Sign out' }).click();
  await expect(page).toHaveURL(`${baseURL}/signed-out`);
  await expect(page.getByRole('heading', { name: 'Signed out' })).toBeVisible();

  await page.goto('/');
  await expect(page.getByTestId('sign-in')).toBeVisible();
  await expect(page.getByTestId('me')).toHaveCount(0);
  await expect(page.getByTestId('install')).toHaveCount(0);
  await page.goto('/landing');
  await expect(page).toHaveURL(`${baseURL}/`);
  await expect(page.getByTestId('sign-in')).toBeVisible();
  await page.goto('/apps/e2e-app');
  await expect(page).toHaveURL(`${baseURL}/`);
  await expect(page.getByTestId('sign-in')).toBeVisible();

  const replay = await browser.newContext();
  await replay.addCookies([session!]);
  const old = await replay.newPage();
  await old.goto(`${baseURL}/`);
  await expect(old.getByTestId('sign-in')).toBeVisible();
  await expect(old.getByTestId('me')).toHaveCount(0);
  await replay.close();
});

test('the apps list filters by a tag chip and by free text', async ({ page }) => {
  await signIn(page);
  const input = page.getByTestId('filter-input');
  await expect(input).toHaveValue('active:yes order:name');
  await expect(page.getByTestId('filter-chip')).toHaveText(['active:yes ×', 'order:name ×']);
  await expect(page.getByTestId('apps-count')).toHaveText(/^\d+ \/ \d+$/);
  const inputBox = (await input.boundingBox())!;
  const mainBox = (await page.locator('main').boundingBox())!;
  expect(Math.abs(inputBox.width - mainBox.width)).toBeLessThanOrEqual(2);
  const countBox = (await page.getByTestId('apps-count').boundingBox())!;
  expect(countBox.x).toBeGreaterThan(inputBox.x + inputBox.width / 2);
  expect(countBox.x + countBox.width).toBeLessThanOrEqual(inputBox.x + inputBox.width);
  expect(countBox.y).toBeGreaterThanOrEqual(inputBox.y);
  expect(countBox.y + countBox.height).toBeLessThanOrEqual(inputBox.y + inputBox.height);
  const chipsBox = (await page.getByTestId('filter-chips').boundingBox())!;
  expect(chipsBox.y).toBeGreaterThanOrEqual(inputBox.y + inputBox.height);
  await expect(page.getByTestId('filter-chips').getByTestId('filter-all')).toHaveText('Clear filter');
  await expect(page.getByTestId('apps-scroll').locator('thead th')).toHaveText(['App', 'URL / replicas / image']);
  await expect(page.getByTestId('protected')).toHaveCount(0);
  const row = page.getByTestId('app-row').filter({ has: page.getByRole('link', { name: 'e2e-app', exact: true }) });
  await expect(row.getByTestId('detail')).toHaveText(/^url:\s*replicas: \d+\s*image: \S+e2e-app:1\.0\.0$/);
  await expect(page.getByTestId('rows')).not.toContainText('revision');
  await expect(page.getByTestId('rows')).not.toContainText('e2e-app--r1');
  const chip = row.getByTestId('tag').filter({ hasText: /^access:/ });
  const tag = (await chip.textContent())!.trim();
  await chip.click();
  await expect(input).toHaveValue(`active:yes order:name ${tag}`);
  await expect(page.getByTestId('filter-chip')).toHaveText(['active:yes ×', 'order:name ×', `${tag} ×`]);
  await expect(row).toBeVisible();
  await page.getByTestId('filter-chip').filter({ hasText: tag }).click();
  await expect(input).toHaveValue('active:yes order:name');
  await input.fill('no-app-has-this-name');
  await input.press('Enter');
  await expect(page.getByTestId('app-row')).toHaveCount(0);
  await expect(page.getByText('No apps match this filter.')).toBeVisible();
  await page.getByTestId('filter-all').click();
  await expect(input).toHaveValue('');
  await expect(row).toBeVisible();
});

test('an app tag from deploy/app.toml is a chip that filters the apps list', async ({ page }) => {
  await signIn(page);
  const input = page.getByTestId('filter-input');
  const row = page.getByTestId('app-row').filter({ has: page.getByRole('link', { name: 'e2e-app', exact: true }) });
  const chip = row.getByTestId('tag').filter({ hasText: /^group:e2e$/ });
  await expect(chip).toBeVisible();
  await chip.click();
  await expect(input).toHaveValue('active:yes order:name group:e2e');
  await expect(page.getByTestId('filter-chip')).toHaveText(['active:yes ×', 'order:name ×', 'group:e2e ×']);
  const rows = page.getByTestId('app-row');
  await expect(row).toBeVisible();
  const n = await rows.count();
  expect(n).toBeGreaterThan(0);
  await expect(rows.filter({ has: page.getByTestId('tag').filter({ hasText: /^group:e2e$/ }) })).toHaveCount(n);
  await input.fill('group:none');
  await input.press('Enter');
  await expect(rows).toHaveCount(0);
});

test('active:yes lists only apps running a replica now, and an address carries no access note', async ({ page }) => {
  await signIn(page);
  const input = page.getByTestId('filter-input');
  const row = page.getByTestId('app-row').filter({ has: page.getByRole('link', { name: 'e2e-app', exact: true }) });
  await expect(row.getByTestId('tag').filter({ hasText: /^access:internal$/ })).toBeVisible();
  await expect(row.getByTestId('detail')).toHaveText(/^url:\s*replicas:/);
  await expect(row.getByTestId('list-url')).toHaveCount(0);
  await expect(page.getByTestId('rows')).not.toContainText('private (Entra sign-in)');
  const idle = async (on: boolean) => expect((await page.request.post(`${fake}/debug/app/e2e-app/idle?on=${on}`)).status()).toBe(204);
  await idle(true);
  try {
    await page.goto('/');
    await page.getByTestId('refresh-button').click();
    await expect(input).toHaveValue('active:yes order:name');
    await expect(row).toHaveCount(0, { timeout: 15_000 });
    await input.fill('active:no');
    await input.press('Enter');
    await expect(row).toBeVisible();
    await expect(row.getByTestId('tag').filter({ hasText: /^active:/ })).toHaveText('active:no');
    await expect(row.getByTestId('detail')).toContainText('replicas: 0');
  } finally {
    await idle(false);
  }
  await page.goto('/');
  await page.getByTestId('refresh-button').click();
  await expect(row).toBeVisible({ timeout: 15_000 });
  await expect(row.getByTestId('tag').filter({ hasText: /^active:/ })).toHaveText('active:yes');
});

test('a cross-site form post is refused and the session is kept', async ({ page, baseURL }) => {
  await signIn(page);
  const csrf = await page.locator('input[name="csrf"]').first().inputValue();
  await page.route(`${crossSite}/cross-site`, (route) =>
    route.fulfill({
      contentType: 'text/html',
      body: `<!doctype html><form method="post" action="${baseURL}/logout"><input type="hidden" name="csrf" value="${csrf}"><button type="submit">Go</button></form>`,
    }),
  );
  await page.goto(`${crossSite}/cross-site`);
  const [answer] = await Promise.all([
    page.waitForResponse((r) => r.url() === `${baseURL}/logout`),
    page.getByRole('button', { name: 'Go' }).click(),
  ]);
  expect(answer.status()).toBe(403);
  await expect(page.getByText('Cross-origin request refused.')).toBeVisible();

  await page.goto('/');
  await expect(page.getByTestId('me')).toHaveText('dev@example.com');
});

function serverStarted(compose: string) {
  const id = execFileSync('docker', ['compose', '-f', compose, 'ps', '-q', 'server']).toString().trim();
  return execFileSync('docker', ['inspect', '-f', '{{.State.StartedAt}}', id]).toString().trim();
}

test('a shipelle-server restart keeps the browser signed in', async ({ page }) => {
  const compose = process.env.SHIPELLE_E2E_COMPOSE ?? '';
  expect(compose, 'SHIPELLE_E2E_COMPOSE names the e2e compose file').not.toBe('');
  await signIn(page);
  const cookie = (await page.context().cookies()).find((c) => c.name === 'shipelle_session');
  expect(cookie?.httpOnly).toBe(true);
  expect(cookie?.sameSite).toBe('Lax');

  const started = serverStarted(compose);
  execFileSync('docker', ['compose', '-f', compose, 'restart', 'server'], { stdio: 'pipe' });
  expect(serverStarted(compose)).not.toBe(started);
  await expect
    .poll(async () => (await page.request.get('/healthz').catch(() => null))?.ok() ?? false, { timeout: 60_000 })
    .toBe(true);

  await page.goto('/');
  await expect(page.getByTestId('me')).toHaveText('dev@example.com');
  await page.getByRole('link', { name: 'e2e-app', exact: true }).click();
  await expect(page).toHaveURL(/\/apps\/e2e-app$/);
  await expect(page.getByTestId('me')).toHaveText('dev@example.com');
});


test('sign-in lands on the apps page; the install page is the header link', async ({ page, baseURL }) => {
  await signIn(page);
  await expect(page.getByTestId('install-command')).toHaveCount(0);
  await page.getByTestId('install-link').click();
  await expect(page).toHaveURL(`${baseURL}/install`);
  await expect(page.getByTestId('install-command')).toBeVisible();
  await page.getByTestId('apps-link').click();
  await expect(page).toHaveURL(`${baseURL}/`);
  await page.goto('/landing');
  await expect(page).toHaveURL(`${baseURL}/`);
  await expect(page.getByRole('heading', { name: 'Apps' })).toBeVisible();
});

test('the apps page uses 80% of the width, capped and centred, and the table scrolls on a narrow screen', async ({ page }) => {
  await signIn(page);
  const main = page.locator('main');
  await page.setViewportSize({ width: 1920, height: 1080 });
  let box = await main.boundingBox();
  expect(Math.abs(box!.width - 1536)).toBeLessThanOrEqual(2);
  expect(Math.abs(box!.x - 192)).toBeLessThanOrEqual(2);
  await page.setViewportSize({ width: 3840, height: 2160 });
  box = await main.boundingBox();
  expect(Math.abs(box!.width - 1600)).toBeLessThanOrEqual(2);
  expect(Math.abs(box!.x - 1120)).toBeLessThanOrEqual(2);
  await page.setViewportSize({ width: 480, height: 900 });
  const scroll = page.getByTestId('apps-scroll');
  const sizes = await scroll.evaluate((el) => ({ scroll: el.scrollWidth, client: el.clientWidth, table: el.querySelector('table')!.getBoundingClientRect().width }));
  expect(sizes.scroll).toBeGreaterThan(sizes.client);
  expect(sizes.table).toBeGreaterThanOrEqual(960);
});

async function setHealth(page: Page, health: string) {
  const r = await page.request.post(`${fake}/debug/app/e2e-app/health?health=${health}`);
  expect(r.status()).toBe(204);
}

test('an app page shows its load, and says so when the metrics are missing', async ({ page }) => {
  await signIn(page);
  await page.goto('/apps/e2e-app');
  await expect(page.getByTestId('load-requests')).toHaveText('3456');
  await expect(page.getByTestId('load-errors')).toHaveText('12 (status 5xx)');
  await expect(page.getByTestId('load-response-time')).toHaveText('84 ms average, 84 ms highest');
  await expect(page.getByTestId('load-cpu')).toHaveText('0.120 cores average, 0.120 cores highest');
  await expect(page.getByTestId('load-memory')).toHaveText('180 MiB average, 180 MiB highest');
  await expect(page.getByTestId('load-replicas')).toHaveText('2 at most in one revision');
  const down = async (on: boolean) => expect((await page.request.post(`${fake}/debug/metrics-down?on=${on}`)).status()).toBe(204);
  await down(true);
  try {
    await page.reload();
    await expect(page.getByTestId('load-missing')).toContainText('The metrics are missing');
    await expect(page.getByTestId('revision')).not.toHaveCount(0);
  } finally {
    await down(false);
  }
  await page.route('**/apps/e2e-app/load?part=1', (route) => route.abort());
  await page.reload();
  await expect(page.getByTestId('load-box')).toHaveText('The metrics are missing.');
});

test('a health change reaches an open app page by SSE, with no reload and no click', async ({ page }) => {
  await signIn(page);
  await page.getByRole('link', { name: 'e2e-app', exact: true }).click();
  await expect(page).toHaveURL(/\/apps\/e2e-app$/);
  await expect(page.getByTestId('live-state')).toHaveText('live');
  const health = page.getByTestId('state').getByTestId('health').first();
  await expect(health).toHaveText('Healthy');
  await page.evaluate(() => { (window as any).__notReloaded = true; });
  const stopConfirm = page.getByTestId('stop').getByRole('checkbox');
  await stopConfirm.check();
  await page.getByTestId('scale').getByLabel('max').fill('3');
  await setHealth(page, 'Unhealthy');
  try {
    await expect(health).toHaveText('Unhealthy', { timeout: 25_000 });
    expect(await page.evaluate(() => (window as any).__notReloaded)).toBe(true);
    await expect(stopConfirm).toBeChecked();
    await expect(page.getByTestId('scale').getByLabel('max')).toHaveValue('3');
    await expect(page.getByTestId('scale').getByLabel('max')).toBeFocused();
    await expect(page.getByTestId('restart').getByRole('checkbox')).not.toBeChecked();
    await page.screenshot({ path: 'test-results/sse-unhealthy.png', fullPage: true });
  } finally {
    await setHealth(page, '');
  }
  await expect(health).toHaveText('Healthy', { timeout: 25_000 });
  expect(await page.evaluate(() => (window as any).__notReloaded)).toBe(true);
});

async function collected(page: Page, path: string, text: string) {
  await expect
    .poll(async () => (await page.request.get(path)).text(), { timeout: 25_000 })
    .toContain(text);
}

for (const { path, part, before, after } of [
  { path: '/?f=e2e-app', part: 'rows', before: 'health:healthy', after: 'health:unhealthy' },
  { path: '/apps/e2e-app', part: 'state', before: '>Healthy<', after: '>Unhealthy<' },
]) {
  test(`a change collected before the stream opens reaches the ${part} of the page`, async ({ page }) => {
    await signIn(page);
    const partPath = `${path}${path.includes('?') ? '&' : '?'}part=${part}`;
    await collected(page, partPath, before);
    let open = () => {};
    const held = new Promise<void>((resolve) => { open = resolve; });
    await page.route(/\/events(\?|$)/, async (route) => {
      await held;
      await route.continue();
    });
    await page.goto(path);
    const shown = page.getByTestId(part);
    const health = part === 'rows' ? shown.getByTestId('tag').filter({ hasText: /^health:/ }) : shown.getByTestId('health').first();
    await expect(health).toHaveText(/^(health:h|H)ealthy$/);
    await page.evaluate(() => { (window as any).__notReloaded = true; });
    await setHealth(page, 'Unhealthy');
    try {
      await collected(page, partPath, after);
      await expect(health).toHaveText(/^(health:h|H)ealthy$/);
      open();
      await expect(health).toHaveText(/^(health:u|U)nhealthy$/, { timeout: 15_000 });
      expect(await page.evaluate(() => (window as any).__notReloaded)).toBe(true);
    } finally {
      open();
      await setHealth(page, '');
    }
    await collected(page, partPath, before);
  });
}

test('Refresh starts one collect under repeated clicks and updates the list in place', async ({ page }) => {
  await page.clock.install({ time: 0 });
  await signIn(page);
  const path = '/?f=e2e-app';
  const partPath = `${path}&part=rows`;
  await collected(page, partPath, 'health:healthy');
  let open = () => {};
  const held = new Promise<void>((resolve) => { open = resolve; });
  await page.route(/\/events(\?|$)/, async (route) => {
    await held;
    await route.continue();
  });
  let posts = 0;
  page.on('request', (r) => {
    if (r.url().endsWith('/refresh') && r.method() === 'POST') posts++;
  });
  await page.goto(path);
  await page.clock.pauseAt(24 * 60 * 60 * 1000);
  const button = page.getByTestId('refresh-button');
  const health = page.getByTestId('rows').getByTestId('tag').filter({ hasText: /^health:/ });
  await expect(health).toHaveText('health:healthy');
  await page.evaluate(() => { (window as any).__notReloaded = true; });
  await setHealth(page, 'Unhealthy');
  try {
    for (let i = 0; i < 5; i++) {
      await button.click({ force: true });
    }
    await expect(page.getByTestId('live-state')).toHaveText(/^(collect \d+ started|joined collect \d+)$/);
    await collected(page, partPath, 'health:unhealthy');
    await expect(button).toBeDisabled();
    await expect(health).toHaveText('health:healthy');
    open();
    await expect(health).toHaveText('health:unhealthy', { timeout: 15_000 });
    await expect(button).toBeEnabled();
    expect(posts).toBe(1);
    expect(await page.evaluate(() => (window as any).__notReloaded)).toBe(true);
    await page.screenshot({ path: 'test-results/refresh.png', fullPage: true });
  } finally {
    open();
    await setHealth(page, '');
  }
  await collected(page, partPath, 'health:healthy');
});

test('the app Secrets section is a table whose rows are Inherited or Operator only, and the agent setting is chosen on Settings', async ({ page, baseURL }) => {
  await signIn(page);
  await page.goto('/apps/e2e-app');
  const table = page.getByTestId('secrets');
  await expect(table.locator('thead th')).toHaveText(['Key', 'Setting']);
  const row = () => page.locator('[data-testid="secret"][data-name="api-key"]');
  const setting = () => row().getByTestId('secret-setting');
  await expect(row()).toHaveCount(1);
  await expect(row().getByTestId('operator-only')).toHaveCount(0);
  await expect(setting().locator('option:checked')).toHaveText('Inherited (all)');
  await setting().selectOption('operator');
  await row().getByTestId('secret-save').click();
  await expect(page).toHaveURL(/\/apps\/e2e-app\?done=access$/);
  await expect(page.getByTestId('notice')).toHaveText('Secret access saved.');
  await expect(setting().locator('option:checked')).toHaveText('Operator only');
  await expect(row().getByTestId('operator-only')).toBeVisible();
  await setting().selectOption('all');
  await row().getByTestId('secret-save').click();
  await expect(setting().locator('option:checked')).toHaveText('Inherited (all)');
  await expect(row().getByTestId('operator-only')).toHaveCount(0);
  const def = page.getByTestId('access-default');
  await def.getByTestId('access-default-select').selectOption('operator');
  await def.getByRole('button', { name: 'Save' }).click();
  await expect(setting().locator('option:checked')).toHaveText('Inherited (operator only)');
  await expect(row().getByTestId('operator-only')).toBeVisible();
  await page.screenshot({ path: 'test-results/secrets-table.png', fullPage: true });
  await page.getByTestId('access-default').getByTestId('access-default-select').selectOption('all');
  await page.getByTestId('access-default').getByRole('button', { name: 'Save' }).click();
  await expect(setting().locator('option:checked')).toHaveText('Inherited (all)');

  await page.getByTestId('settings-link').click();
  await expect(page).toHaveURL(`${baseURL}/settings`);
  await expect(page.getByTestId('effective-value')).toHaveText('allowed');
  await expect(page.getByTestId('company-readonly')).toBeVisible();
  const mine = page.getByTestId('user-setting');
  await mine.locator('input[value="deny"]').check();
  await mine.getByRole('button', { name: 'Save' }).click();
  await expect(page).toHaveURL(/\/settings\?done=user$/);
  await expect(page.getByTestId('effective-value')).toHaveText('denied');
  await expect(page.getByTestId('effective')).toContainText('your setting');
  await page.getByTestId('user-setting').locator('input[value="default"]').check();
  await page.getByTestId('user-setting').getByRole('button', { name: 'Save' }).click();
  await expect(page.getByTestId('effective-value')).toHaveText('allowed');
  await expect(page.getByTestId('global-access')).toBeVisible();
  await expect(page.getByTestId('global-access').locator('thead th')).toHaveText(['Key', 'Setting']);
});
