import {queryElemSiblings} from '../utils/dom.ts';

export function initTabSwitcher(tabItemContainer: Element, panelRoot: ParentNode = document) {
  const tabItems = tabItemContainer.querySelectorAll('.item[data-tab]');
  for (const elItem of tabItems) {
    const tabName = elItem.getAttribute('data-tab')!;
    elItem.addEventListener('click', () => {
      const elPanel = panelRoot.querySelector(`.ui.tab[data-tab="${CSS.escape(tabName)}"]`)!;
      queryElemSiblings(elPanel, '.ui.tab', (el) => el.classList.remove('active'));
      for (const item of tabItems) item.classList.toggle('active', item === elItem);
      elPanel.classList.add('active');
    });
  }
}
