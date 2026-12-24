import {registerGlobalEventFunc, registerGlobalInitFunc} from '../modules/observer.ts';
import {performFetchActionRequest} from '../modules/fetch-action.ts';
import {hideElem, toggleElem} from '../utils/dom.ts';
import {getComboMarkdownEditor, initComboMarkdownEditor} from './comp/ComboMarkdownEditor.ts';

export function codeSuggestionInsertion(value: string, start: number, end: number, source: string) {
  let fenceLength = 3;
  for (const [backticks] of source.matchAll(/`+/g)) {
    fenceLength = Math.max(fenceLength, backticks.length + 1);
  }
  const fence = '`'.repeat(fenceLength);
  const prefix = start > 0 && value[start - 1] !== '\n' ? '\n' : '';
  const suffix = end < value.length && value[end] !== '\n' ? '\n' : '';
  const opening = `${prefix}${fence}suggestion\n${source}`;
  return {text: `${opening}\n${fence}${suffix}`, cursor: start + opening.length};
}

function codeSuggestionAnchor(form: HTMLFormElement) {
  // the edit form of a comment uses the lines of its conversation's reply form
  const lineForm = form.closest('.comment-code-cloud')?.querySelector<HTMLFormElement>('.comment-form') ?? form;
  const sourceUrl = lineForm.getAttribute('data-code-suggestion-source-url');
  if (!sourceUrl) return null;
  const input = (name: string) => (lineForm.elements.namedItem(name) as HTMLInputElement).value;
  const startLine = input('start_line');
  const start = Number(startLine);
  if (!(start > 0 || (start === 0 && input('side') === 'proposed'))) return null;
  return {sourceUrl, params: new URLSearchParams({
    path: input('path'),
    start_line: startLine,
    line: input('line'),
    commit_id: input('latest_commit_id'),
  })};
}

export function initCommentEditor(form: HTMLFormElement) {
  const container = form.querySelector<HTMLElement>('.combo-markdown-editor')!;
  const editor = getComboMarkdownEditor(container);
  if (editor) return editor;
  const button = form.querySelector<HTMLButtonElement>('.markdown-button-code-suggestion');
  const anchor = button && codeSuggestionAnchor(form);
  if (!anchor) {
    if (button) hideElem(button.parentElement!);
    return initComboMarkdownEditor(container);
  }
  container.setAttribute('data-preview-url', `${container.getAttribute('data-preview-url')!}?${anchor.params}`);
  return initComboMarkdownEditor(container, {easyMDEToolbarButton: button});
}

async function onInsertCodeSuggestion(button: HTMLButtonElement) {
  const {sourceUrl, params} = codeSuggestionAnchor(button.form!)!;
  const response = await performFetchActionRequest(button, {method: 'GET', url: `${sourceUrl}?${params}`});
  if (!response) return;
  const code = await response.text();
  getComboMarkdownEditor(button.closest('.combo-markdown-editor'))!.replaceSelection((value, start, end) => codeSuggestionInsertion(value, start, end, code));
}

const batch = new Set<string>();

function updateAllCodeSuggestionControls() {
  for (const controls of document.querySelectorAll('.code-suggestion-controls')) updateCodeSuggestionControls(controls);
}

// comments get edited, resolved, replaced and deleted, but the batch must only have suggestions the user can still see
function pruneCodeSuggestionBatch() {
  const removed = Array.from(batch).filter((suggestion) => !document.querySelector(`.code-suggestion-controls[data-suggestion="${CSS.escape(suggestion)}"]`));
  if (!removed.length) return;
  for (const suggestion of removed) batch.delete(suggestion);
  updateAllCodeSuggestionControls();
}

function updateCodeSuggestionControls(controls: Element) {
  const queued = batch.has(controls.getAttribute('data-suggestion')!);
  const [singleActions, batchActions] = controls.children;
  toggleElem(singleActions, !queued);
  toggleElem(batchActions, queued);
  const commitButton = batchActions.querySelector('.show-modal')!;
  commitButton.setAttribute('data-modal-comment_ids', Array.from(batch).join(','));
  commitButton.querySelector('.label')!.textContent = String(batch.size);
}

export function initRepoCodeSuggestion() {
  const batchObserver = new MutationObserver(pruneCodeSuggestionBatch);
  registerGlobalEventFunc('click', 'onInsertCodeSuggestion', onInsertCodeSuggestion);
  registerGlobalInitFunc('initCodeSuggestionControls', updateCodeSuggestionControls);
  registerGlobalEventFunc('click', 'toggleCodeSuggestionBatch', (button) => {
    const suggestion = button.closest('.code-suggestion-controls')!.getAttribute('data-suggestion')!;
    if (!batch.delete(suggestion)) batch.add(suggestion);
    batchObserver.observe(document, {childList: true, subtree: true}); // only needed on pages with a batch
    updateAllCodeSuggestionControls();
  });
}
