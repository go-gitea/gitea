import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateFiles, apiCreatePR, apiCreateRepo, apiCreateUser, apiHeaders, apiUserHeaders, baseUrl, login, randomString} from './utils.ts';

test('fork branch list shows the full pull request state label', async ({page, request}) => {
  // long owner and repo names make the cross-repo "owner/repo#index" reference wider than its column
  const upstream = `branch-list-upstream-owner-${randomString(8)}`;
  const repoName = `e2e-branch-list-with-a-rather-long-repository-name-${randomString(8)}`;
  const forkOwner = env.GITEA_TEST_E2E_USER;
  const branch = `feature-${randomString(6)}`;

  await apiCreateUser(request, upstream);
  await apiCreateRepo(request, {name: repoName, headers: apiUserHeaders(upstream)});
  const forkResp = await request.post(`${baseUrl()}/api/v1/repos/${upstream}/${repoName}/forks`, {headers: apiHeaders(), data: {}});
  expect(forkResp.ok()).toBeTruthy();
  await apiCreateFiles(request, forkOwner, repoName, [{path: 'feature.txt', content: 'feature'}], {newBranch: branch});
  await Promise.all([
    apiCreatePR(request, upstream, repoName, `${forkOwner}:${branch}`, 'main', 'cross-repo pull request'),
    login(page),
  ]);

  await page.goto(`/${forkOwner}/${repoName}/branches`);
  const row = page.locator('tr').filter({has: page.getByRole('link', {name: branch, exact: true})});
  const prRef = row.locator('a.ref-issue');
  await expect(prRef).toHaveText(`${upstream}/${repoName}#1`);

  const stateLabel = row.locator('.issue-state-label');
  await expect(stateLabel).toBeVisible();
  await expect(stateLabel).toContainText('Open');

  // the state label must be rendered completely inside its table cell instead of being clipped
  const cell = stateLabel.locator('xpath=ancestor::td[1]');
  const cellBox = (await cell.boundingBox())!;
  const labelBox = (await stateLabel.boundingBox())!;
  expect(labelBox.x).toBeGreaterThanOrEqual(cellBox.x);
  expect(labelBox.x + labelBox.width).toBeLessThanOrEqual(cellBox.x + cellBox.width + 1);
});
