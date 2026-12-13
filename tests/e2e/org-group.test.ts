import {test, expect} from '@playwright/test';
import {login, apiCreateOrg, apiDeleteOrg, randomString} from './utils.ts';

test('create, nest and move groups', async ({page, request}) => {
  const orgName = `e2e-group-${randomString(8)}`;
  await Promise.all([apiCreateOrg(request, orgName), login(page)]);

  await page.goto(`/${orgName}`);
  await page.getByRole('link', {name: 'New Group'}).click();
  await page.getByLabel('Group Name').fill('platform');
  await page.getByRole('button', {name: 'Create Group'}).click();
  await expect(page).toHaveURL(new RegExp(`/${orgName}/platform$`));

  await page.getByRole('link', {name: 'New Subgroup'}).click();
  await page.getByLabel('Group Name').fill('backend');
  await page.getByRole('button', {name: 'Create Group'}).click();
  await expect(page).toHaveURL(new RegExp(`/${orgName}/platform/backend$`));
  await expect(page.getByRole('navigation', {name: 'Group path'})).toContainText('platform');

  await page.getByRole('link', {name: 'Group Settings'}).click();
  await page.locator('.org-group-dropdown').click();
  await page.locator('.org-group-dropdown .menu .item', {hasText: 'Top level of the organization'}).click();
  await page.getByRole('button', {name: 'Move Group'}).click();
  await expect(page.getByText('The group has been moved.')).toBeVisible();

  await page.goto(`/${orgName}`);
  await expect(page.getByRole('link', {name: 'backend'})).toBeVisible();
  await expect(page.getByRole('link', {name: 'platform'})).toBeVisible();
  await apiDeleteOrg(request, orgName);
});
