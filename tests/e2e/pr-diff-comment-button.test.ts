import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateFiles, apiCreatePR, apiCreateRepo, login, randomString} from './utils.ts';

test('add-code-comment button hides after dragging away from it', async ({page, request}) => {
  const repoName = `e2e-pr-diff-comment-btn-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  const [index] = await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repoName});
      await apiCreateFiles(request, owner, repoName, [{path: 'file.txt', content: 'first\nsecond\n'}], {branch: 'main', newBranch: 'feat'});
      return apiCreatePR(request, owner, repoName, 'feat', 'main', 'title');
    })(),
    login(page),
  ]);
  await page.goto(`/${owner}/${repoName}/pulls/${index}/files`);

  const line = page.locator('.diff-file-box .lines-code').filter({hasText: 'first'}).first();
  const button = line.locator('.add-code-comment');
  await line.hover();
  await expect(button).toHaveCSS('opacity', '1');

  // press the mouse on the [+] button, move away while holding it, then release it elsewhere
  await button.hover();
  await page.mouse.down();
  await page.locator('.diff-detail-box').hover();
  await page.mouse.up();

  await expect(page.locator('.comment-code-cloud')).toHaveCount(0);
  await expect(button).toHaveCSS('opacity', '0');

  // keyboard focus still reveals the button
  await button.focus();
  await page.keyboard.press('Shift+Tab');
  await page.keyboard.press('Tab');
  await expect(button).toBeFocused();
  await expect(button).toHaveCSS('opacity', '1');
});
