import {syncStatusFavicon} from './favicon-status.ts';

test('syncStatusFavicon', async () => {
  const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(new Response('Not found', {status: 404}));
  document.head.innerHTML = `
    <link rel="icon" href="/assets/img/favicon.svg" type="image/svg+xml">
    <link rel="alternate icon" href="/assets/img/favicon.png" type="image/png">
  `;
  const links = Array.from(document.querySelectorAll<HTMLLinkElement>('link[rel~="icon"]'));
  const defaultHrefs = links.map((link) => link.href);
  await syncStatusFavicon('running');
  expect(links.map((link) => link.href)).toEqual(defaultHrefs);

  fetchSpy.mockResolvedValueOnce(new Response('<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1 1"><rect width="1" height="1" fill="#2563eb"/></svg>'));
  for (const status of ['merge-queue', 'success'] as const) {
    await syncStatusFavicon(status);
    expect(decodeURIComponent(links[0].href)).toContain(`data-actions-status-name="${status}"`);
    expect(links[1].href).toBe(links[0].href);
  }
  expect(fetchSpy).toHaveBeenCalledTimes(2);

  const img = new Image();
  img.src = links[0].href;
  await img.decode();
  const ctx = document.createElement('canvas').getContext('2d')!;
  ctx.drawImage(img, 0, 0);
  const hasOnly = (color: number[], x: number, y: number, width: number, height: number) => ctx.getImageData(x, y, width, height).data.every((value, index) => value === color[index % 4]);
  for (const [x, y] of [[0, 0], [16, 0], [0, 16]]) expect(hasOnly([37, 99, 235, 255], x, y, 16, 16)).toBe(true);
  for (const [x, y, width, height] of [[16, 16, 16, 2], [16, 16, 2, 16], [31, 31, 1, 1]]) expect(hasOnly([0, 0, 0, 0], x, y, width, height)).toBe(true);

  await syncStatusFavicon('');
  expect(links.map((link) => link.href)).toEqual(defaultHrefs);
});
