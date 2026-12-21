import {test, expect} from '@playwright/test';
import {login} from './utils.ts';

test('heatmap tooltip shows on hover', async ({page}) => {
  await login(page);
  await page.goto('/');
  const reloaded = page.waitForEvent('framenavigated', (frame) => frame === page.mainFrame()); // the tab is saved, then the page reloads
  await page.getByRole('link', {name: 'Activity'}).click();
  await reloaded;
  await page.locator('.heatmap-day').first().hover();
  await expect(page.locator('.tippy-box[data-state="visible"]')).toBeVisible();
});
