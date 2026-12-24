import {registerGlobalEventFunc, registerGlobalInitFunc} from '../modules/observer.ts';
import {performFetchActionRequest} from '../modules/fetch-action.ts';
import {queryElems, toggleElem} from '../utils/dom.ts';
import {getComboMarkdownEditor, initComboMarkdownEditor} from './comp/ComboMarkdownEditor.ts';

export function codeSuggestionInsertion(value: string, start: number, end: number, source: string) {
  const fence = '`'.repeat(Math.max(3, ...Array.from(source.matchAll(/`+/g), ([backticks]) => backticks.length + 1)));
  const prefix = start > 0 && value[start - 1] !== '\n' ? '\n' : '';
  const suffix = end < value.length && value[end] !== '\n' ? '\n' : '';
  const opening = `${prefix}${fence}suggestion\n${source}`;
  return {text: `${opening}\n${fence}${suffix}`, cursor: start + opening.length};
}

function codeSuggestionSourceUrl(form: HTMLFormElement) {
  // the edit form of a comment uses the lines of its conversation's reply form
  return (form.closest('.comment-code-cloud')?.querySelector('.comment-form') ?? form).getAttribute('data-code-suggestion-source-url');
}

export function initCommentEditor(form: HTMLFormElement) {
  const container = form.querySelector<HTMLElement>('.combo-markdown-editor')!;
  const editor = getComboMarkdownEditor(container);
  if (editor) return editor;
  const sourceUrl = codeSuggestionSourceUrl(form);
  if (sourceUrl) {
    container.setAttribute('data-preview-url', container.getAttribute('data-preview-url')! + sourceUrl.slice(sourceUrl.indexOf('?')));
  } else {
    container.querySelector('.markdown-button-code-suggestion')?.parentElement!.remove();
  }
  return initComboMarkdownEditor(container);
}

async function onInsertCodeSuggestion(button: HTMLButtonElement) {
  const response = await performFetchActionRequest(button, {method: 'GET', url: codeSuggestionSourceUrl(button.form!)!});
  if (!response) return;
  const source = await response.text();
  getComboMarkdownEditor(button.closest('.combo-markdown-editor'))!.replaceSelection((value, start, end) => codeSuggestionInsertion(value, start, end, source));
}

const batch = new Set<string>();

function pruneCodeSuggestionBatch() {
  const removed = Array.from(batch).filter((suggestion) => !document.querySelector(`.code-suggestion-controls[data-suggestion="${CSS.escape(suggestion)}"]`));
  if (!removed.length) return;
  for (const suggestion of removed) batch.delete(suggestion);
  queryElems(document, '.code-suggestion-controls', updateCodeSuggestionControls);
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
    batchObserver.observe(document, {childList: true, subtree: true});
    queryElems(document, '.code-suggestion-controls', updateCodeSuggestionControls);
  });
}
