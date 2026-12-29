import {initMarkupTasklist, toggleTasklistCheckbox} from './tasklist.ts';

test('toggleTasklistCheckbox', () => {
  expect(toggleTasklistCheckbox('- [ ] task', 3, true)).toEqual('- [x] task');
  expect(toggleTasklistCheckbox('- [x] task', 3, false)).toEqual('- [ ] task');
  expect(toggleTasklistCheckbox('- [X] task', 3, false)).toEqual('- [ ] task');
  expect(toggleTasklistCheckbox('- [ ] task', 0, true)).toBeNull();
  expect(toggleTasklistCheckbox('- [ ] task', 99, true)).toBeNull();
  expect(toggleTasklistCheckbox('😀 - [ ] task', 8, true)).toEqual('😀 - [x] task');
});

test.each([400, 500])('restore the task list after a failed update (%s)', async (status) => {
  const container = document.createElement('div');
  container.innerHTML = `
    <div class="markup" data-can-edit="true">
      <input type="checkbox" disabled data-source-position="2">
      <input type="checkbox" disabled data-source-position="10">
    </div>
    <div class="raw-content">- [ ] a\n- [ ] b</div>
    <div class="edit-content-zone" data-update-url="/update" data-context="repo" data-content-version="1"></div>
  `;
  document.body.append(container);
  const fetchMock = vi.spyOn(globalThis, 'fetch')
    .mockResolvedValueOnce(Response.json({errorMessage: 'Update failed'}, {status}))
    .mockResolvedValueOnce(Response.json({contentVersion: 2}));
  onTestFinished(() => {
    fetchMock.mockRestore();
    container.remove();
    document.querySelector('.toast-error')?.remove();
  });

  initMarkupTasklist(container.querySelector('.markup')!);
  const [first, second] = container.querySelectorAll('input');
  const raw = container.querySelector('.raw-content')!;
  const edit = container.querySelector('.edit-content-zone')!;
  first.click();
  await expect.poll(() => document.querySelector('.toast-error')?.textContent).toContain('Update failed');
  expect(first.checked).toBe(false);
  expect(raw.textContent).toBe('- [ ] a\n- [ ] b');
  expect(edit.getAttribute('data-content-version')).toBe('1');

  second.click();
  await expect.poll(() => raw.textContent).toBe('- [ ] a\n- [x] b');
  expect(edit.getAttribute('data-content-version')).toBe('2');
});
