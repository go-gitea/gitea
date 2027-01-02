import {env} from 'node:process';
import {test, expect} from '@playwright/test';
import {apiCreateUser, assertClipboardText, clickDropdownItem, login, randomString, testUserPassword} from './utils.ts';

test('create a bot and manage its access token', async ({page, request}) => {
  const botName = `e2e-bot-${randomString(8)}`;
  await login(page);
  await page.goto('/-/admin/users/new');
  await page.getByLabel('Username').fill(botName);
  await clickDropdownItem(page, page.getByRole('combobox').filter({hasText: 'Bot'}), 'Bot');
  await page.getByLabel('Email Address').fill(`${botName}@${env.GITEA_TEST_E2E_DOMAIN}`);
  await page.getByRole('button', {name: 'Create User Account'}).click();
  await page.waitForURL(/\/-\/admin\/users\/\d+$/);

  await page.getByLabel('Token Name').fill('e2e-token');
  await page.getByRole('row', {name: /^user /}).getByRole('radio', {name: 'Read', exact: true}).check();
  await page.getByRole('button', {name: 'Generate Token'}).click();
  const token = (await page.getByRole('code').textContent())!;
  await page.getByRole('button', {name: 'Copy', exact: true}).click();
  await assertClipboardText(page, token);
  const response = await request.get('/api/v1/user', {headers: {Authorization: `token ${token}`}});
  expect(await response.json()).toMatchObject({login: botName, type: 'Bot'});

  await page.getByRole('button', {name: 'Delete'}).click();
  await page.getByRole('button', {name: 'Yes'}).click();
  await expect(page.getByText('The token has been deleted.')).toBeVisible();
});

test('non-admin redirected to admin panel after sign-in sees a navigable forbidden page', async ({page, request}) => {
  const userName = `e2e-nonadmin-${randomString(8)}`;
  await apiCreateUser(request, userName);
  await page.goto('/-/admin');
  await page.waitForURL(/\/user\/login/);
  await page.getByLabel('Username or Email Address').fill(userName);
  await page.getByLabel('Password').fill(testUserPassword);
  const [response] = await Promise.all([
    page.waitForResponse((resp) => new URL(resp.url()).pathname === '/-/admin'),
    page.getByRole('button', {name: 'Sign In', exact: true}).click(),
  ]);
  expect(response.status()).toBe(403);
  await expect(page.locator('.status-page-error-title')).toHaveText('403 Forbidden');
  await expect(page.locator('#navbar')).toBeVisible();
});
