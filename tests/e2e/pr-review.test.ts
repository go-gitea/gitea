import {env} from 'node:process';
import {test, expect, type APIRequestContext, type Locator, type Page} from '@playwright/test';
import {
  apiAddCollaborator,
  apiCreateFiles,
  apiCreatePR,
  apiCreateRepo,
  apiCreateReview,
  apiCreateUser,
  apiUserHeaders,
  login,
  loginUser,
  logout,
  randomString,
} from './utils.ts';

const reviewFile = 'added.txt';

async function createReviewDiff(request: APIRequestContext, before?: string, after = 'first\nsecond\nthird\nfourth\n') {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-prreview-${randomString(8)}`;
  await apiCreateRepo(request, {name: repo});
  if (before !== undefined) await apiCreateFiles(request, owner, repo, [{path: reviewFile, content: before}], {branch: 'main'});
  await apiCreateFiles(request, owner, repo, [{path: reviewFile, content: after}], {branch: 'main', newBranch: 'feat'});
  const index = await apiCreatePR(request, owner, repo, 'feat', 'main', 'review test');
  return {owner, repo, index, pullUrl: `/${owner}/${repo}/pulls/${index}`};
}

function diffRow(page: Page, line: number) {
  return page.getByRole('row').filter({has: page.getByRole('link', {name: String(line), exact: true})});
}

async function deleteComment(page: Page, comment: Locator) {
  await comment.getByRole('menu').filter({has: page.getByRole('menuitem', {name: 'Delete', exact: true, includeHidden: true})}).click();
  await comment.getByRole('menuitem', {name: 'Delete', exact: true}).click();
  await page.getByRole('button', {name: 'Confirm', exact: true}).click();
  await expect(comment).toHaveCount(0);
}

test('review comments', async ({page, request}) => {
  const reviewer = `rv-reviewer-${randomString(8)}`;
  const [{owner, repo, index, pullUrl}] = await Promise.all([createReviewDiff(request), apiCreateUser(request, reviewer), login(page)]);
  // reviewer seeds an inline comment via API so the poster's UI reply exercises the reply-to-review path (#35994)
  await apiCreateReview(request, owner, repo, index, {
    comments: [{path: reviewFile, body: 'inline to reply to', new_position: 1}],
    headers: apiUserHeaders(reviewer),
  });

  await page.goto(`${pullUrl}/files`);

  // diff viewer renders the added file with its header and added-line rows
  const fileBox = page.locator('.diff-file-box[data-new-filename="added.txt"]');
  await expect(fileBox.locator('.diff-file-header .file-link')).toHaveText('added.txt');
  await expect(fileBox.locator('tr.add-code')).toHaveCount(4);

  // commits tab badge reflects the single PR commit, and the diff stats header counts one changed file
  const commitsTab = page.locator('.ui.pull.tabular.menu a.item', {has: page.locator('.octicon-git-commit')});
  await expect(commitsTab.locator('.label')).toHaveText('1');
  await expect(page.locator('.diff-detail-stats')).toContainText(/1 changed file/);

  // poster replies to the reviewer's inline comment
  const conversation = fileBox.locator('.conversation-holder');
  await conversation.getByRole('button', {name: 'Reply', exact: true}).click();
  const replyForm = conversation.locator('form');
  await replyForm.getByRole('button', {name: 'Cancel', exact: true}).click();
  await expect(replyForm).toBeHidden();
  await conversation.getByRole('button', {name: 'Reply', exact: true}).click();
  await replyForm.getByRole('textbox', {name: 'Leave a comment', exact: true}).fill('my reply body');
  await replyForm.getByRole('button', {name: 'Reply', exact: true}).click();
  await expect(conversation.locator('.comment-body')).toContainText(['inline to reply to', 'my reply body']);

  await diffRow(page, 2).getByRole('button', {name: 'Add line comment', exact: true}).click();
  const pendingForm = fileBox.locator('form').filter({has: page.getByRole('button', {name: 'Start review', exact: true})});
  await pendingForm.getByRole('button', {name: 'Cancel', exact: true}).click();
  await expect(pendingForm).toHaveCount(0);
  await diffRow(page, 2).getByRole('button', {name: 'Add line comment', exact: true}).click();
  await pendingForm.getByRole('textbox', {name: 'Leave a comment', exact: true}).fill('pending review comment');
  await pendingForm.getByRole('button', {name: 'Start review', exact: true}).click();
  const counter = page.locator('.review-box-button .review-comments-counter');
  await expect(counter).toHaveAttribute('data-pending-comment-number', '1');
  await expect(counter).toHaveText('1');
  const pendingComment = fileBox.locator('.comment').filter({hasText: 'pending review comment'});
  await expect(pendingComment.locator('[data-clipboard-text]')).toHaveAttribute('data-clipboard-text', /\/files#issuecomment-\d+$/);
  await pendingComment.getByRole('menu').filter({has: page.getByRole('menuitem', {name: 'Delete', exact: true, includeHidden: true})}).click();
  await pendingComment.getByRole('menuitem', {name: 'Delete', exact: true}).click();
  await page.getByRole('button', {name: 'Cancel', exact: true}).click();
  await expect(pendingComment).toBeVisible();
  await expect(counter).toHaveAttribute('data-pending-comment-number', '1');
  await deleteComment(page, pendingComment);
  await expect(counter).toHaveAttribute('data-pending-comment-number', '0');
  await expect(counter).toHaveText('0');

  await deleteComment(page, conversation.locator('.comment').filter({hasText: 'inline to reply to'}));
  await conversation.getByRole('button', {name: 'Reply', exact: true}).click();
  await replyForm.getByRole('textbox', {name: 'Leave a comment', exact: true}).fill('reply without first comment');
  await replyForm.getByRole('button', {name: 'Reply', exact: true}).click();
  await expect(conversation.locator('.comment-body')).toContainText(['my reply body', 'reply without first comment']);
});

test('approve and re-request review', async ({page, request}) => {
  const reviewer = `rv-reviewer-${randomString(8)}`;
  const officialReviewer = `rv-official-${randomString(8)}`;
  const [{owner, repo, index, pullUrl}] = await Promise.all([
    createReviewDiff(request),
    apiCreateUser(request, reviewer),
    apiCreateUser(request, officialReviewer),
  ]);
  await apiAddCollaborator(request, owner, repo, officialReviewer);
  await Promise.all([
    apiCreateReview(request, owner, repo, index, {event: 'APPROVED', headers: apiUserHeaders(officialReviewer)}),
    loginUser(page, reviewer),
  ]);

  const reRequestAndApprove = async (
    username: string,
    approvalTooltip: string,
    pendingStateClass: string,
    official: boolean,
  ) => {
    const reviewerItem = page.locator('.issue-sidebar-combo .ui.relaxed.list > .item', {
      has: page.locator(`a[href="/${username}"]`),
    });
    const reviewState = reviewerItem.locator('span[data-tooltip-content]');
    await expect(reviewState).toHaveAttribute('data-tooltip-content', approvalTooltip);
    await reviewerItem.locator('a[data-tooltip-content="Re-request review"]').click();
    await expect(reviewState).toHaveAttribute('data-tooltip-content', 'Review pending');
    await expect(reviewState.locator(`.octicon-dot-fill.${pendingStateClass}`)).toBeVisible();

    expect(await apiCreateReview(request, owner, repo, index, {
      event: 'APPROVED',
      headers: apiUserHeaders(username),
    })).toMatchObject({state: 'APPROVED', official});
  };

  await page.goto(`${pullUrl}/files`);
  await page.getByRole('button', {name: 'Review', exact: true}).click();
  const panel = page.locator('.review-box-panel');
  await panel.getByRole('textbox', {name: 'Review comment', exact: true}).fill(`First approval from ${reviewer}`);
  await panel.getByRole('button', {name: 'Approve', exact: true}).click();
  const reviewComment = page.locator('.timeline-item').filter({hasText: `First approval from ${reviewer}`});
  await expect(reviewComment).toBeVisible();
  await expect(reviewComment.locator('[data-clipboard-text]')).toHaveAttribute('data-clipboard-text', /\/pulls\/\d+#issuecomment-\d+$/);

  await page.waitForLoadState();
  await page.goto(pullUrl);
  await reRequestAndApprove(reviewer, 'Uncounted approval', 'tw-text-text-light', false);

  await logout(page);
  await loginUser(page, officialReviewer);
  await page.goto(pullUrl);
  await reRequestAndApprove(officialReviewer, 'Approved', 'tw-text-yellow', true);
});

test('applies batched code suggestions', async ({page, request}) => {
  const [{owner, repo, index, pullUrl}] = await Promise.all([createReviewDiff(request), login(page)]);
  await apiCreateReview(request, owner, repo, index, {
    comments: [
      {path: reviewFile, body: '```suggestion\nsecond revised\n```\nor\n```suggestion\nsecond alternative\n```', new_position: 2},
      {path: reviewFile, body: '```suggestion\nthird revised\n```', new_position: 3},
      {path: reviewFile, body: '```suggestion\nfourth revised\n```', new_position: 4},
    ],
  });

  await page.goto(`${pullUrl}/files`);
  const addToBatch = page.getByRole('button', {name: 'Add to batch', exact: true});
  await addToBatch.nth(1).click();
  await expect(page.getByText('Unable to commit due to other pending changes affecting this line.').first()).toBeVisible();
  await addToBatch.first().click();
  await addToBatch.click();
  await page.reload();
  await expect(page.getByRole('button', {name: 'Commit suggestions 3', exact: true})).toHaveCount(3);
  await deleteComment(page, page.locator('.comment').filter({hasText: 'third revised'}));
  await page.getByRole('button', {name: 'Commit suggestions 2', exact: true}).first().click();
  await page.getByRole('dialog').getByRole('button', {name: 'Commit suggestion', exact: true}).click();
  await expect(diffRow(page, 2).getByText('second alternative', {exact: true})).toBeVisible();
  await expect(diffRow(page, 4).getByText('fourth revised', {exact: true})).toBeVisible();
});

test('pr diff line selection and links', async ({page, request}) => {
  const [{pullUrl}] = await Promise.all([createReviewDiff(request), login(page)]);
  await page.goto(`${pullUrl}/files`);
  const lastRow = diffRow(page, 4);

  await diffRow(page, 2).getByRole('link').click();
  await lastRow.getByRole('link').click({modifiers: ['Shift']});
  await expect(page).toHaveURL(/#diff-[a-f0-9]{40}R2-R4$/);
  await page.reload();
  await expect(page.locator('tr.diff-range-highlight')).toHaveText([/second/, /third/, /fourth/]);

  const addComment = lastRow.getByRole('button', {name: 'Add line comment', exact: true});
  await addComment.click();
  await page.getByRole('button', {name: 'Add a suggestion', exact: true}).click();
  const comment = page.getByRole('textbox', {name: 'Leave a comment', exact: true});
  await expect(comment).toHaveValue('```suggestion\nsecond\nthird\nfourth\n```');
  await comment.fill('Reviewing these lines together.');
  await page.getByRole('button', {name: 'Add single comment', exact: true}).click();
  await expect(page.getByText('Lines 2 to 4', {exact: true})).toBeVisible();

  const conversations = page.getByRole('button', {name: 'Resolve conversation', exact: true});
  await expect(conversations).toHaveCount(1);
  await addComment.click();
  await expect(comment).toBeVisible();
  await lastRow.getByRole('link').click();
  await addComment.click();
  await expect(comment).toHaveCount(2);
  await comment.last().fill('A second conversation.');
  await page.getByRole('button', {name: 'Add single comment', exact: true}).last().click();
  await expect(conversations).toHaveCount(2);
});

test('comment across both sides of the diff', async ({page, request}) => {
  const reviewer = `rv-reviewer-${randomString(8)}`;
  const [{pullUrl}] = await Promise.all([
    createReviewDiff(request, 'first\ncontext \nremoved\nold tail\n', 'first\nadded\ncontext\nnew first\nnew tail\n'),
    apiCreateUser(request, reviewer),
  ]);
  await loginUser(page, reviewer);
  const line = (name: string) => page.locator(`a.diff-line-link[href$="${name}"]`);
  const addComment = (text: string) => page.locator('.lines-code', {hasText: text}).getByRole('button', {name: 'Add line comment'});
  const draft = page.locator('.diff-comment-draft');
  const cancel = draft.getByRole('button', {name: 'Cancel', exact: true});
  await page.goto(`${pullUrl}/files?style=unified&whitespace=ignore-eol`);
  await line('R2').click();
  await line('L3').click({modifiers: ['Shift']});
  await addComment('removed').click();
  const range = page.getByText('Lines R2 to L3', {exact: true});
  await expect(range).toBeVisible();
  await expect(page.getByRole('button', {name: 'Add a suggestion'})).toHaveCount(0);
  await page.getByRole('textbox', {name: 'Leave a comment', exact: true}).fill('Across both sides');
  await page.getByRole('button', {name: 'Add single comment', exact: true}).click();
  await expect(page.getByRole('paragraph').filter({hasText: 'Across both sides'})).toBeVisible();

  await line('L1').click();
  await line('L2').click({modifiers: ['Shift']});
  await addComment('context').click();
  await draft.getByRole('button', {name: 'Add a suggestion'}).click();
  await expect(draft.getByRole('textbox', {name: 'Leave a comment', exact: true})).toHaveValue('```suggestion\nfirst\nadded\ncontext\n```');
  await cancel.click();
  await addComment('new first').dragTo(addComment('old tail'));
  await expect(draft.getByText('Lines L4 to R4', {exact: true})).toBeVisible();

  await page.goto(`${pullUrl}/files?style=split&whitespace=ignore-eol`);
  await range.hover();
  await expect(page.locator('tr.diff-range-highlight')).toHaveText([/added/, /context/, /removed/]);
  await addComment('context').first().dragTo(addComment('added'));
  await expect(draft.getByText('Lines R2 to L2', {exact: true})).toBeVisible();
  await cancel.click();

  await line('L4').click();
  await line('R4').click({modifiers: ['Shift']});
  await expect(page).toHaveURL(/L4-R4$/);
  await addComment('new first').click();
  await expect(page.getByText('Lines L4 to R4', {exact: true})).toBeVisible();
  await cancel.click();
  await addComment('old tail').click();
  await expect(page).toHaveURL(/L4$/);
  await expect(draft.locator('[name="line"]')).toHaveValue('-4');
});

test('comments follow lines between commits', async ({page, request}) => {
  const [{owner, repo, pullUrl}] = await Promise.all([createReviewDiff(request), login(page)]);
  await apiCreateFiles(request, owner, repo, [{path: reviewFile, content: 'inserted\nfirst\nsecond\nthird changed\nfourth\n'}], {branch: 'feat'});

  await page.goto(`${pullUrl}/commits`);
  await page.getByRole('link', {name: /^[a-f0-9]{10}$/}).last().click();
  await diffRow(page, 2).getByRole('link').click();
  await diffRow(page, 4).getByRole('link').click({modifiers: ['Shift']});
  await diffRow(page, 4).getByRole('button', {name: 'Add line comment', exact: true}).click();
  await page.getByRole('textbox', {name: 'Leave a comment', exact: true}).fill('```suggestion\nrevised\n```');
  await page.getByRole('button', {name: 'Add single comment', exact: true}).click();
  await expect(page.getByText('Unable to apply suggestions when viewing specific commits.', {exact: true})).toBeVisible();
  await expect(page.getByText('Lines 2 to 4', {exact: true})).toBeVisible();

  await page.goto(`${pullUrl}/files`);
  await expect(page.getByText('Lines 3 to 5', {exact: true})).toBeVisible();
  await expect(page.getByText('Outdated suggestions cannot be applied.', {exact: true})).toBeVisible();
});
