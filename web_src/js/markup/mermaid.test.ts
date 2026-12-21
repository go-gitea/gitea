import {renderMermaid} from './mermaid.ts';

// renders a diagram, and also returns every element mermaid added to the current document while drawing it
async function renderAndCollect(source: string) {
  const target = document.createElement('pre');
  document.body.append(target);

  const drawnElements = new Set<Element>();
  const collect = (mutations: MutationRecord[]) => {
    for (const node of mutations.flatMap((mutation) => [...mutation.addedNodes])) {
      if (!(node instanceof Element)) continue;
      drawnElements.add(node);
      for (const el of node.querySelectorAll('*')) drawnElements.add(el);
    }
  };
  const observer = new MutationObserver(collect);
  observer.observe(document, {subtree: true, childList: true});
  const iframe = await renderMermaid(source, target);
  collect(observer.takeRecords());
  observer.disconnect();

  await vi.waitFor(() => expect(iframe.contentDocument!.querySelector('svg')).toBeTruthy());
  return {iframe, drawnElements: [...drawnElements]};
}

test('mermaid labels carry no hooks for global handlers', async () => {
  const {iframe, drawnElements} = await renderAndCollect(`flowchart LR
    A["<a href='/link' target='_blank' class='link-action' id='label-id' name='label-name' data-fetch-url='/fetch' data-fetch-trigger='load'>label</a>"] --> B["<b data-global-init='initRepoFileView' data-fetch-url='/fetch' data-fetch-trigger='load'>db</b>"]`);
  // mermaid draws the labels in the current document, where the global observer would act on them
  expect(drawnElements.filter((el) => el.matches('[data-fetch-url], [data-global-init], .link-action, [name], #label-id'))).toEqual([]);
  const link = drawnElements.find((el) => el.matches('a[href="/link"]'))!;
  expect(link.getAttributeNames().sort()).toEqual(['href', 'rel', 'target']);
  iframe.closest('.mermaid-block')!.remove();
});

test('mermaid iframe can not submit forms', async () => {
  const {iframe} = await renderAndCollect(`flowchart LR
    A["<form action='/submit?a=b' method='post'><input type='hidden' name='k' value='v'><button type='submit'>details</button></form>"]`);
  const iframeDoc = iframe.contentDocument!;
  expect(iframeDoc.querySelector('form, input, button, select, textarea')).toBeNull();

  // even if a form reaches the same-origin iframe, it must not be submitted
  const violations: string[] = [];
  iframeDoc.addEventListener('securitypolicyviolation', (e) => { violations.push(e.effectiveDirective) });
  const form = iframeDoc.createElement('form');
  form.method = 'post';
  form.action = '/submit';
  iframeDoc.body.append(form);
  try {
    form.submit();
  } catch {} // Firefox also throws when the policy blocks the submission
  await vi.waitFor(() => expect(violations).toEqual(['form-action']));
  iframe.closest('.mermaid-block')!.remove();
});
