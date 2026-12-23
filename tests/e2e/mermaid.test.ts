import {env} from 'node:process';
import {expect, test} from '@playwright/test';
import {apiCreateRepo, apiCreateIssue, assertClipboardText, assertNoJsError, randomString} from './utils.ts';

test('mermaid diagram in issue', async ({page, request}) => {
  const repoName = `e2e-mermaid-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  await apiCreateRepo(request, {name: repoName, autoInit: false});
  const source = 'flowchart TD\n  Alpha --> Beta --> Gamma\n  Alpha --> Node1 & Node2 & Node3 & Node4 & Node5 & Node6 & Node7 & Node8';
  const {index} = await apiCreateIssue(request, {owner, repo: repoName, title: 'mermaid test', body: `\`\`\`mermaid\n${source}\n\`\`\`\n`});
  await page.goto(`/${owner}/${repoName}/issues/${index}`);

  const iframe = page.locator('iframe.markup-content-iframe');
  const svg = iframe.contentFrame().locator('svg');
  await expect(iframe).toBeVisible();
  await expect(svg).toContainText(/Alpha[\s\S]*Beta[\s\S]*Gamma/);
  const [iframeBox, svgBox] = await Promise.all([iframe.boundingBox(), svg.boundingBox()]);
  expect(svgBox!.width).toBeCloseTo(iframeBox!.width, 0);
  expect(svgBox!.height).toBeCloseTo(iframeBox!.height, 0);

  await svg.hover();
  await page.locator('.code-copy').click();
  await assertClipboardText(page, source);

  await assertNoJsError(page);
});

test('mermaid sandbox', async ({page, request}) => {
  const repoName = `e2e-mermaid-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  await apiCreateRepo(request, {name: repoName, autoInit: false});
  const body = `<details><summary>more</summary>

\`\`\`mermaid
flowchart LR
  A["label<img src='/assets/img/loading.png'>"] --> B["<form action='/from-form'><button>submit</button></form>"] --> C["<a href='/${owner}'>link</a>"]
\`\`\`

</details>`;
  const {index} = await apiCreateIssue(request, {owner, repo: repoName, title: 'mermaid sandbox', body});
  const responses: string[] = [];
  page.on('response', (resp) => { responses.push(new URL(resp.url()).pathname) });
  await page.goto(`/${owner}/${repoName}/issues/${index}`);
  await page.getByText('more', {exact: true}).click();

  const diagram = page.locator('iframe.markup-content-iframe').contentFrame();
  await expect(diagram.getByRole('link', {name: 'link'})).toBeVisible();
  expect(await diagram.locator('svg').evaluate(() => window.origin)).toBe('null');
  await diagram.getByRole('button', {name: 'submit'}).click();
  await diagram.getByRole('link', {name: 'link'}).click();
  await page.waitForURL(`/${owner}`);
  expect(responses).toContain('/assets/img/loading.png');
  expect(responses).not.toContain('/from-form');
});
