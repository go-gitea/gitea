import {platform} from 'node:process';
import {test, expect, type Page} from '@playwright/test';
import {apiCreateUser, loginUser, randomString, signInWithPassword} from './utils.ts';

const signedIn = /^(?!.*\/user\/(login|webauthn))/; // the target of a finished login varies

async function registerKey(page: Page, button: string, nickname: string) {
  await page.goto('/user/settings/security');
  await page.getByRole('textbox', {name: 'Nickname'}).fill(nickname);
  await page.getByRole('button', {name: button}).click();
}

test.describe('second factor', () => {
  test.skip(({browserName}) => browserName !== 'chromium', 'only CDP emulates these authenticators'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  for (const {name, button, authenticator} of [
    {name: 'credProtect passkey', button: 'Add Passkey', authenticator: {
      protocol: 'ctap2',
      ctap2Version: 'ctap2_1',
      hasResidentKey: true,
      hasUserVerification: true,
      hasCredBlob: true, // CDP only emulates credProtect together with credBlob
      isUserVerified: true,
    }},
    {name: 'touch-only security key', button: 'Add Security Key', authenticator: {protocol: 'u2f'}},
  ] as const) {
    test(name, async ({page, request}) => {
      const username = `e2e-webauthn-${randomString(8)}`;
      await apiCreateUser(request, username);

      const cdp = await page.context().newCDPSession(page);
      await cdp.send('WebAuthn.enable');
      await cdp.send('WebAuthn.addVirtualAuthenticator', {options: {transport: 'usb', ...authenticator}});

      await loginUser(page, username);
      await registerKey(page, button, 'e2e-key');
      await expect(page.getByText('e2e-key')).toBeVisible();

      await signInWithPassword(page, username);
      await expect(page).toHaveURL(signedIn);
    });
  }
});

test('passkey signs in with and without password', async ({page, request, browserName}) => {
  test.skip(browserName === 'webkit' && platform === 'linux', 'linux webkit has no webauthn, playwright only stubs PublicKeyCredential'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  const username = `e2e-passkey-${randomString(8)}`;
  await apiCreateUser(request, username);
  await page.context().credentials.install();

  await loginUser(page, username);
  await registerKey(page, 'Add Passkey', 'e2e-key');
  await expect(page.getByText('e2e-key')).toBeVisible();

  await registerKey(page, 'Add Passkey', 'e2e-key-again');
  await expect(page.getByText('already registered').filter({visible: true})).toBeVisible();

  await signInWithPassword(page, username);
  await page.waitForURL(signedIn);

  await page.context().clearCookies();
  await page.goto('/user/login');
  await page.getByRole('button', {name: 'Sign in with a passkey'}).click();
  await expect(page).toHaveURL(signedIn);
  expect((await page.context().cookies()).map((cookie) => cookie.name)).toContain('gitea_remember');
});
