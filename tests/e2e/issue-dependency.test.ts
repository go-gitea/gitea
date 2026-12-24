import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {login, apiCreateRepo, apiCreateIssue, apiDeleteRepo, randomString} from './utils.ts';

test('search dependency candidates', async ({page}) => {
  const repoName = `e2e-issue-dependency-${randomString(8)}`;
  const marker = String(Math.floor(Math.random() * 9e9) + 1e9);
  const user = env.GITEA_TEST_E2E_USER;
  await Promise.all([login(page), apiCreateRepo(page.request, {name: repoName, autoInit: false})]);
  const [current] = await Promise.all(['Current', 'Candidate'].map((title) => apiCreateIssue(page.request, {owner: user, repo: repoName, title: `${title} ${marker}`})));
  await page.goto(`/${user}/${repoName}/issues/${current.index}`);
  const dropdown = page.locator('#new-dependency-drop-list');
  await expect(dropdown.locator('.menu')).toBeAttached(); // created when the dropdown is initialized
  await dropdown.click();
  await dropdown.locator('input.search').fill(marker);
  await expect(dropdown.locator('.menu .item')).toHaveText([/Candidate/]);
  await apiDeleteRepo(page.request, user, repoName);
});
