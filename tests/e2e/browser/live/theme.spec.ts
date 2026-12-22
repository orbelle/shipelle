import { test, expect } from '@playwright/test';

const app = process.env.SHIPELLE_AGENT_APP ?? 'hello';
const shots = process.env.SHIPELLE_AGENT_OUTPUT_DIR ?? 'test-results/live';
const pages: [string, string][] = [['apps', '/'], ['app', `/apps/${app}`], ['settings', '/settings'], ['install', '/install']];

test('the main pages carry the theme control and render in Light and in Dark', async ({ page }) => {
  for (const choice of ['light', 'dark']) {
    await page.goto('/');
    await page.getByTestId('theme-select').selectOption(choice);
    for (const [name, path] of pages) {
      await page.goto(path);
      await expect(page.getByTestId('theme-select')).toHaveValue(choice);
      await expect(page.locator('html')).toHaveAttribute('data-theme', choice);
      await page.screenshot({ path: `${shots}/theme-${choice}-${name}.png`, fullPage: true });
    }
  }
  console.log(`theme: ${pages.length} pages captured in light and dark`);
});
