import {createCodeEditor} from '../modules/codeeditor/main.ts';
import {performFetchAction, performFetchActionRequest} from '../modules/fetch-action.ts';
import {toggleElem} from '../utils/dom.ts';
import {basename} from '../utils.ts';

type FileState = {
  content: string | null; // null: not loaded yet
  resolved: boolean;
};

// keep it consistent with the backend "HasConflictMarkers"
const conflictMarkerRegexp = /^(<{7}|>{7})( |\r?$)/m;

export async function initRepoConflictEditor(elRoot: HTMLElement) {
  const fileUrl = elRoot.getAttribute('data-file-url')!;
  const elFileList = elRoot.querySelector('.conflict-file-list')!;
  const elFilePath = elRoot.querySelector('.conflict-file-path')!;
  const elResolveButton = elRoot.querySelector<HTMLButtonElement>('.conflict-resolve-button')!;
  const elCommitButton = elRoot.querySelector<HTMLButtonElement>('.conflict-commit-button')!;
  const elResolvedCount = elRoot.querySelector('.conflict-resolved-count')!;
  const elHints = elRoot.querySelectorAll('.conflict-hint');
  const elTextarea = elRoot.querySelector('textarea')!;

  const elFileItems = new Map<string, HTMLElement>();
  const fileStates = new Map<string, FileState>();
  for (const el of elFileList.querySelectorAll<HTMLElement>('[data-path]')) {
    elFileItems.set(el.getAttribute('data-path')!, el);
    fileStates.set(el.getAttribute('data-path')!, {content: null, resolved: false});
  }

  const editor = await createCodeEditor(elTextarea);
  let currentPath = '';
  let selectSeq = 0;
  let isSettingContent = false;

  function renderState() {
    let resolvedCount = 0;
    for (const [path, state] of fileStates) {
      elFileItems.get(path)!.classList.toggle('active', path === currentPath);
      elFileItems.get(path)!.classList.toggle('resolved', state.resolved);
      if (state.resolved) resolvedCount++;
    }
    elResolvedCount.textContent = String(resolvedCount);
    elCommitButton.disabled = resolvedCount !== fileStates.size;

    const state = fileStates.get(currentPath);
    const hasMarkers = state?.content ? conflictMarkerRegexp.test(state.content) : false;
    const hint = state?.resolved ? 'resolved' : (hasMarkers ? 'markers' : 'clean');
    for (const el of elHints) toggleElem(el, el.getAttribute('data-hint') === hint);
    elResolveButton.disabled = !state || state.resolved || hasMarkers;
  }

  async function selectFile(path: string) {
    const seq = ++selectSeq;
    const state = fileStates.get(path)!;
    if (state.content === null) {
      const resp = await performFetchActionRequest(elFileItems.get(path)!, {method: 'GET', url: `${fileUrl}?path=${encodeURIComponent(path)}`});
      if (!resp || seq !== selectSeq) return; // the error is already shown, or another file is selected meanwhile
      state.content = (await resp.json()).content as string;
    }
    currentPath = path;
    elFilePath.textContent = path;
    isSettingContent = true;
    editor.view.dispatch({changes: {from: 0, to: editor.view.state.doc.length, insert: state.content}, selection: {anchor: 0}});
    isSettingContent = false;
    await editor.updateFilename(basename(path));
    renderState();
  }

  // the code editor syncs its content to the textarea and triggers the "change" event
  elTextarea.addEventListener('change', () => {
    if (isSettingContent) return;
    const state = fileStates.get(currentPath)!;
    state.content = elTextarea.value;
    state.resolved = false;
    renderState();
  });

  elFileList.addEventListener('click', async (e) => {
    const path = (e.target as HTMLElement).closest('[data-path]')?.getAttribute('data-path');
    if (path) await selectFile(path);
  });

  elResolveButton.addEventListener('click', async () => {
    fileStates.get(currentPath)!.resolved = true;
    renderState();
    const nextPath = Array.from(fileStates).find(([_, state]) => !state.resolved)?.[0];
    if (nextPath) await selectFile(nextPath);
  });

  elCommitButton.addEventListener('click', async () => {
    await performFetchAction(elCommitButton, {
      method: 'POST',
      url: elRoot.getAttribute('data-resolve-url')!,
      loadingIndicator: '$this',
      data: {
        head_commit_id: elRoot.getAttribute('data-head-commit-id')!,
        base_commit_id: elRoot.getAttribute('data-base-commit-id')!,
        files: Array.from(fileStates, ([path, state]) => ({path, content: state.content})),
      },
    });
  });

  await selectFile(fileStates.keys().next().value!);
}
