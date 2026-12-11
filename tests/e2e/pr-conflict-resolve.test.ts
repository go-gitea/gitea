import {env} from 'node:process';
import {expect, test} from '@playwright/test';
import {apiCreateFiles, apiCreatePR, apiCreateRepo, login, randomString} from './utils.ts';

const owner = env.GITEA_TEST_E2E_USER;

test('resolve pull request conflicts online', async ({page, request}) => {
  test.slow(); // the setup and the server-side merge commit take several seconds
  const repo = `e2e-conflict-${randomString(8)}`;
  await apiCreateRepo(request, {name: repo});
  // both branches add the same files with different content
  const files = (content: string) => ['a.txt', 'b.txt'].map((path) => ({path, content}));
  await apiCreateFiles(request, owner, repo, files('feature\n'), {branch: 'main', newBranch: 'feature'});
  await apiCreateFiles(request, owner, repo, files('main\n'), {branch: 'main'});
  const prIndex = await apiCreatePR(request, owner, repo, 'feature', 'main', 'conflicts');

  await login(page);
  await page.goto(`/${owner}/${repo}/pulls/${prIndex}`);
  await page.getByRole('link', {name: 'Resolve conflicts'}).click({timeout: 15_000});

  const fileItems = page.locator('.conflict-file-item');
  await expect(fileItems).toHaveCount(2);
  const editor = page.locator('.cm-content');
  await expect(editor).toContainText('<<<<<<< feature');
  const markResolved = page.getByRole('button', {name: 'Mark as resolved'});
  const commit = page.getByRole('button', {name: /Commit merge/});
  await expect(markResolved).toBeDisabled();

  for (const name of ['a.txt', 'b.txt']) {
    await expect(page.locator('.conflict-file-path')).toHaveText(name);
    await editor.click();
    await page.keyboard.press('ControlOrMeta+a');
    await page.keyboard.type(`resolved ${name}`);
    await markResolved.click(); // it switches to the next unresolved file
  }
  await expect(commit).toBeEnabled();

  // the edits are kept when switching between files
  await fileItems.first().click();
  await expect(editor).toContainText('resolved a.txt');

  await commit.click();
  await page.waitForURL(new RegExp(`/${owner}/${repo}/pulls/${prIndex}$`));
  await expect(page.getByRole('link', {name: 'Resolve conflicts'})).toHaveCount(0, {timeout: 15_000});
});
