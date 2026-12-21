import {test, expect} from '@playwright/test';
import {apiCreateRepo, apiCreateUser, apiUserHeaders, loginUser, randomString} from './utils.ts';

test('repo search autofocus does not scroll the dashboard', async ({page, request}) => {
  const username = `e2e-dashboard-${randomString(8)}`;
  await apiCreateUser(request, username);
  await Promise.all(Array.from({length: 12}, (_, idx) => { // enough feed entries to push the repo list below a mobile viewport
    return apiCreateRepo(request, {name: `repo-${idx}`, autoInit: false, headers: apiUserHeaders(username)});
  }));
  await loginUser(page, username);

  await page.goto('/?page=1');
  const search = page.getByPlaceholder('Search repos…');
  await expect(search).toBeFocused();

  await page.setViewportSize({width: 390, height: 844});
  await page.reload();
  await expect(page.locator('#dashboard-repo-list').getByRole('link', {name: 'repo-0'})).toBeVisible(); // the focus happens before the repos render
  await expect(search).not.toBeInViewport();
  await expect(page.locator('#navbar')).toBeInViewport();
});
