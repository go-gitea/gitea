import {platform} from 'node:process';
import {test, expect, type Page} from '@playwright/test';
import {apiCreateUser, loginUser, randomString, signInWithPassword} from './utils.ts';

const signedIn = /^(?!.*\/user\/(login|webauthn))/; // the target of a finished login varies

async function registerKey(page: Page, nickname: string) {
  await page.goto('/user/settings/security');
  await page.getByRole('textbox', {name: 'Nickname'}).fill(nickname);
  await page.getByRole('button', {name: 'Add Security Key'}).click();
}

// regression: credProtect level 3 hid the credential from the second-factor login
test('security key survives credProtect', async ({page, request, browserName}) => {
  test.skip(browserName !== 'chromium', 'only the CDP authenticator emulates credProtect'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  const username = `e2e-credprotect-${randomString(8)}`;
  await apiCreateUser(request, username);

  const cdp = await page.context().newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  await cdp.send('WebAuthn.addVirtualAuthenticator', {options: {
    protocol: 'ctap2',
    ctap2Version: 'ctap2_1',
    transport: 'usb',
    hasResidentKey: true,
    hasUserVerification: true,
    hasCredBlob: true, // CDP only emulates credProtect together with credBlob
    isUserVerified: true,
  }});

  await loginUser(page, username);
  await registerKey(page, 'e2e-key');
  await expect(page.getByText('e2e-key')).toBeVisible();

  await registerKey(page, 'e2e-key-again');
  await expect(page.locator('#webauthn-error-msg')).toContainText('already registered');

  await signInWithPassword(page, username);
  await expect(page).toHaveURL(signedIn);
});

// regression: requiring a discoverable credential rejected security keys that cannot store one
test('security key without discoverable credentials registers as second factor', async ({page, request, browserName}) => {
  test.skip(browserName !== 'chromium', 'only the CDP authenticator can lack resident key support'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  const username = `e2e-nonresident-${randomString(8)}`;
  await apiCreateUser(request, username);

  const cdp = await page.context().newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  const {authenticatorId} = await cdp.send('WebAuthn.addVirtualAuthenticator', {options: {
    protocol: 'ctap2',
    transport: 'usb',
    hasResidentKey: false,
    hasUserVerification: true,
    isUserVerified: true,
  }});

  await loginUser(page, username);
  await registerKey(page, 'e2e-key');
  await expect(page.getByText('e2e-key')).toBeVisible();

  const {credentials} = await cdp.send('WebAuthn.getCredentials', {authenticatorId});
  expect(credentials).toHaveLength(1);
  expect(credentials[0].isResidentCredential).toBe(false);

  await signInWithPassword(page, username);
  await expect(page).toHaveURL(signedIn);
});

// this authenticator has no credProtect, so it cannot replace the test above
test('security key signs in as second factor and as passkey', async ({page, request, browserName}) => {
  test.skip(browserName === 'webkit' && platform === 'linux', 'linux webkit has no webauthn, playwright only stubs PublicKeyCredential'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  const username = `e2e-passkey-${randomString(8)}`;
  await apiCreateUser(request, username);
  await page.context().credentials.install();

  await loginUser(page, username);
  await registerKey(page, 'e2e-key');
  await expect(page.getByText('e2e-key')).toBeVisible();

  await signInWithPassword(page, username);
  await page.waitForURL(signedIn);

  await page.context().clearCookies();
  await page.goto('/user/login');
  await page.getByText('Sign in with a passkey').click();
  await expect(page).toHaveURL(signedIn);
  expect((await page.context().cookies()).map((cookie) => cookie.name)).toContain('gitea_remember');
});
