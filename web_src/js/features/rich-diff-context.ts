import {svg} from '../svg.ts';
import {createElementFromHTML, hideElem, showElem} from '../utils/dom.ts';
import {html, htmlRaw} from '../utils/html.ts';

const inlineChange = '.rich-diff-added, .rich-diff-removed, .rich-diff-changed';
const bulkyBlock = 'table, ul, ol, pre, blockquote';

function keepListNumbers(list: HTMLOListElement) {
  const items = list.querySelectorAll<HTMLLIElement>(':scope > li:not(.rich-diff-removed)');
  let number = list.hasAttribute('start') ? list.start : (list.reversed ? items.length : 1);
  for (const item of items) {
    if (item.hasAttribute('value')) number = item.value;
    else item.value = number;
    number += list.reversed ? -1 : 1;
  }
}

function foldContext(parent: Element, changed: (element: Element) => boolean, label: string) {
  const children = Array.from(parent.children);
  const edits = children.map(changed);
  const visible = [...edits];
  let sectionHeading = -1;
  for (const [i, child] of children.entries()) {
    const heading = child instanceof HTMLHeadingElement;
    if (heading || (edits[i] && child.firstElementChild instanceof HTMLHeadingElement)) sectionHeading = i;
    if (edits[i]) {
      if (sectionHeading !== -1) visible[sectionHeading] = true;
    } else if (!heading && (edits[i - 1] || edits[i + 1])) {
      visible[i] = !child.matches(bulkyBlock);
    }
  }
  if (visible.every(Boolean)) return;
  if (parent instanceof HTMLOListElement) keepListNumbers(parent);

  for (let start = 0; start < children.length;) {
    if (visible[start]) {
      start++;
      continue;
    }
    let end = start + 1;
    while (end < children.length && !visible[end]) end++;
    const hidden = children.slice(start, end);
    start = end;
    const first = hidden[0];
    if (hidden.length === 1 && !first.matches(bulkyBlock)) continue; // the expander would take as much space
    const button = createElementFromHTML(html`<button type="button" class="rich-diff-expander" data-tooltip-content="${label}">${htmlRaw(svg('octicon-unfold'))}</button>`);
    let marker = button;
    if (first instanceof HTMLTableRowElement) {
      const row = document.createElement('tr');
      const cell = row.insertCell();
      cell.colSpan = Array.from(first.cells).reduce((sum, c) => sum + c.colSpan, 0);
      cell.append(button);
      marker = row;
    } else if (first instanceof HTMLLIElement) {
      marker = document.createElement('li');
      marker.className = 'tw-list-none';
      marker.append(button);
    }
    hideElem(hidden);
    first.before(marker);
    button.addEventListener('click', () => {
      showElem(hidden);
      marker.remove();
    });
  }
}

export function initRichDiffContext(root: HTMLElement) {
  if (!root.querySelector(':scope > .rich-diff-block')) {
    root.replaceWith(createElementFromHTML(html`<div class="tw-p-3">${root.getAttribute('data-no-changes-label')!}</div>`));
    return;
  }
  const label = root.getAttribute('data-expand-label')!;
  const hasEdit = (el: Element) => el.matches(inlineChange) || Boolean(el.querySelector(inlineChange));
  for (const group of root.querySelectorAll('.rich-diff-block-changed :is(tbody, ul, ol)')) {
    if (group.closest('.rich-diff-added, .rich-diff-removed')) continue;
    // A spanning cell must stay aligned with its later rows.
    if (group instanceof HTMLTableSectionElement && group.querySelector('[rowspan]')) continue;
    const header = group.parentElement instanceof HTMLTableElement && group.parentElement.tHead;
    if (!group.querySelector(inlineChange) && !(header && hasEdit(header))) continue;
    foldContext(group, hasEdit, label);
  }
  foldContext(root, (block) => block.classList.contains('rich-diff-block'), label);
}
