import {registerGlobalInitFunc, registerGlobalSelectorFunc} from '../modules/observer.ts';
import {performFetchActionRequest, performFetchActionTrigger} from '../modules/fetch-action.ts';
import {applyAreYouSure} from '../modules/are-you-sure.ts';
import {trString} from '../modules/i18n.ts';
import {addDelegatedEventListener, createElementFromAttrs, createElementFromHTML, showElem} from '../utils/dom.ts';
import {html} from '../utils/html.ts';
import {initCommentEditor} from './repo-code-suggestion.ts';

type DiffLine = `${'L' | 'R'}${number}`;
export type DiffLineHash = {fileHash: string; start: DiffLine; end: DiffLine};
type Endpoint = {row: HTMLTableRowElement; line: DiffLine};
type DiffCommentRange = {start: Endpoint; end: Endpoint};

const lineLink = '.diff-line-link';
const commentButton = '.add-code-comment';
const savedRange = '.conversation-holder[data-range-start]';

let selection: {table: Element; range: DiffCommentRange; anchor: Endpoint} | undefined;
let drag: {start: Endpoint; end?: Endpoint} | undefined;
let hovered: Element | null = null;
let focused: Element | null = null;

export function parseDiffLineHash(hash: string): DiffLineHash | undefined {
  const match = /^#diff-([0-9a-f]{40})([LR][1-9]\d*)(?:-([LR][1-9]\d*))?$/.exec(hash);
  if (!match) return;
  const start = match[2] as DiffLine;
  return {fileHash: match[1], start, end: (match[3] as DiffLine | undefined) ?? start};
}

function toEndpoint(link: HTMLAnchorElement): Endpoint {
  return {row: link.closest('tr')!, line: parseDiffLineHash(link.hash)!.start};
}

function orderRange(start: Endpoint, end: Endpoint): DiffCommentRange {
  if (start.row === end.row ? start.line[0] > end.line[0] :
    start.row.compareDocumentPosition(end.row) & Node.DOCUMENT_POSITION_PRECEDING) {
    return {start: end, end: start};
  }
  return {start, end};
}

function findDiffLine(table: Element, line: DiffLine) {
  return table.querySelector<HTMLAnchorElement>(`${lineLink}[href$="${CSS.escape(line)}"]`);
}

function findDiffLineExpander(table: Element, line: DiffLine) {
  const side = line[0] === 'L' ? 'left' : 'right';
  const number = Number(line.slice(1));
  for (const gap of table.querySelectorAll('.code-expander-buttons')) {
    const buttons = gap.querySelectorAll<HTMLElement>('.code-expander-button');
    if (!buttons.length) continue;
    const {searchParams: params} = new URL(buttons[0].getAttribute('data-fetch-url')!, window.location.href);
    const last = Number(params.get(`last_${side}`));
    const first = Number(params.get(side));
    const isTail = params.get('left_hunk_size') === '0' && params.get('right_hunk_size') === '0';
    if (number <= last || number > first || (number === first && !isTail)) continue;
    return buttons.length === 1 || number - last <= first - number ? buttons[0] : buttons[1];
  }
  return undefined;
}

function resolveDiffRange(table: Element, start: DiffLine, end: DiffLine): DiffCommentRange | undefined {
  const first = findDiffLine(table, start);
  const last = findDiffLine(table, end);
  if (!first || !last) return;
  return orderRange(toEndpoint(first), toEndpoint(last));
}

function diffRangeHash({start, end}: DiffCommentRange) {
  return `#${start.row.closest('.diff-file-box')!.id}${start.line}${start.line === end.line ? '' : `-${end.line}`}`;
}

export function isDiffLineSelected(hash: string) {
  return selection !== undefined && diffRangeHash(selection.range) === hash;
}

export function setDiffLineSelection(range?: DiffCommentRange, anchor = range?.start) {
  const previous = selection?.table;
  selection = range && {table: range.start.row.closest('table')!, range, anchor: anchor!};
  if (previous) highlightDiffRanges(previous);
  if (selection) highlightDiffRanges(selection.table);
}

export async function showDiffLines(table: Element, {start, end}: DiffLineHash, hash: string) {
  for (const line of [start, end]) {
    while (!findDiffLine(table, line)) {
      if (hash !== window.location.hash) return;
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
  range.start.row.scrollIntoView({block: 'start'});
}

function signedDiffLine(number: number): DiffLine {
  return `${number < 0 ? 'L' : 'R'}${Math.abs(number)}`;
}

function sideLine(side: string, line: string): DiffLine {
  return `${side === 'previous' || side === 'left' ? 'L' : 'R'}${Number(line)}`;
}

function canComment({row, line}: Endpoint) {
  const side = line[0] === 'L' ? 'left' : 'right';
  return row.querySelector(`${commentButton}[data-side="${CSS.escape(side)}"]`) !== null;
}

function onSide(endpoint: Endpoint, side: 'old' | 'new') {
  return toEndpoint(endpoint.row.querySelector<HTMLAnchorElement>(`.lines-num-${side} ${lineLink}`)!);
}

function commentRange({start, end}: DiffCommentRange, target: Endpoint) {
  const single = {start: target, end: target};
  if (start.row === end.row && (start.line === end.line || end.row.matches('.same-code'))) return single;
  if (end.row.matches('.same-code') && !canComment(end)) {
    end = onSide(end, end.line[0] === 'L' ? 'new' : 'old');
  }
  if (start.line[0] !== end.line[0]) {
    if (start.row.matches('.same-code')) {
      start = onSide(start, end.line[0] === 'L' ? 'old' : 'new');
    } else if (start.line[0] === 'R') {
      if (!end.row.matches('.same-code')) return single;
      end = onSide(end, 'new');
    }
  }
  return canComment(end) ? {start, end} : single;
}

function diffRangeRows({start, end}: DiffCommentRange): Element[] {
  const rows: Element[] = [];
  for (let row: Element | null = start.row; row; row = row.nextElementSibling) {
    rows.push(row);
    if (row === end.row) break;
  }
  return rows;
}

function draftRange(table: Element, form: HTMLFormElement) {
  const field = (name: string) => (form.elements.namedItem(name) as HTMLInputElement).value;
  const end = sideLine(field('side'), field('line'));
  const start = Number(field('start_line'));
  return resolveDiffRange(table, start ? signedDiffLine(start) : end, end);
}

function highlightDiffRanges(table: Element) {
  function paint(range?: DiffCommentRange) {
    if (!range || !table.contains(range.start.row)) return;
    for (const row of diffRangeRows(range)) {
      if (!row.matches('.tag-code, .add-comment')) row.classList.add('diff-range-highlight');
    }
  }

  for (const row of table.querySelectorAll('.diff-range-highlight')) row.classList.remove('diff-range-highlight');
  paint(drag?.end ? commentRange(orderRange(drag.start, drag.end), drag.end) : selection?.range);
  for (const form of table.querySelectorAll<HTMLFormElement>('.diff-comment-draft form')) {
    if ((form.elements.namedItem('start_line') as HTMLInputElement).value) paint(draftRange(table, form));
  }
  for (const holder of [hovered, focused]) {
    if (!holder || !table.contains(holder)) continue;
    paint(resolveDiffRange(table, signedDiffLine(Number(holder.getAttribute('data-range-start'))),
      signedDiffLine(Number(holder.getAttribute('data-range-end')))));
  }
}

function initDiffSelection(table: HTMLTableElement) {
  const split = table.closest('.code-diff-split') !== null;
  const body = table.tBodies[0];
  let suppressClick = false;

  new MutationObserver((mutations) => {
    if (mutations.some(({target}) => target === body ||
      (target instanceof Element && target.matches('.add-comment-left, .add-comment-right, .diff-comment-lines')))) {
      highlightDiffRanges(table);
    }
  }).observe(body, {childList: true, subtree: true});

  function select(range: DiffCommentRange, anchor: Endpoint) {
    setDiffLineSelection(range, anchor);
    window.location.hash = diffRangeHash(range);
  }

  function buttonEndpoint(button: HTMLElement): Endpoint {
    return {
      row: button.closest('tr')!,
      line: sideLine(button.getAttribute('data-side')!, button.getAttribute('data-idx')!),
    };
  }

  async function openDiffComment({start, end}: DiffCommentRange) {
    const {row, line} = end;
    const side = line[0] === 'L' ? 'left' : 'right';
    const isRange = start.line !== line;
    let commentRow = row.nextElementSibling;
    if (!commentRow?.classList.contains('add-comment')) {
      commentRow = createElementFromAttrs('tr', {class: 'add-comment'});
      commentRow.innerHTML = split ?
        html`<td class="add-comment-left" colspan="4"></td><td class="add-comment-right" colspan="4"></td>` :
        html`<td class="add-comment-left add-comment-right" colspan="5"></td>`;
      row.after(commentRow);
    }

    const cell = commentRow.querySelector(`.add-comment-${side}`)!;
    const existingDraft = cell.querySelector('.diff-comment-draft');
    if (existingDraft) {
      const form = existingDraft.querySelector('form');
      if (!form) return; // still loading
      const range = draftRange(table, form);
      if (range && selection) select(range, range.start); // the draft keeps its lines, so don't show others as selected
      return (await initCommentEditor(form)).focus();
    }
    const draft = createElementFromAttrs('div', {class: 'conversation-holder diff-comment-draft'});
    cell.append(draft);
    const response = await performFetchActionRequest(draft, {
      method: 'GET',
      url: table.getAttribute('data-new-comment-url')!,
      loadingIndicator: '$this',
    });
    if (!response) return draft.remove();
    draft.append(...createElementFromHTML(await response.text()).children);

    const form = draft.querySelector<HTMLFormElement>('form')!;
    const field = (name: string) => form.elements.namedItem(name) as HTMLInputElement;
    field('line').value = line.slice(1);
    field('start_line').value = isRange ? `${start.line[0] === 'L' ? '-' : ''}${start.line.slice(1)}` : '';
    field('side').value = side === 'left' ? 'previous' : 'proposed';
    field('path').value = table.getAttribute('data-path')!;
    if (isRange) {
      const label = form.querySelector('.diff-comment-lines')!;
      showElem(label);
      const sameSide = start.line[0] === line[0];
      label.textContent = trString(label.getAttribute('data-text-lines')!, sameSide ? start.line.slice(1) : start.line, sameSide ? line.slice(1) : line);
    }
    const editor = await initCommentEditor(form);
    applyAreYouSure(form);
    editor.focus();
  }

  addDelegatedEventListener<HTMLAnchorElement, MouseEvent>(table, 'click', lineLink, (link, e) => {
    if (e.metaKey || e.ctrlKey || e.altKey) return;
    e.preventDefault();
    const end = toEndpoint(link);
    const start = e.shiftKey && selection?.table === table ? selection.anchor : end;
    select(orderRange(start, end), start);
    window.getSelection()!.removeAllRanges();
  });

  addDelegatedEventListener<HTMLButtonElement, MouseEvent>(table, 'click', commentButton, (button, e) => {
    e.preventDefault();
    if (suppressClick && e.detail) return;
    const endpoint = buttonEndpoint(button);
    const single = {start: endpoint, end: endpoint};
    const active = selection?.range;
    if (!active || !diffRangeRows(active).includes(endpoint.row)) return openDiffComment(single);

    const isActiveSide = endpoint.row !== active.end.row || endpoint.line === active.end.line || endpoint.row.matches('.same-code');
    const range = isActiveSide ? commentRange(active, endpoint) : single;
    if (range.start.line === range.end.line && (active.start.line !== endpoint.line || active.end.line !== endpoint.line)) {
      select(single, endpoint);
    }
    return openDiffComment(range);
  });

  function pointerTarget(e: PointerEvent): Endpoint | undefined {
    const cell = document.elementFromPoint(e.clientX, e.clientY)?.closest('td');
    if (cell?.parentElement?.parentElement !== body || cell.parentElement.matches('.tag-code, .add-comment')) return;
    const column = split ? (cell.cellIndex < 4 ? '.lines-code-old' : '.lines-code-new') : '.lines-code';
    const button = cell.parentElement.querySelector<HTMLElement>(`${column} ${commentButton}`);
    return button ? buttonEndpoint(button) : undefined;
  }

  table.addEventListener('pointerdown', (e) => {
    if (e.button !== 0) return;
    suppressClick = false;
    const button = (e.target as Element).closest<HTMLElement>(commentButton);
    if (!button) return;
    e.preventDefault();
    button.setPointerCapture(e.pointerId);
    drag = {start: buttonEndpoint(button)};
  });

  table.addEventListener('pointermove', (e) => {
    if (!drag) return;
    const end = pointerTarget(e);
    if (end?.line === drag.end?.line) return;
    drag.end = end;
    highlightDiffRanges(table);
  });

  table.addEventListener('pointerup', (e) => {
    if (!drag) return;
    const {start} = drag;
    const end = pointerTarget(e);
    suppressClick = end?.line !== start.line;
    if (!end || !suppressClick) return;
    drag = undefined;
    const range = commentRange(orderRange(start, end), end);
    select(range, range.start.row === start.row ? range.start : range.end);
    openDiffComment(range);
  });

  table.addEventListener('lostpointercapture', () => {
    drag = undefined;
    highlightDiffRanges(table);
  });

  for (const event of ['pointerover', 'pointerout', 'focusin', 'focusout']) {
    addDelegatedEventListener<HTMLElement, PointerEvent | FocusEvent>(table, event, savedRange, (holder, e) => {
      const related = e.relatedTarget instanceof Element ? e.relatedTarget.closest(savedRange) : null;
      if (related === holder) return;
      const active = event === 'pointerout' || event === 'focusout' ? related : holder;
      if (e instanceof FocusEvent) focused = active;
      else hovered = active;
      highlightDiffRanges(table);
    });
  }
}

export function initRepoDiffReview() {
  registerGlobalSelectorFunc('.diff-review-table td.lines-num > span[rel^="diff-"]', (marker) => {
    if (marker.nextElementSibling?.matches(lineLink)) return;
    const href = `#${marker.getAttribute('rel')!}`;
    marker.parentElement!.classList.add('tw-relative');
    marker.after(createElementFromAttrs('a', {
      class: 'diff-line-link tw-absolute tw-inset-0', href, 'aria-label': parseDiffLineHash(href)!.start,
    }));
  });
  registerGlobalInitFunc('initDiffSelection', initDiffSelection);
}
