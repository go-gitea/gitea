import {extractSelectedMarkdown, tryQuoteSelectedReply} from './repo-issue-edit.ts';

test('extractSelectedMarkdown leaves code suggestions to the raw content', () => {
  const container = document.createElement('div');
  container.innerHTML = '<p>text</p><div class="code-suggestion">Suggested change</div>';
  document.body.append(container);
  const selection = window.getSelection()!;
  onTestFinished(() => {
    selection.removeAllRanges();
    container.remove();
  });
  selection.setBaseAndExtent(container.querySelector('p')!, 0, container.querySelector('.code-suggestion')!, 0);
  expect(extractSelectedMarkdown(container)).toBe('text\n');
  selection.selectAllChildren(container);
  expect(extractSelectedMarkdown(container)).toBe('');
});

test('tryQuoteSelectedReply', () => {
  const container = document.createElement('div');
  container.innerHTML = `
    <div class="comment-container">
      <button data-shortcut-handler="quoteSelectedReply">Quote reply</button>
      <div class="render-content markup">Comment text</div>
      <div class="raw-content">Raw text</div>
    </div>
  `;
  document.body.append(container);
  const selection = window.getSelection()!;
  onTestFinished(() => {
    selection.removeAllRanges();
    container.remove();
  });
  const button = container.querySelector('button')!;
  const onClick = vi.fn();
  button.addEventListener('click', onClick);

  selection.removeAllRanges();
  expect(tryQuoteSelectedReply()).toBe(false);

  selection.selectAllChildren(container.querySelector('.raw-content')!);
  expect(tryQuoteSelectedReply()).toBe(false);

  const range = document.createRange();
  range.selectNodeContents(container.querySelector('.render-content')!.firstChild!);
  selection.removeAllRanges();
  selection.addRange(range);
  selection.collapseToStart();
  expect(tryQuoteSelectedReply()).toBe(false);
  expect(onClick).not.toHaveBeenCalled();

  selection.removeAllRanges();
  selection.addRange(range);
  expect(tryQuoteSelectedReply()).toBe(true);
  expect(onClick).toHaveBeenCalledTimes(1);

  button.remove();
  expect(tryQuoteSelectedReply()).toBe(false);
});
