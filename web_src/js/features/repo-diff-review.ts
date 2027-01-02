import {registerGlobalInitFunc} from '../modules/observer.ts';
import {performFetchActionRequest, performFetchActionTrigger} from '../modules/fetch-action.ts';
import {applyAreYouSure} from '../modules/are-you-sure.ts';
import {addDelegatedEventListener, createElementFromHTML} from '../utils/dom.ts';
import {html} from '../utils/html.ts';
import {getComboMarkdownEditor} from './comp/ComboMarkdownEditor.ts';
import {initCommentEditor} from './repo-code-suggestion.ts';

type DiffRange = {start: HTMLAnchorElement; end: HTMLAnchorElement}; // the links of two line numbers

const lineLink = '.diff-line-link';
const commentButton = '.add-code-comment';
const commentedRange = '.conversation-holder[data-range-start]';

let selection: DiffRange & {anchor: HTMLAnchorElement} | undefined;
let drag: {start: HTMLAnchorElement; end?: HTMLAnchorElement} | undefined;

/** lines of the old side are negative, like in the backend */
export function parseDiffLineHash(hash: string) {
  const match = /^#(diff-[0-9a-f]{40})([LR][1-9]\d*)(?:-([LR][1-9]\d*))?$/.exec(hash);
  if (!match) return null;
  const [, fileId, start, end = start] = match;
  const toLine = (name: string) => Number(name.replace('R', '').replace('L', '-'));
  return {fileId, start: toLine(start), end: toLine(end)};
}

function rowOf(el: Element) {
  return el.closest('tr')!;
}

function lineOf(link: HTMLAnchorElement) {
  return parseDiffLineHash(link.hash)!.start;
}

function sideOf(link: HTMLAnchorElement) {
  return lineOf(link) < 0 ? 'left' : 'right';
}

function linkOnSide(el: Element, side: string) {
  return rowOf(el).querySelector<HTMLAnchorElement>(`.lines-num-${side === 'left' ? 'old' : 'new'} ${lineLink}`)!;
}

function buttonLink(button: Element) {
  return linkOnSide(button, button.getAttribute('data-side')!);
}

function documentOrder(start: HTMLAnchorElement, end: HTMLAnchorElement): DiffRange {
  const isReversed = start.compareDocumentPosition(end) & Node.DOCUMENT_POSITION_PRECEDING;
  return isReversed ? {start: end, end: start} : {start, end};
}

function orderRange(a: HTMLAnchorElement, b: HTMLAnchorElement): DiffRange {
  const {start, end} = documentOrder(a, b);
  // A split replacement pairs rows, but all deletions precede all additions in the patch.
  if (sideOf(start) === 'right' && sideOf(end) === 'left') {
    const last = rowOf(end);
    for (let row: Element | null = rowOf(start); row?.matches('.del-code, .add-comment'); row = row.nextElementSibling) {
      if (row === last) return {start: end, end: start};
    }
  }
  return {start, end};
}

function findDiffLine(table: Element, line: number) {
  const name = `${line < 0 ? 'L' : 'R'}${Math.abs(line)}`;
  return table.querySelector<HTMLAnchorElement>(`${lineLink}[href$="${CSS.escape(name)}"]`);
}

function findDiffLineExpander(table: Element, line: number) {
  const side = line < 0 ? 'left' : 'right';
  const number = Math.abs(line);
  for (const button of table.querySelectorAll<HTMLElement>('.code-expander-button')) {
    const {searchParams} = new URL(button.getAttribute('data-fetch-url')!, window.location.href);
    const last = Number(searchParams.get(`last_${side}`));
    const next = Number(searchParams.get(side));
    if (number <= last || number > next) continue;
    const upButton = button.nextElementSibling as HTMLElement | null;
    return upButton && next - number < number - last ? upButton : button;
  }
  return null;
}

function resolveDiffRange(table: Element, startLine: number, endLine: number) {
  const start = findDiffLine(table, startLine);
  const end = findDiffLine(table, endLine);
  return start && end && orderRange(start, end);
}

function diffRangeHash({start, end}: DiffRange) {
  return start === end ? start.hash : `${start.hash}-${/[LR]\d+$/.exec(end.hash)![0]}`;
}

export function isDiffLineSelected(hash: string) {
  return selection !== undefined && diffRangeHash(selection) === hash;
}

export function setDiffLineSelection(range?: DiffRange, anchor = range?.start) {
  const previous = selection;
  selection = range && {...range, anchor: anchor!};
  for (const link of [previous?.start, range?.start]) {
    if (link) highlightDiffRanges(link.closest('table')!);
  }
}

export async function showDiffLines(table: Element, hash: string) {
  const {start, end} = parseDiffLineHash(hash)!;
  for (const line of [start, end]) {
    while (!findDiffLine(table, line)) {
      const button = findDiffLineExpander(table, line);
      if (!button) return;
      await performFetchActionTrigger(button, 'load');
      if (button.isConnected) return;
    }
  }
  if (hash !== window.location.hash) return;
  const range = resolveDiffRange(table, start, end)!;
  setDiffLineSelection(range);
  window.history.scrollRestoration = 'manual';
  rowOf(range.start).scrollIntoView();
}

function commentRange({start, end}: DiffRange, target: HTMLAnchorElement): DiffRange {
  if (rowOf(start).matches('.same-code')) {
    if (rowOf(start) === rowOf(end)) return {start: target, end: target};
    start = linkOnSide(start, sideOf(end));
  }
  return {start, end};
}

function highlightDiffRanges(table: Element) {
  function paint(range?: DiffRange | null) {
    if (!range || !table.contains(range.start)) return;
    const {start, end} = documentOrder(range.start, range.end);
    const lastRow = rowOf(end);
    for (let row: Element = rowOf(start); ; row = row.nextElementSibling!) {
      if (!row.matches('.tag-code, .add-comment')) row.classList.add('diff-range-highlight');
      if (row === lastRow) return;
    }
  }

  for (const row of table.querySelectorAll('.diff-range-highlight')) row.classList.remove('diff-range-highlight');
  paint(drag?.end ? {start: drag.start, end: drag.end} : selection);
  for (const holder of table.querySelectorAll(`${commentedRange}:is(.diff-comment-draft, :hover, :focus-within)`)) {
    paint(resolveDiffRange(table, Number(holder.getAttribute('data-range-start')), Number(holder.getAttribute('data-range-end'))));
  }
}

function initDiffSelection(table: HTMLTableElement) {
  const isSplit = table.closest('.code-diff-split') !== null;
  const body = table.tBodies[0];
  let suppressClick = false;

  new MutationObserver((mutations) => {
    if (mutations.some(({target}) => target === body || (target as Element).matches('.add-comment-left, .add-comment-right'))) {
      highlightDiffRanges(table);
    }
  }).observe(body, {childList: true, subtree: true});

  function select(range: DiffRange, anchor: HTMLAnchorElement) {
    setDiffLineSelection(range, anchor);
    window.location.hash = diffRangeHash(range);
  }

  async function openDiffComment({start, end}: DiffRange) {
    const row = rowOf(end);
    const side = sideOf(end);
    const commentCell = () => row.nextElementSibling?.querySelector(`.add-comment-${side}`);
    const openEditor = commentCell()?.querySelector(`.diff-comment-draft:has([name="start_line"][value="${CSS.escape(String(lineOf(start)))}"]) .combo-markdown-editor`);
    if (openEditor) return getComboMarkdownEditor(openEditor)!.focus();

    const button = row.querySelector<HTMLElement>(`${commentButton}[data-side="${CSS.escape(side)}"]`)!;
    const response = await performFetchActionRequest(button, {
      method: 'GET',
      url: `${table.getAttribute('data-new-comment-url')!}&start_line=${lineOf(start)}&line=${lineOf(end)}`,
      loadingIndicator: '$this',
    });
    if (!response) return;
    const draft = createElementFromHTML(await response.text());
    if (!commentCell()) {
      row.after(createElementFromHTML(isSplit ?
        html`<tr class="add-comment"><td class="add-comment-left" colspan="4"></td><td class="add-comment-right" colspan="4"></td></tr>` :
        html`<tr class="add-comment"><td class="add-comment-left add-comment-right" colspan="5"></td></tr>`));
    }
    commentCell()!.append(draft);
    const form = draft.querySelector('form')!;
    (await initCommentEditor(form)).focus();
    applyAreYouSure(form);
  }

  addDelegatedEventListener<HTMLAnchorElement, MouseEvent>(table, 'click', lineLink, (link, e) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault();
    const anchor = e.shiftKey && selection && table.contains(selection.anchor) ? selection.anchor : link;
    select(orderRange(anchor, link), anchor);
    window.getSelection()!.removeAllRanges();
  });

  addDelegatedEventListener<HTMLButtonElement, MouseEvent>(table, 'click', commentButton, (button, e) => {
    e.preventDefault();
    if (suppressClick && e.detail) return;
    const target = buttonLink(button);
    let range = {start: target, end: target};
    if (selection && (selection.start === target || rowOf(selection.end) === rowOf(target))) {
      if (selection.end === target || rowOf(target).matches('.same-code')) range = commentRange({start: selection.start, end: target}, target);
      if (range.start === range.end) select(range, target);
    }
    openDiffComment(range);
  });

  function pointerTarget(e: PointerEvent) {
    const cell = document.elementFromPoint(e.clientX, e.clientY)?.closest('td');
    if (!cell || !table.contains(cell)) return;
    const column = isSplit ? `.lines-code-${cell.cellIndex < 4 ? 'old' : 'new'}` : '.lines-code';
    const button = rowOf(cell).querySelector(`${column} ${commentButton}`);
    return button ? buttonLink(button) : undefined;
  }

  addDelegatedEventListener<HTMLButtonElement, PointerEvent>(table, 'pointerdown', commentButton, (button, e) => {
    if (e.button !== 0) return;
    e.preventDefault();
    button.setPointerCapture(e.pointerId);
    suppressClick = false;
    drag = {start: buttonLink(button)};
  });

  table.addEventListener('pointermove', (e) => {
    if (!drag) return;
    const end = pointerTarget(e);
    if (end === drag.end) return;
    drag.end = end;
    highlightDiffRanges(table);
  });

  table.addEventListener('pointerup', (e) => {
    if (!drag) return;
    const {start} = drag;
    const end = pointerTarget(e);
    suppressClick = end !== start;
    if (!end || end === start) return;
    drag = undefined;
    const range = commentRange(orderRange(start, end), end);
    select(range, start);
    openDiffComment(range);
  });

  table.addEventListener('lostpointercapture', () => {
    drag = undefined;
    highlightDiffRanges(table);
  });

  for (const event of ['pointerover', 'pointerout', 'focusin', 'focusout']) {
    addDelegatedEventListener(table, event, commentedRange, () => highlightDiffRanges(table));
  }
}

export function initRepoDiffReview() {
  registerGlobalInitFunc('initDiffSelection', initDiffSelection);
}
