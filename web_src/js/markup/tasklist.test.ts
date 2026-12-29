import {initMarkupTasklist, toggleTasklistCheckbox} from './tasklist.ts';

test('toggleTasklistCheckbox', () => {
  expect(toggleTasklistCheckbox('- [ ] task', 3, true)).toEqual('- [x] task');
  expect(toggleTasklistCheckbox('- [x] task', 3, false)).toEqual('- [ ] task');
  expect(toggleTasklistCheckbox('- [X] task', 3, false)).toEqual('- [ ] task');
  expect(toggleTasklistCheckbox('- [ ] task', 0, true)).toBeNull();
  expect(toggleTasklistCheckbox('- [ ] task', 99, true)).toBeNull();
  expect(toggleTasklistCheckbox('😀 - [ ] task', 8, true)).toEqual('😀 - [x] task');
});

test('initMarkupTasklist', async () => {
  document.body.innerHTML = `
    <div class="markup" data-can-edit="true">
      <input type="checkbox" data-source-position="2">
      <input type="checkbox" data-source-position="10">
    </div>
    <div class="raw-content">- [ ] a\n- [ ] b</div>
    <div class="edit-content-zone" data-update-url="/update" data-context="repo" data-content-version="1"></div>
  `;
  const fetchMock = vi.spyOn(globalThis, 'fetch')
    .mockResolvedValueOnce(Response.json({errorMessage: 'Update failed'}, {status: 400}))
    .mockResolvedValueOnce(Response.json({contentVersion: 2}));
  onTestFinished(() => fetchMock.mockRestore());

  initMarkupTasklist(document.querySelector('.markup')!);
  const [first, second] = document.querySelectorAll('input');
  first.click();
  second.click();
  await expect.poll(() => [first.checked, second.checked]).toEqual([false, false]);
  expect(document.querySelector('.toast-error')!.textContent).toContain('Update failed');

  second.click();
  await expect.poll(() => document.querySelector('.raw-content')!.textContent).toBe('- [ ] a\n- [x] b');
  expect(document.querySelector('.edit-content-zone')!.getAttribute('data-content-version')).toBe('2');
  expect(fetchMock.mock.calls.map(([, init]) => (init!.body as FormData).get('content'))).toEqual(['- [x] a\n- [ ] b', '- [ ] a\n- [x] b']);
});
