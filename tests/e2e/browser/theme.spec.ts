import { test, expect, type Page } from '@playwright/test';

const html = (page: Page) => page.locator('html');
const stored = (page: Page) => page.evaluate(() => window.localStorage.getItem('shipelle-theme'));
const background = (page: Page) => page.evaluate(() => getComputedStyle(document.body).backgroundColor);

test('with no stored choice the theme follows the OS colour scheme, live', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'dark' });
  await page.goto('/');
  const select = page.getByTestId('theme-select');
  await expect(select).toHaveAccessibleName('Theme');
  await expect(select.locator('option')).toHaveText(['System', 'Light', 'Dark']);
  expect(await select.locator('option').evaluateAll((o) => o.map((e) => (e as HTMLOptionElement).value))).toEqual(['system', 'light', 'dark']);
  await expect(select).toHaveValue('system');
  await expect(html(page)).toHaveAttribute('data-theme', 'dark');
  const dark = await background(page);
  await page.emulateMedia({ colorScheme: 'light' });
  await expect(html(page)).toHaveAttribute('data-theme', 'light');
  expect(await background(page)).not.toBe(dark);
  expect(await stored(page)).toBeNull();
});

test('the control stores the choice, applies it at once and keeps it over a reload', async ({ page }) => {
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto('/');
  const select = page.getByTestId('theme-select');
  const light = await background(page);
  await select.selectOption('dark');
  await expect(html(page)).toHaveAttribute('data-theme', 'dark');
  expect(await stored(page)).toBe('dark');
  expect(await background(page)).not.toBe(light);
  await page.reload();
  await expect(select).toHaveValue('dark');
  await expect(html(page)).toHaveAttribute('data-theme', 'dark');

  await page.emulateMedia({ colorScheme: 'dark' });
  await select.selectOption('light');
  await expect(html(page)).toHaveAttribute('data-theme', 'light');
  expect(await stored(page)).toBe('light');
  await page.reload();
  await expect(select).toHaveValue('light');
  await expect(html(page)).toHaveAttribute('data-theme', 'light');

  await select.selectOption('system');
  expect(await stored(page)).toBe('system');
  await expect(html(page)).toHaveAttribute('data-theme', 'dark');
  await page.emulateMedia({ colorScheme: 'light' });
  await expect(html(page)).toHaveAttribute('data-theme', 'light');
});

test('a stored theme is set before the body is parsed', async ({ page }) => {
  await page.addInitScript(() => {
    window.localStorage.setItem('shipelle-theme', 'dark');
    new MutationObserver((records, observer) => {
      for (const r of records) {
        if (r.attributeName === 'data-theme') {
          (window as unknown as { themeSet: unknown }).themeSet = { theme: document.documentElement.getAttribute('data-theme'), bodyParsed: document.body !== null };
          observer.disconnect();
        }
      }
    }).observe(document, { subtree: true, attributes: true, attributeFilter: ['data-theme'] });
  });
  await page.emulateMedia({ colorScheme: 'light' });
  await page.goto('/');
  expect(await page.evaluate(() => (window as unknown as { themeSet: unknown }).themeSet)).toEqual({ theme: 'dark', bodyParsed: false });
});

test('a choice made in one tab reaches the other open tabs', async ({ context }) => {
  const one = await context.newPage();
  const two = await context.newPage();
  await one.emulateMedia({ colorScheme: 'light' });
  await two.emulateMedia({ colorScheme: 'light' });
  await one.goto('/');
  await two.goto('/');
  await one.getByTestId('theme-select').selectOption('dark');
  await expect(html(two)).toHaveAttribute('data-theme', 'dark');
  await expect(two.getByTestId('theme-select')).toHaveValue('dark');
});
