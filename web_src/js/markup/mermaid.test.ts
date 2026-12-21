import {renderMermaid} from './mermaid.ts';

test('sanitizes labels and blocks forms', async () => {
  const host = document.createElement('div');
  const target = document.createElement('pre');
  host.append(target);
  document.body.append(host);
  const drawn: Element[] = [];
  const observer = new MutationObserver((records) => {
    for (const node of records.flatMap((record) => [...record.addedNodes])) {
      if (node instanceof Element) drawn.push(node, ...node.querySelectorAll('*'));
    }
  });
  observer.observe(document, {subtree: true, childList: true});
  onTestFinished(() => {
    observer.disconnect();
    host.remove();
  });

  const iframe = await renderMermaid(`flowchart LR
    A["<a href='/link' target='_blank' class='link-action' id='label-id' name='label-name' data-fetch-url='/fetch'>label</a>"] --> B["<form><input><button>go</button></form>"]
    click B "https://example.com" "#lt;b data-fetch-url=/fetch#gt;tip"`, target);
  await expect.poll(() => iframe.contentDocument!.querySelector('svg')).toBeTruthy();
  const iframeDoc = iframe.contentDocument!;
  expect(iframeDoc.querySelector('form, input, button, select, textarea')).toBeNull();
  for (const el of iframeDoc.querySelectorAll('[title]')) el.dispatchEvent(new MouseEvent('mouseover', {bubbles: true}));

  const violations: string[] = [];
  iframeDoc.addEventListener('securitypolicyviolation', (e) => { violations.push(e.effectiveDirective) });
  iframeDoc.body.insertAdjacentHTML('beforeend', '<form method="post" action="/submit"><button></button></form>');
  iframeDoc.querySelector('button')!.click();
  await expect.poll(() => violations).toEqual(['form-action']);

  expect(drawn.filter((el) => el.matches('[data-fetch-url], .link-action, [name], #label-id, form, input, textarea'))).toEqual([]);
  expect(drawn.find((el) => el.matches('a[href="/link"]'))!.getAttributeNames().sort()).toEqual(['href', 'rel', 'target']);
});
