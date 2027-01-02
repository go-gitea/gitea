import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateFiles, apiCreatePR, apiCreateRepo, apiHeaders, baseUrl, login, randomString} from './utils.ts';

test('viewed progress counts only files still in the PR after changing its base', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-pr-viewed-${randomString(8)}`;
  await apiCreateRepo(request, {name: repo});
  await apiCreateFiles(request, owner, repo, [{path: 'base.txt', content: 'base\n'}], {branch: 'main', newBranch: 'next'});
  await apiCreateFiles(request, owner, repo, [{path: 'feature.txt', content: 'feature\n'}], {branch: 'next', newBranch: 'feat'});
  const index = await apiCreatePR(request, owner, repo, 'feat', 'main', 'Viewed progress');
  await login(page);
  await page.goto(`/${owner}/${repo}/pulls/${index}/files`);

  const progress = page.getByRole('progressbar');
  const viewed = (file: string) => page.locator(`.diff-file-box[data-new-filename="${file}"]`).getByRole('checkbox', {name: 'Viewed'});
  async function setViewed(file: string, checked: boolean) {
    const saved = page.waitForResponse('**/viewed-files');
    await viewed(file).setChecked(checked);
    expect((await saved).ok()).toBe(true);
  }

  await setViewed('base.txt', true);
  await setViewed('feature.txt', true);
  await expect(progress).toHaveAccessibleName('2 / 2 files viewed');

  await expect(await request.patch(`${baseUrl()}/api/v1/repos/${owner}/${repo}/pulls/${index}`, {
    headers: apiHeaders(), data: {base: 'next'},
  })).toBeOK();
  await page.reload();
  await expect(viewed('base.txt')).toHaveCount(0);
  await expect(viewed('feature.txt')).toBeChecked();
  await expect(progress).toHaveAccessibleName('1 / 1 files viewed');

  await setViewed('feature.txt', false);
  await expect(progress).toHaveAccessibleName('0 / 1 files viewed');
  await page.reload();
  await expect(viewed('feature.txt')).not.toBeChecked();
  await expect(progress).toHaveAccessibleName('0 / 1 files viewed');
});
