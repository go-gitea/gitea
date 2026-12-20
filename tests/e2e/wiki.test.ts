import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateRepo, apiHeaders, apiDeleteRepo, baseUrl, login, randomString} from './utils.ts';

test('missing wiki page opens the new page form with the title prefilled', async ({page, request}) => {
  const repoName = `e2e-wiki-${randomString(8)}`;
  const owner = env.GITEA_TEST_E2E_USER;
  await Promise.all([apiCreateRepo(request, {name: repoName}), login(page)]);
  try {
    const resp = await request.post(`${baseUrl()}/api/v1/repos/${owner}/${repoName}/wiki/new`, {
      headers: apiHeaders(),
      data: {title: 'Home', content_base64: globalThis.btoa('home page')},
    });
    expect(resp.ok()).toBeTruthy();

    await page.goto(`/${owner}/${repoName}/wiki/Missing-Page`);
    await page.waitForURL(/\/wiki\/\?action=_new&title=Missing\+Page$/);
    await expect(page.getByPlaceholder('Page title')).toHaveValue('Missing Page');
  } finally {
    await apiDeleteRepo(request, owner, repoName);
  }
});
