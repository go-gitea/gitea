import {initMarkupTasklist, toggleTasklistCheckbox} from './tasklist.ts';
import {POST} from '../modules/fetch.ts';

vi.mock('../modules/fetch.ts', () => ({POST: vi.fn()}));

test('toggleTasklistCheckbox', () => {
  expect(toggleTasklistCheckbox('- [ ] task', 3, true)).toEqual('- [x] task');
  expect(toggleTasklistCheckbox('- [x] task', 3, false)).toEqual('- [ ] task');
  expect(toggleTasklistCheckbox('- [X] task', 3, false)).toEqual('- [ ] task');
  expect(toggleTasklistCheckbox('- [ ] task', 0, true)).toBeNull();
  expect(toggleTasklistCheckbox('- [ ] task', 99, true)).toBeNull();
  expect(toggleTasklistCheckbox('😀 - [ ] task', 8, true)).toEqual('😀 - [x] task');
});

test('initMarkupTasklist updates code suggestion controls', async () => {
  const container = document.createElement('div');
  container.innerHTML = `<div data-can-edit="true"><ul><li class="task-list-item"><input type="checkbox" data-source-position="2"></li></ul></div>
    <div class="raw-content">- [ ] task</div><div class="edit-content-zone"></div><div class="code-suggestion-controls" data-suggestion="1:0"></div>`;
  document.body.append(container);
  onTestFinished(() => container.remove());
  initMarkupTasklist(container.querySelector<HTMLElement>('[data-can-edit]')!);
  const controls = () => Array.from(container.querySelectorAll('.code-suggestion-controls'), (el) => el.getAttribute('data-suggestion'));
  const toggle = (content: string) => {
    vi.mocked(POST).mockResolvedValueOnce(Response.json({content, contentVersion: 1}));
    container.querySelector('input')!.click();
  };
  toggle('<div class="code-suggestion-controls" data-suggestion="1:1"></div>');
  await vi.waitFor(() => expect(controls()).toEqual(['1:1']));
  toggle('<span>outdated</span>');
  await vi.waitFor(() => expect(controls()).toEqual([]));
  expect(container.textContent).not.toContain('null');
});
