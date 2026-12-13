import {test, expect} from '@playwright/test';
import {login, apiCreateOrg, apiDeleteOrg, apiDeleteRepo, randomString} from './utils.ts';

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

  await page.goto('/repo/create');
  await page.locator('#repo_owner_dropdown').click();
  await page.locator('#repo_owner_dropdown .menu .item', {hasText: orgName}).click();
  await page.locator('#repo_group_dropdown').click();
  await page.locator('#repo_group_dropdown .menu .item', {hasText: 'platform/backend'}).click();
  await page.locator('input[name="repo_name"]').fill('api');
  await page.getByRole('button', {name: 'Create Repository'}).click();
  await expect(page).toHaveURL(new RegExp(`/${orgName}/platform/backend/api$`));
  await page.goto('/');
  const row = page.locator('.repo-owner-name-list li', {hasText: orgName, has: page.getByRole('link', {name: 'api', exact: true})});
  await expect(row.getByRole('link', {name: 'api', exact: true})).toHaveAttribute('href', `/${orgName}/platform/backend/api`);
  await row.getByRole('link', {name: 'backend', exact: true}).click();
  await expect(page).toHaveURL(new RegExp(`/${orgName}/platform/backend$`));

  await page.getByRole('link', {name: 'Group Settings'}).click();
  await page.locator('.org-group-dropdown').click();
  await page.locator('.org-group-dropdown .menu .item', {hasText: 'Top level of the organization'}).click();
  await page.getByRole('button', {name: 'Move Group'}).click();
  await expect(page.getByText('The group has been moved.')).toBeVisible();

  await page.goto(`/${orgName}`);
  const groupList = page.locator('.org-group-name'); // the repository list links the groups too
  await expect(groupList.filter({hasText: 'backend'})).toBeVisible();
  await expect(groupList.filter({hasText: 'platform'})).toBeVisible();
  await apiDeleteRepo(request, orgName, 'api');
  await apiDeleteOrg(request, orgName);
});
