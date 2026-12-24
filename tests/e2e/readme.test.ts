import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateFiles, apiCreateRepo, apiCreateWikiPage, randomString} from './utils.ts';

test('repo readme', async ({page}) => {
  const repoName = `e2e-readme-${randomString(8)}`;
  await apiCreateRepo(page.request, {name: repoName});
  await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}`);
  await expect(page.locator('#readme')).toContainText(repoName);
});

test('table of contents popup', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repoName = `e2e-toc-${randomString(8)}`;
  const content = `# Intro\n\n${`## Setup\n\n${'text\n\n'.repeat(20)}`.repeat(7)}`;
  await apiCreateRepo(request, {name: repoName, autoInit: false});
  await Promise.all([
    apiCreateFiles(request, owner, repoName, [{path: 'README.md', content}]),
    apiCreateWikiPage(request, owner, repoName, 'Home', content),
  ]);
  const button = page.getByRole('button', {name: 'Table of Contents'});
  const items = page.getByRole('menuitem');

  for (const path of ['', '/src/branch/main/README.md', '/wiki']) {
    await page.goto(`/${owner}/${repoName}${path}#setup-3`);
    const heading = page.getByRole('heading', {name: 'Setup'}).nth(3);
    await expect(heading).toBeInViewport();
    await button.click();
    await expect(items).toHaveCount(8);
    await page.getByRole('textbox', {name: 'Filter headings'}).pressSequentially('SETUP');
    await expect(items).toHaveCount(7);
    await expect(heading).toBeInViewport();
    await items.nth(5).click();
    await expect(items).toHaveCount(0);
    await expect(page).toHaveURL(/#setup-5$/);
    await expect(page.getByRole('heading', {name: 'Setup'}).nth(5)).toBeInViewport();
    await expect(button).toBeInViewport();
  }
});
