import {createTippy} from '../modules/tippy.ts';
import {toggleElem} from '../utils/dom.ts';
import {initAnchorLinks} from './anchors.ts';

export function initTocPopup(btn: HTMLElement): void {
  const popup = btn.nextElementSibling!;
  const filter = popup.querySelector('input');
  const items = popup.querySelectorAll<HTMLAnchorElement>('.item');
  initAnchorLinks(popup);

  const tippy = createTippy(btn, {
    content: popup,
    theme: 'menu',
    trigger: 'click',
    interactive: true,
    hideOnClick: true,
    placement: 'auto-end',
    limitSizeToViewport: {vertical: true},
    onShow: () => {
      const hash = window.location.hash.toLowerCase(); // Go templates use lowercase percent-encoding, browsers uppercase
      for (const item of items) item.classList.toggle('active', item.hash.toLowerCase() === hash);
    },
    onMount: () => filter?.focus(),
    onHidden: () => {
      if (filter) filter.value = '';
      toggleElem(items, true);
    },
  });
  popup.querySelector('.toc-menu')!.addEventListener('click', () => tippy.hide());
  filter?.addEventListener('input', () => {
    for (const item of items) toggleElem(item, item.textContent.toLowerCase().includes(filter.value.toLowerCase()));
    tippy.popperInstance!.update();
  });
}
