import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {login, apiCreateRepo, apiDeleteRepo, randomString} from './utils.ts';

test('protect tags with separate create and delete permissions', async ({page}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repoName = `e2e-tag-protection-${randomString(8)}`;
  await Promise.all([login(page), apiCreateRepo(page.request, {name: repoName})]);
  try {
    await page.goto(`/${owner}/${repoName}/settings/tags`);

    const createGroup = page.locator('form .ui.segment').filter({has: page.getByRole('heading', {name: 'Allow creating tags'})});
    const deleteGroup = page.locator('form .ui.segment').filter({has: page.getByRole('heading', {name: 'Allow deleting tags'})});

    await page.getByPlaceholder('v*').fill('v*');
    await createGroup.getByLabel('Allow all users with write access').check();
    await deleteGroup.locator('.ui.dropdown').click();
    await deleteGroup.locator('.menu .item', {hasText: owner}).click();
    await page.getByRole('button', {name: 'Protect Tag'}).click();

    // the new rule: everyone with write access can create, only the owner can delete
    const row = page.getByRole('row', {name: /^v\*/});
    await expect(row.locator('td').nth(1)).toContainText('Write access');
    await expect(row.locator('td').nth(2)).toContainText(owner);

    // the saved permissions are loaded back into the edit form
    await row.getByRole('link', {name: 'Edit'}).click();
    await expect(createGroup.getByLabel('Allow all users with write access')).toBeChecked();
    await expect(deleteGroup.getByLabel('Allow all users with write access')).not.toBeChecked();

    // nobody may create the tag anymore
    await createGroup.getByLabel('Allow all users with write access').uncheck();
    await page.getByRole('button', {name: 'Save'}).click();
    await expect(page.getByRole('row', {name: /^v\*/}).locator('td').nth(1)).toHaveText('No One');
    await expect(page.getByRole('row', {name: /^v\*/}).locator('td').nth(2)).toContainText(owner);
  } finally {
    await apiDeleteRepo(page.request, owner, repoName);
  }
});
