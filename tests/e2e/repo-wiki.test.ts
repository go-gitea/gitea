import {env} from 'node:process';
import {expect, test} from '@playwright/test';
import {apiCreateRepo, apiCreateWikiPage, login, randomString} from './utils.ts';

test('wiki pages can be created in a new directory', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-wiki-${randomString(8)}`;
  await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repo, autoInit: false});
      await apiCreateWikiPage(request, owner, repo, 'Home', '# Welcome');
    })(),
    login(page),
  ]);
  const header = page.locator('.wiki .dividing.header');

  await page.goto(`/${owner}/${repo}/wiki?action=_pages`);
  await page.getByRole('button', {name: 'New Directory'}).click();
  await page.getByRole('textbox', {name: 'Directory name'}).fill('User Guides');
  await page.getByRole('button', {name: 'Confirm', exact: true}).click();
  await page.waitForURL(/\/User%20Guides$/);
  await expect(header).toContainText('User Guides / Home');

  await page.getByRole('link', {name: 'New Page'}).click();
  await page.waitForURL(/\?action=_new$/);
  await page.getByRole('textbox', {name: 'Page title'}).fill('Setup & install');
  await page.getByRole('textbox', {name: 'Page content'}).fill('Nested **page**');
  await page.getByRole('button', {name: 'Save Page', exact: true}).click();
  await expect(header).toContainText('User Guides / Setup & install');
  await expect(page.locator('.wiki-content-parts strong')).toHaveText('page');
});

test('wiki page can be edited and deleted', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-wiki-edit-${randomString(8)}`;
  await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repo, autoInit: false});
      await apiCreateWikiPage(request, owner, repo, 'Home', '# Welcome');
      await apiCreateWikiPage(request, owner, repo, 'Setup + install & configure', 'Original **text**');
    })(),
    login(page),
  ]);

  const wikiURL = `/${owner}/${repo}/wiki`;
  await page.goto(`${wikiURL}/Setup-+-install-%26-configure`);
  await page.getByRole('link', {name: 'Edit', exact: true}).click();
  await page.waitForURL(/\?action=_edit$/);
  await page.getByRole('textbox', {name: 'Page content'}).fill('Updated **content**');
  await page.getByRole('button', {name: 'Save Page', exact: true}).click();
  await page.waitForURL(/-configure$/);
  await expect(page.locator('.wiki-content-parts strong')).toHaveText('content');

  await page.getByRole('link', {name: 'Delete Page'}).click();
  await page.getByRole('button', {name: 'Yes'}).click();
  await page.waitForURL(wikiURL);

  await page.goto(`${wikiURL}?action=_pages`);
  const pages = page.locator('.wiki-pages-list');
  await expect(pages.getByRole('link', {name: 'Home', exact: true})).toBeVisible();
  await expect(pages.getByRole('link', {name: 'Setup + install & configure', exact: true})).toHaveCount(0);
});

test('wiki file title format can be changed in repository settings', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-wiki-fmt-${randomString(8)}`;
  await Promise.all([
    apiCreateRepo(request, {name: repo, autoInit: false}),
    login(page),
  ]);
  await page.goto(`/${owner}/${repo}/settings`);
  const format = page.locator('#wiki-file-title-format');
  const formatDropdown = page.getByRole('combobox').filter({has: format});
  await expect(format).toHaveValue('v2');
  await formatDropdown.click();
  await formatDropdown.getByRole('option', {name: 'Legacy (v1)', exact: true}).click();
  await page.locator('form').filter({has: formatDropdown}).getByRole('button', {name: 'Update Settings'}).click();
  await expect(page.getByText('The repository settings have been updated.', {exact: true})).toBeVisible();
  await expect(format).toHaveValue('v1');
});
