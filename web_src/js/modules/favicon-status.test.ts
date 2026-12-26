import {buildStatusFaviconSvg, resetActionFavicon, syncActionRunFavicon, syncCommitStatusFavicon} from './favicon-status.ts';

test('buildStatusFaviconSvg uses action status icons', () => {
  const success = buildStatusFaviconSvg('success', 'data:image/svg+xml;base64,PHN2Zy8+');
  expect(success).toContain('viewBox="0 0 640 640"');
  expect(success).toContain('<image href="data:image/svg+xml;base64,PHN2Zy8+"');
  expect(success).toContain('data-actions-status-name="success"');

  const running = buildStatusFaviconSvg('running', '');
  expect(running).toContain('data-actions-status-name="running"');

  const failure = buildStatusFaviconSvg('failure', '');
  expect(failure).toContain('data-actions-status-name="failure"');
});

test('syncActionRunFavicon updates favicon links', async () => {
  const customFavicon = '<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"><rect width="1" height="1" fill="#2563eb"/></svg>';
  const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response(customFavicon, {headers: {'Content-Type': 'image/svg+xml'}}));
  document.head.innerHTML = `
    <link rel="icon" href="/assets/img/favicon.svg" type="image/svg+xml">
    <link rel="alternate icon" href="/assets/img/favicon.png" type="image/png">
  `;
  const links = Array.from(document.querySelectorAll<HTMLLinkElement>('link[rel~="icon"]'));
  await syncActionRunFavicon('running');
  for (const link of links) {
    expect(link.href).toMatch(/^data:image\/svg\+xml,/);
    expect(decodeURIComponent(link.href)).toContain('data-actions-status-name="running"');
    expect(decodeURIComponent(link.href)).toContain('<image href="data:image/png;base64,');
  }
  const img = new Image();
  img.src = /<image href="([^"]+)"/.exec(decodeURIComponent(links[0].href))![1];
  await img.decode();
  const ctx = document.createElement('canvas').getContext('2d')!;
  ctx.drawImage(img, 0, 0);
  expect(Array.from(ctx.getImageData(64, 64, 1, 1).data)).toEqual([37, 99, 235, 255]); // the custom favicon's color
  await syncActionRunFavicon('success');
  expect(fetchSpy).toHaveBeenCalledTimes(1);
  resetActionFavicon();
  expect(links[0].href).toContain('favicon.svg');

  await syncCommitStatusFavicon('pending');
  expect(decodeURIComponent(links[0].href)).toContain('data-actions-status-name="waiting"');
});
