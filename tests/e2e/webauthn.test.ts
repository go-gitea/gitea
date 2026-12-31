import {platform} from 'node:process';
import {test, expect, type Page} from '@playwright/test';
import {apiCreateUser, loginUser, randomString, signInWithPassword} from './utils.ts';

const signedIn = /^(?!.*\/user\/(login|webauthn))/; // the target of a finished login varies

async function registerKey(page: Page, nickname: string, isPasskey = true) {
  await page.goto('/user/settings/security');
  const submit = page.getByRole('button', {name: isPasskey ? 'Add Passkey' : 'Add Security Key'});
  await page.locator('form').filter({has: submit}).getByRole('textbox', {name: 'Nickname'}).fill(nickname);
  await submit.click();
}

async function signInWithPasskey(page: Page) {
  await page.context().clearCookies();
  await page.goto('/user/login');
  await page.getByRole('button', {name: 'Sign in with a passkey'}).click();
  await expect(page).toHaveURL(signedIn);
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
  await expect(page.getByText('already registered').filter({visible: true})).toBeVisible();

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

  await registerKey(page, 'e2e-key-again');
  await expect(page.getByText('already registered').filter({visible: true})).toBeVisible();

  await signInWithPassword(page, username);
  await page.waitForURL(signedIn);

  await signInWithPasskey(page);
  expect((await page.context().cookies()).map((cookie) => cookie.name)).toContain('gitea_remember');
});

test('touch-only security key signs in as second factor', async ({page, request, browserName}) => {
  test.skip(browserName !== 'chromium', 'only CDP emulates touch-only keys'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  const username = `e2e-touch-only-${randomString(8)}`;
  await apiCreateUser(request, username);

  const cdp = await page.context().newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  await cdp.send('WebAuthn.addVirtualAuthenticator', {options: {protocol: 'u2f', transport: 'usb'}});

  await loginUser(page, username);
  await registerKey(page, 'e2e-key', false);
  await expect(page.getByText('e2e-key')).toBeVisible();

  await signInWithPassword(page, username);
  await expect(page).toHaveURL(signedIn);
});

test('security key that signs in as passkey becomes one', async ({page, request, browserName}) => {
  test.skip(browserName === 'webkit' && platform === 'linux', 'linux webkit has no webauthn, playwright only stubs PublicKeyCredential'); // eslint-disable-line playwright/no-skipped-test -- conditional skip, the reason is in the message

  const username = `e2e-existing-${randomString(8)}`;
  await apiCreateUser(request, username);
  await page.context().credentials.install();
  await page.route('**/webauthn/request_register', async (route) => {
    const response = await route.fetch();
    const options = await response.json();
    options.publicKey.authenticatorSelection.residentKey = 'required';
    await route.fulfill({response, json: options});
  });

  await loginUser(page, username);
  await registerKey(page, 'e2e-key', false);
  await page.getByRole('button', {name: 'Remove'}).click();
  await expect(page.getByRole('dialog')).toContainText('Remove Security Key');

  await signInWithPasskey(page);
  await page.goto('/user/settings/security');
  await page.getByRole('button', {name: 'Remove'}).click();
  await expect(page.getByRole('dialog')).toContainText('Remove Passkey');
});
