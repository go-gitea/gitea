import {initRichDiffContext} from './rich-diff-context.ts';

function renderedDiff(html: string) {
  const container = document.createElement('div');
  const root = document.createElement('div');
  root.setAttribute('data-expand-label', 'Show unchanged content');
  root.setAttribute('data-no-changes-label', 'No visible changes.');
  root.innerHTML = html;
  container.append(root);
  initRichDiffContext(root);
  return container;
}

test('keeps separate edits, their section headings and one neighboring block; a gap expands in place', () => {
  const root = renderedDiff(`
    <h2>Setup</h2><p id="intro">Background</p><p>Before</p>
    <div class="rich-diff-block rich-diff-block-changed"><p>Use <ins class="rich-diff-added">two</ins> workers.</p></div>
    <p>After</p><p id="gap"><a href="#appendix">Appendix</a></p><p id="more">More</p>
    <h2>Shipping</h2><p id="notes">Background notes</p><p>Before shipping</p>
    <div class="rich-diff-block rich-diff-block-removed"><p>Old step</p></div>
    <div class="rich-diff-block rich-diff-block-added"><p>New step</p></div>
    <table id="appendix"><tbody><tr><td>Unchanged appendix</td></tr></tbody></table>`);
  expect(Array.from(root.querySelectorAll('.tw-hidden'), (el) => el.id)).toEqual(['gap', 'more', 'appendix']);
  const gap = root.querySelector('#gap')!;
  const link = gap.querySelector('a')!;
  const button = gap.previousElementSibling as HTMLButtonElement;
  expect(button.getAttribute('data-tooltip-content')).toBe('Show unchanged content');
  button.click();
  expect(gap.classList.contains('tw-hidden')).toBe(false);
  expect(gap.querySelector('a')).toBe(link);
  expect(link.getAttribute('href')).toBe('#appendix');
  expect(root.contains(button)).toBe(false);
  expect(root.querySelector('#appendix')!.classList.contains('tw-hidden')).toBe(true);
});

test('shows table headers and neighbors around each changed row, even for distant edits', () => {
  const rows = Array.from({length: 12}, (_, i) => `<tr id="r${i}"><td>${i}</td><td>${i === 3 || i === 9 ? '<del class="rich-diff-removed">old</del><ins class="rich-diff-added">new</ins>' : 'same'}</td></tr>`);
  const root = renderedDiff(`<div class="rich-diff-block rich-diff-block-changed"><table>
    <thead><tr><th>Team</th><th>Owner</th></tr></thead><tbody>${rows.join('')}</tbody></table></div>`);
  expect(root.querySelector('thead.tw-hidden')).toBeNull();
  expect(Array.from(root.querySelectorAll('tbody tr[id]:not(.tw-hidden)'), (row) => row.id)).toEqual(['r2', 'r3', 'r4', 'r8', 'r9', 'r10', 'r11']);
  const buttons = root.querySelectorAll<HTMLButtonElement>('tbody button');
  expect(buttons).toHaveLength(2);
  expect(buttons[1].closest('td')!.colSpan).toBe(2);
  buttons[1].click();
  expect(root.querySelectorAll('tr.tw-hidden')).toHaveLength(2);
  expect(root.querySelector('#r3 ins')!.textContent).toBe('new');
});

test('preserves list numbering and shows new and removed blocks in full', () => {
  const root = renderedDiff(`
    <div class="rich-diff-block rich-diff-block-changed"><ol reversed start="8">
      <li>A</li><li>B</li><li value="4">C</li><li class="rich-diff-removed">Old</li>
      <li class="rich-diff-added">New</li><li>D</li><li>E</li></ol></div>
    <div class="rich-diff-block rich-diff-block-added"><ul><li>Entirely new</li><li>Also new</li></ul></div>
    <div class="rich-diff-block rich-diff-block-removed"><p>Entirely removed</p></div>`);
  const list = root.querySelector('ol')!;
  expect(list.querySelector<HTMLLIElement>('.rich-diff-added')!.value).toBe(3);
  expect(list.querySelector('li.tw-hidden')).not.toBeNull();
  for (const button of list.querySelectorAll('button')) button.click();
  expect(Array.from(list.querySelectorAll<HTMLLIElement>('li:not(.rich-diff-removed)'), (li) => li.value)).toEqual([8, 7, 4, 3, 2, 1]);
  expect(root.querySelector('.rich-diff-block-added .tw-hidden, .rich-diff-block-removed .tw-hidden')).toBeNull();
});

test('does not show the next section heading as context for the previous edit', () => {
  const root = renderedDiff('<h2>Current section</h2><div class="rich-diff-block rich-diff-block-added"><p>New</p></div><h2>Appendix</h2><p>Reference</p>');
  expect(Array.from(root.querySelectorAll('h2:not(.tw-hidden)'), (el) => el.textContent)).toEqual(['Current section']);
});

test('notes when nothing changed', () => {
  expect(renderedDiff('<h2>Title</h2><p>Text</p>').textContent).toBe('No visible changes.');
});
