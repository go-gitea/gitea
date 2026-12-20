import {isPostInstallTargetReady} from './install.ts';

afterEach(() => {
  vi.unstubAllGlobals();
});

test('isPostInstallTargetReady same origin', async () => {
  const fetchMock = vi.fn().mockResolvedValueOnce(new Response('', {status: 404})).mockResolvedValueOnce(new Response('', {status: 200}));
  vi.stubGlobal('fetch', fetchMock);
  expect(await isPostInstallTargetReady('/user/login')).toBe(false);
  expect(await isPostInstallTargetReady('/user/login')).toBe(true);
  expect(fetchMock.mock.calls[0][1].mode).toBeUndefined();
});

test('isPostInstallTargetReady other origin', async () => {
  // the HTTP port was changed during installation, the target is on another origin
  const targetUrl = `${window.location.protocol}//${window.location.hostname}:39999/user/login`;
  const fetchMock = vi.fn().mockRejectedValueOnce(new TypeError('Failed to fetch')).mockResolvedValueOnce(new Response(null, {status: 200}));
  vi.stubGlobal('fetch', fetchMock);
  await expect(isPostInstallTargetReady(targetUrl)).rejects.toThrow();
  expect(await isPostInstallTargetReady(targetUrl)).toBe(true);
  expect(fetchMock.mock.calls[1][1].mode).toBe('no-cors');
  expect(fetchMock.mock.calls[1][0]).toBe(targetUrl);
});
