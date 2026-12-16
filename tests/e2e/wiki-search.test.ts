import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateRepo, apiCreateWikiPage, login, randomString} from './utils.ts';

test('wiki search', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repoName = `e2e-wiki-search-${randomString(8)}`;
  const keyword = `needle${randomString(8)}`;
  await apiCreateRepo(request, {name: repoName});
  await apiCreateWikiPage(request, owner, repoName, 'Home', `# Home\n\nWelcome to the wiki.\n`);
  await apiCreateWikiPage(request, owner, repoName, 'Backup and Restore', `# Backup\n\nThe ${keyword} is here.\n`);
  await apiCreateWikiPage(request, owner, repoName, '_Sidebar', `Sidebar mentions ${keyword}\n`);
  await apiCreateWikiPage(request, owner, repoName, '_Footer', `Footer mentions ${keyword}\n`);
  await login(page);

  await page.goto(`/${owner}/${repoName}/wiki/Home`);
  await page.getByPlaceholder('Search wiki…').fill(keyword);
  await page.getByRole('button', {name: 'Search'}).click();
  await expect(page).toHaveURL(/action=_search/);

  const results = page.locator('.repo-search-result');
  await expect(results).toHaveCount(1);
  await expect(results.locator('mark')).toHaveText(keyword);
  await results.getByRole('button', {name: 'View Page'}).click();
  await expect(page).toHaveURL(new RegExp(`/${repoName}/wiki/Backup-and-Restore$`));

  await page.goto(`/${owner}/${repoName}/wiki?action=_search&q=${encodeURIComponent('"backup and restore"')}`);
  await expect(results).toHaveCount(1);

  await page.goto(`/${owner}/${repoName}/wiki?action=_search&q=no-such-${keyword}`);
  await expect(page.getByText('No matching results found.')).toBeVisible();
});
