import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {login, apiCreateRepo, apiCreateIssue, apiCreateLabel, randomString} from './utils.ts';

test('create a label in the modal with a color from the picker popup', async ({page}) => {
  const repoName = `e2e-label-${randomString(8)}`;
  await Promise.all([login(page), apiCreateRepo(page.request, {name: repoName, autoInit: false})]);
  await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}/labels`);
  await page.getByRole('button', {name: 'New Label'}).click();
  const modal = page.getByRole('dialog');
  await modal.getByRole('button', {name: 'Save'}).click();
  await modal.getByPlaceholder('Label name').fill('e2e-label');
  const colorInput = modal.locator('.color-picker-combo input');
  await colorInput.fill('');
  await page.locator('hex-color-picker').click({position: {x: 10, y: 10}});
  await expect(colorInput).toHaveValue(/^#[0-9a-f]{6}$/);
  await modal.getByRole('button', {name: 'Save'}).click();
  await expect(page.locator('.issue-label-list')).toContainText('e2e-label');
});

test('long label descriptions are truncated in the issue sidebar label dropdown', async ({page}) => {
  const repoName = `e2e-label-desc-${randomString(8)}`;
  const user = env.GITEA_TEST_E2E_USER;
  const description = 'This is a very long label description which is much wider than the issue sidebar label dropdown menu';
  await Promise.all([login(page), apiCreateRepo(page.request, {name: repoName, autoInit: false})]);
  await Promise.all([
    apiCreateLabel(page.request, user, repoName, 'long-desc', '#ee0701', {description}),
    apiCreateIssue(page.request, {owner: user, repo: repoName, title: 'label description test'}),
  ]);
  await page.goto(`/${user}/${repoName}/issues/1`);
  const labelsCombo = page.locator('.issue-sidebar-combo', {has: page.locator('input[name="label_ids"]')});
  await labelsCombo.locator('.ui.dropdown').click();
  const item = labelsCombo.locator('.menu .item', {hasText: 'long-desc'});
  await expect(item).toBeVisible();
  const desc = item.locator('.item-secondary-info small');
  await expect(desc).toHaveText(description);
  // the full description is available as a tooltip
  await expect(desc).toHaveAttribute('data-tooltip-content', description);
  // the description is truncated with an ellipsis instead of overflowing the menu
  expect(await desc.evaluate((el) => el.scrollWidth > el.clientWidth)).toBe(true);
  const menu = labelsCombo.locator('.scrolling.menu');
  expect(await menu.evaluate((el) => el.scrollWidth <= el.clientWidth)).toBe(true);
  const menuBox = (await menu.boundingBox())!;
  const descBox = (await desc.boundingBox())!;
  expect(descBox.x + descBox.width).toBeLessThanOrEqual(menuBox.x + menuBox.width);
  await desc.hover();
  await expect(page.locator('.tippy-box', {hasText: description})).toBeVisible();
});
