import {env} from 'node:process';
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

test('heatmap year selector filters activity', async ({page}) => {
  await login(page);
  await page.setViewportSize({width: 390, height: 844});
  const year = String(new Date().getFullYear());
  const urlPattern = new RegExp(`[?&]year=${year}(?:&|$)`);

  await page.goto('/?page=1');
  const dropdown = page.locator('#heatmap-year-nav').getByRole('menu');
  await expect(dropdown).toBeInViewport();
  await dropdown.click();
  await dropdown.getByRole('menuitem', {name: year}).click();
  await expect(page).toHaveURL(urlPattern);
  await expect(dropdown).toHaveAccessibleName(year);

  await page.goto(`/${env.GITEA_TEST_E2E_USER}?tab=activity`);
  const yearLink = page.locator('#heatmap-year-nav').getByRole('link', {name: year});
  await yearLink.click();
  await expect(page).toHaveURL(urlPattern);
  await expect(yearLink).toHaveClass(/active/);
});
