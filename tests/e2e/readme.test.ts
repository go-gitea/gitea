import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateFiles, apiCreateRepo, randomString} from './utils.ts';

test('repo readme', async ({page}) => {
  const repoName = `e2e-readme-${randomString(8)}`;
  await apiCreateRepo(page.request, {name: repoName});
  await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}`);
  await expect(page.locator('#readme')).toContainText(repoName);
});

test('table of contents sidebar', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repoName = `e2e-toc-${randomString(8)}`;
  await apiCreateRepo(request, {name: repoName, autoInit: false});
  await apiCreateFiles(request, owner, repoName, [
    {path: 'README.md', content: `# Intro\n\n## Setup\n\n${'text\n\n'.repeat(100)}## Usage\n`},
    {path: 'doc.org', content: '* First\n'},
  ]);
  const toggle = page.getByRole('button', {name: 'Table of Contents'});
  const toc = page.getByRole('navigation', {name: 'Table of Contents'});

  await page.goto(`/${owner}/${repoName}`);
  await expect(toc).toBeHidden();
  await toggle.click();
  await toc.getByRole('link', {name: 'Usage'}).click();
  await expect(page.getByRole('heading', {name: 'Usage'})).toBeInViewport();
  await expect(toc.getByRole('link', {name: 'Setup'})).toBeInViewport(); // the sidebar follows the scrolling

  await page.goto(`/${owner}/${repoName}/src/branch/main/doc.org`);
  await expect(toc.getByRole('link', {name: 'First'})).toBeVisible(); // the choice is remembered
  await toggle.click();
  await expect(toc).toBeHidden();
});
