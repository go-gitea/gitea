import {registerGlobalEventFunc} from '../modules/observer.ts';
import {performFetchActionRequest} from '../modules/fetch-action.ts';
import {toggleElem} from '../utils/dom.ts';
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

const batchStorageKey = 'gitea:code-suggestion-batch';

function loadCodeSuggestionBatch() {
  return new Set<string>(JSON.parse(sessionStorage.getItem(batchStorageKey) ?? '[]'));
}

function showCodeSuggestionBatch() {
  const batch = loadCodeSuggestionBatch();
  const footers = Array.from(document.querySelectorAll('.code-suggestion-footer[data-suggestion]'));
  const batched = footers.filter((footer) => batch.has(footer.getAttribute('data-suggestion')!));
  const batchedComments = new Set(batched.map((footer) => footer.closest('.comment')));
  for (const footer of footers) {
    const [singleActions, batchActions, overlapReason] = footer.children;
    const isBatched = batched.includes(footer);
    const isCommentBatched = batchedComments.has(footer.closest('.comment'));
    toggleElem(singleActions, !isCommentBatched);
    toggleElem(batchActions, isBatched);
    toggleElem(overlapReason, isCommentBatched && !isBatched);
    const commitButton = batchActions.querySelector('.show-modal')!;
    commitButton.setAttribute('data-modal-comment_ids', batched.map((footer) => footer.getAttribute('data-suggestion')).join(','));
    const count = commitButton.querySelector('.label')!;
    if (count.textContent !== String(batched.length)) count.textContent = String(batched.length); // else the observer never settles
  }
}

export function initRepoCodeSuggestion() {
  const observer = new MutationObserver(showCodeSuggestionBatch);
  const followBatch = () => {
    showCodeSuggestionBatch();
    observer.observe(document, {childList: true, subtree: true});
  };
  if (document.querySelector('#code-suggestion-modal') && loadCodeSuggestionBatch().size) followBatch();
  registerGlobalEventFunc('click', 'onInsertCodeSuggestion', onInsertCodeSuggestion);
  registerGlobalEventFunc('click', 'toggleCodeSuggestionBatch', (button) => {
    const suggestion = button.closest('.code-suggestion-footer')!.getAttribute('data-suggestion')!;
    const batch = loadCodeSuggestionBatch();
    if (!batch.delete(suggestion)) batch.add(suggestion);
    sessionStorage.setItem(batchStorageKey, JSON.stringify(Array.from(batch)));
    followBatch();
  });
}
