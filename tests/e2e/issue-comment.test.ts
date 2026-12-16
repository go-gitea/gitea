import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {login, apiCreateRepo, apiCreateIssue, apiEditIssue, randomString} from './utils.ts';

test('edit an issue, quote-reply it with an uploaded image and close it', async ({page, request}) => {
  const repoName = `e2e-issue-comment-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repoName, autoInit: false});
      await apiCreateIssue(request, {owner, repo: repoName, title: 'Comment test', body: 'Original body'});
    })(),
    login(page),
  ]);
  await page.goto(`/${owner}/${repoName}/issues/1`);
  const commentButton = page.getByRole('button', {name: 'Comment', exact: true});
  await expect(commentButton).toBeDisabled();

  const contextMenu = page.getByRole('heading', {level: 3}).getByRole('menu');
  await contextMenu.click();
  await page.getByRole('menuitem', {name: 'Edit', exact: true}).click();
  const issueBody = page.getByRole('article');
  await expect(issueBody.getByRole('textbox')).toHaveValue('Original body');
  await issueBody.getByRole('textbox').fill('Updated **body**');
  await issueBody.getByRole('button', {name: 'Save', exact: true}).click();
  await expect(issueBody.getByText('Updated body', {exact: true})).toBeVisible();

  await contextMenu.click();
  await page.getByRole('menuitem', {name: 'Quote reply', exact: true}).click();
  await expect(commentButton).toBeEnabled();
  const editor = page.getByRole('textbox', {name: 'Leave a comment'});
  await editor.evaluate((textarea) => {
    const dataTransfer = new DataTransfer();
    dataTransfer.items.add(new File([
      Uint8Array.from(atob('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII='), (character) => character.charCodeAt(0)),
    ], 'pixel.png', {type: 'image/png'}));
    textarea.dispatchEvent(new DragEvent('drop', {bubbles: true, cancelable: true, dataTransfer}));
  });
  await expect(editor).toHaveValue(/^> Updated \*\*body\*\*\n\n!\[pixel\.png\]\(attachments\/[\da-f-]+\)$/);
  await commentButton.click();
  await page.waitForURL(/#issuecomment-\d+$/);
  await expect(page.getByRole('article').getByRole('blockquote')).toHaveText('Updated body');
  await expect(page.getByRole('article').getByRole('img', {name: 'pixel.png', exact: true})).toHaveJSProperty('naturalWidth', 1);

  await expect(commentButton).toBeDisabled();
  await page.getByRole('button', {name: 'Close Issue'}).click();
  await expect(page.getByRole('button', {name: 'Reopen Issue'})).toBeVisible();
});

test('emoji autocompletion in issue description', async ({page, request}) => {
  const repoName = `e2e-emoji-${randomString(8)}`;
  await Promise.all([apiCreateRepo(request, {name: repoName, autoInit: false}), login(page)]);
  await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}/issues/new`);
  const textarea = page.getByPlaceholder('Leave a comment');
  await textarea.focus();
  await textarea.pressSequentially(':tada');
  await expect(page.getByRole('option', {name: '🎉 tada'})).toBeVisible();
  await textarea.press('Tab');
  await expect(textarea).toHaveValue('🎉');
});

test('unsaved issue description prompts before leaving', async ({page, request}) => {
  const repoName = `e2e-are-you-sure-${randomString(8)}`;
  await Promise.all([apiCreateRepo(request, {name: repoName, autoInit: false}), login(page)]);
  await page.goto(`/${env.GITEA_TEST_E2E_USER}/${repoName}/issues/new`);
  await page.getByPlaceholder('Leave a comment').press('a');
  const dialogPromise = page.waitForEvent('dialog');
  page.once('dialog', (dialog) => dialog.dismiss());
  await page.getByRole('link', {name: 'Dashboard'}).click();
  expect((await dialogPromise).type()).toBe('beforeunload');
  await expect(page).toHaveURL(/\/issues\/new$/);
});

test('delete an edit history entry via a confirm over the history modal', async ({page, request}) => {
  const repoName = `e2e-issue-history-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repoName, autoInit: false});
      await apiCreateIssue(request, {owner, repo: repoName, title: 'History test', body: 'first'});
      await apiEditIssue(request, owner, repoName, 1, {body: 'second'});
    })(),
    login(page),
  ]);
  await page.goto(`/${owner}/${repoName}/issues/1`);
  const historyMenu = page.locator('.content-history-menu');
  await historyMenu.click();
  await historyMenu.getByRole('menuitem').last().click();
  const history = page.getByRole('dialog');
  await history.getByText('Options').click();
  await history.getByRole('menuitem', {name: 'Delete from history'}).click();
  await page.getByRole('dialog', {name: 'Delete from history?'}).getByRole('button', {name: 'Confirm'}).click();
  await expect(page.getByRole('dialog')).toHaveCount(0);
});

test('toggle tasks in preview and after save', async ({page, request}) => {
  const repoName = `e2e-issue-tasklist-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  const originalBody = 'Résumé\n\n- [X] Verify input';
  const [{index}] = await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repoName, autoInit: false});
      return apiCreateIssue(request, {owner, repo: repoName, title: 'Checklist test', body: originalBody});
    })(),
    login(page),
  ]);
  await page.goto(`/${owner}/${repoName}/issues/${index}`);

  const contextMenu = page.getByRole('heading', {level: 3}).getByRole('menu').filter({hasNotText: 'Edited'});
  const editItem = contextMenu.getByRole('menuitem', {name: 'Edit', exact: true});
  const issueBody = page.getByRole('article');
  const editor = issueBody.getByRole('textbox');
  await contextMenu.click();
  await editItem.click();
  await expect(editor).toHaveValue(originalBody);
  await page.keyboard.press('Enter');
  await page.keyboard.insertText('Record result');

  await issueBody.getByText('Preview', {exact: true}).click();
  await issueBody.getByRole('listitem').filter({hasText: 'Verify input'}).getByRole('checkbox').uncheck();
  await issueBody.getByText('Write', {exact: true}).click();
  await expect(editor).toHaveValue('Résumé\n\n- [ ] Verify input\n- [ ] Record result');

  await issueBody.getByRole('button', {name: 'Save', exact: true}).click();
  await issueBody.getByRole('listitem').filter({hasText: 'Record result'}).getByRole('checkbox').check();
  const updatedBody = 'Résumé\n\n- [ ] Verify input\n- [x] Record result';
  await expect(issueBody.getByText(updatedBody, {exact: true})).toBeAttached();

  await contextMenu.click();
  await editItem.click();
  await expect(editor).toHaveValue(updatedBody);
  const response = await request.get(`/api/v1/repos/${owner}/${repoName}/issues/${index}`);
  expect((await response.json()).body).toContain('- [x] Record result');
});

test('toggle tasks in table cells and HTML list items', async ({page, request}) => {
  const repoName = `e2e-issue-tasklist-html-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  const body = (cell: string, inline: string, block: string) => `| Task | Done |\n|---|---|\n| Cell | [${cell}] |\n| List | <ul><li>- [${inline}] Inline item</li></ul> |\n\n<ul><li>[${block}] Block item</li></ul>`;
  await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repoName, autoInit: false});
      await apiCreateIssue(request, {owner, repo: repoName, title: 'HTML checklist test', body: body(' ', 'x', ' ')});
    })(),
    login(page),
  ]);
  await page.goto(`/${owner}/${repoName}/issues`);
  await expect(page.getByText('1 / 3')).toBeVisible();

  await page.goto(`/${owner}/${repoName}/issues/1`);
  const issueBody = page.getByRole('article');
  const cellCheckbox = issueBody.getByRole('row', {name: 'Cell'}).getByRole('checkbox');
  const inlineCheckbox = issueBody.getByRole('listitem').filter({hasText: 'Inline item'}).getByRole('checkbox');
  const blockCheckbox = issueBody.getByRole('listitem').filter({hasText: 'Block item'}).getByRole('checkbox');
  await expect(issueBody.getByRole('checkbox')).toHaveCount(3);
  await expect(issueBody.getByText('[x]').filter({visible: true})).toHaveCount(0);

  const contextMenu = page.getByRole('heading', {level: 3}).getByRole('menu').filter({hasNotText: 'Edited'});
  await contextMenu.click();
  await contextMenu.getByRole('menuitem', {name: 'Edit', exact: true}).click();
  await issueBody.getByText('Preview', {exact: true}).click();
  await blockCheckbox.check();
  await issueBody.getByText('Write', {exact: true}).click();
  await expect(issueBody.getByRole('textbox')).toHaveValue(body(' ', 'x', 'x'));
  await issueBody.getByRole('button', {name: 'Save', exact: true}).click();
  await expect(blockCheckbox).toBeChecked();

  await cellCheckbox.check();
  await expect(issueBody.getByText(body('x', 'x', 'x'), {exact: true})).toBeAttached();
  await inlineCheckbox.uncheck();
  await expect(issueBody.getByText(body('x', ' ', 'x'), {exact: true})).toBeAttached();
  const response = await request.get(`/api/v1/repos/${owner}/${repoName}/issues/1`);
  expect((await response.json()).body.replaceAll('\r\n', '\n')).toBe(body('x', ' ', 'x')); // the edit form submits CRLF
});
