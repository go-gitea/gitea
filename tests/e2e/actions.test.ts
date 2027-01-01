import {env} from 'node:process';
import {expect, test} from '@playwright/test';
import {apiCreateFiles, apiCreateRepo, apiHeaders, login, randomString} from './utils.ts';

test('job queue refreshes with filter open', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-queue-${randomString(8)}`;
  await apiCreateRepo(request, {name: repo, autoInit: false});
  await apiCreateFiles(request, owner, repo, [{
    path: '.gitea/workflows/queue.yml',
    content: 'on: workflow_dispatch\njobs:\n  queued:\n    runs-on: no-runner\n    steps:\n      - run: exit 0\n',
  }]);
  const dispatch = async () => {
    const response = await request.post(`/api/v1/repos/${owner}/${repo}/actions/workflows/queue.yml/dispatches`, {headers: apiHeaders(), data: {ref: 'main'}});
    expect(response.ok()).toBe(true);
  };
  await dispatch();

  await page.clock.install();
  await page.goto(`/${owner}/${repo}/actions/job_queue`);
  await page.getByRole('menu').getByText('Status', {exact: true}).click();
  const waitingFilter = page.getByRole('menuitem', {name: 'Waiting'});
  await expect(waitingFilter).toBeVisible();

  await dispatch();
  await page.clock.fastForward(3000);
  await expect(page.getByRole('link', {name: 'queued #2'})).toBeVisible();
  await expect(waitingFilter).toBeVisible();
});

test('workflow graph opens a job and steps expand by click or log permalink', async ({page}) => {
  await page.goto('/devtest/repo-action-view/runs/10');
  await page.locator('.workflow-graph .job-name').getByText('job-100', {exact: true}).click();
  await page.waitForURL('**/devtest/repo-action-view/runs/10/jobs/10000');
  await page.getByText('step 1 (mock fast)', {exact: true}).click();
  await expect(page.getByText('message for: step=1, cursor=23', {exact: true})).toBeVisible();

  await page.goto('/devtest/repo-action-view/runs/10/jobs/1#jobstep-1-23');
  await expect(page.getByRole('link', {name: '23', exact: true})).toBeInViewport();

  // a step permalink, opened in a fresh page load, expands the step and scrolls its header below the sticky job header
  await page.goto('about:blank');
  await page.setViewportSize({width: 1280, height: 300}); // short enough that the step's header is scrolled to the top
  await page.goto('/devtest/repo-action-view/runs/10/jobs/1#jobstep-2');
  await expect(page.getByText(/^message for: step=2,/).first()).toBeVisible();
  const stepSummary = page.locator('#jobstep-2 .job-step-summary');
  await expect(stepSummary).toContainText('step 2');
  await expect(async () => {
    expect(await page.evaluate(() => window.scrollY)).toBeGreaterThan(0);
    const box = (await stepSummary.boundingBox())!;
    const stepOnTop = await page.evaluate(([x, y]) => document.elementFromPoint(x, y)?.closest('#jobstep-2') !== null, [box.x + 10, box.y + 5]);
    expect(stepOnTop).toBe(true);
  }).toPass();
});

test('dispatch with an input, cancel, rerun and view the first attempt', async ({page, request}) => {
  const owner = env.GITEA_TEST_E2E_USER;
  const repo = `e2e-dispatch-${randomString(8)}`;
  await Promise.all([
    (async () => {
      await apiCreateRepo(request, {name: repo, autoInit: false});
      await apiCreateFiles(request, owner, repo, [{
        path: '.gitea/workflows/dispatch.yml',
        content: `run-name: Dispatch \${{ inputs.message }}
on:
  workflow_dispatch:
    inputs:
      message:
        description: Run message
jobs:
  queued:
    runs-on: no-runner
    steps:
      - run: exit 0
`,
      }]);
    })(),
    login(page),
  ]);
  await page.goto(`/${owner}/${repo}/actions?workflow=dispatch.yml`);
  await page.getByRole('button', {name: 'Run Workflow', exact: true}).click();
  const dispatchDialog = page.getByRole('dialog');
  await dispatchDialog.getByLabel('Run message').fill('from UI');
  await dispatchDialog.getByRole('button', {name: 'Run Workflow', exact: true}).click();
  const runLink = page.getByRole('link', {name: 'Dispatch from UI', exact: true});
  await expect(runLink).toBeVisible();
  await page.waitForLoadState();
  await runLink.click();

  const cancelButton = page.getByRole('button', {name: 'Cancel workflow run', exact: true});
  await cancelButton.click();
  await page.getByRole('button', {name: 'Re-run failed jobs', exact: true}).click();
  await expect(page.getByText('Waiting', {exact: true}).filter({visible: true}).first()).toBeVisible();
  await expect(cancelButton).toBeVisible();

  await page.getByRole('menu').getByText('Latest #2', {exact: true}).click();
  await page.getByRole('menuitem', {name: /^Attempt #1\b/}).click();
  await page.waitForURL('**/attempts/1');
  await expect(page.getByText('Canceled', {exact: true}).filter({visible: true}).first()).toBeVisible();
  await expect(page.getByRole('button', {name: /^Re-run\b/})).toBeHidden();
});
