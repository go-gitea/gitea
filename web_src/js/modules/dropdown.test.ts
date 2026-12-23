import {createElementFromHTML} from '../utils/dom.ts';
import {hideScopedEmptyDividers, initDropdown} from './dropdown.ts';

test('dropdown-select', () => {
  const select = createElementFromHTML<HTMLSelectElement>(`<select class="ui dropdown">
    <option value="">pick</option>
    <option value="1">1</option>
    <option value="false" selected>false</option>
  </select>`);
  document.body.append(select);
  select.focus();
  const dropdown = initDropdown(select);
  expect(document.activeElement).toBe(dropdown.focusable);
  expect(dropdown.el.matches('.ui.selection.dropdown')).toBe(true);
  expect(dropdown.items().map((item) => item.textContent)).toEqual(['1', 'false']);
  expect(dropdown.text!.textContent).toEqual('false');

  let changes = 0;
  select.addEventListener('change', () => changes++);
  dropdown.el.click();
  dropdown.el.dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowUp'}));
  expect([dropdown.isShown(), dropdown.highlighted!.textContent]).toEqual([true, '1']);
  dropdown.findItem('1')!.click();
  expect([dropdown.isShown(), select.value, dropdown.text!.textContent, changes]).toEqual([false, '1', '1', 1]);
  dropdown.setValue('');
  expect([dropdown.text!.textContent, dropdown.text!.classList.contains('default')]).toEqual(['pick', true]);
});

test('dropdown-multiple-search', () => {
  window.config.i18n = {remove_label_str: 'Remove "%s"'};
  const el = createElementFromHTML<HTMLElement>(`<div class="ui multiple search selection dropdown">
    <input type="hidden" value="a">
    <div class="menu">
      <div class="item" data-value="a">Apple</div>
      <div class="item" data-value="b">Banana</div>
      <div class="item" data-value="c">Cherry</div>
    </div>
  </div>`);
  document.body.append(el);
  const dropdown = initDropdown(el);
  const labelTexts = () => Array.from(el.querySelectorAll(':scope > .ui.label'), (label) => label.textContent.trim());
  expect(labelTexts()).toEqual(['Apple']);

  dropdown.search!.value = 'a';
  dropdown.search!.dispatchEvent(new Event('input'));
  expect(dropdown.items().filter((item) => !item.classList.contains('filtered')).map((item) => item.textContent)).toEqual(['Banana']);
  dropdown.search!.dispatchEvent(new KeyboardEvent('keydown', {key: 'Enter', bubbles: true}));
  expect([dropdown.input!.value, dropdown.search!.value, dropdown.isShown(), labelTexts()]).toEqual(['a,b', '', true, ['Apple', 'Banana']]);

  el.querySelector('.ui.label[data-value="a"] > .delete.icon')!.dispatchEvent(new MouseEvent('click', {bubbles: true}));
  dropdown.search!.dispatchEvent(new KeyboardEvent('keydown', {key: 'Escape', bubbles: true}));
  expect([dropdown.input!.value, labelTexts(), dropdown.isShown()]).toEqual(['b', ['Banana'], false]);

  dropdown.setItems([createElementFromHTML('<div class="item" data-value="d">Date</div>')]);
  dropdown.setItems([createElementFromHTML('<div class="item" data-value="e">Elder</div>')]);
  dropdown.setValue('b,e');
  expect([dropdown.items().map((item) => item.textContent), labelTexts()]).toEqual([['Apple', 'Banana', 'Cherry', 'Elder'], ['Banana', 'Elder']]);
});

test('dropdown-menu-search', () => {
  const el = createElementFromHTML<HTMLElement>(`<div class="ui dropdown"><div class="menu"><input class="search"><div class="item">a</div></div></div>`);
  document.body.append(el);
  const dropdown = initDropdown(el);
  dropdown.el.click();
  dropdown.search!.dispatchEvent(new KeyboardEvent('keydown', {key: 'ArrowDown', bubbles: true}));
  expect([document.activeElement === dropdown.search, dropdown.search!.role, dropdown.search!.getAttribute('aria-activedescendant')]).toEqual([true, 'combobox', dropdown.items()[0].id]);
});

test('hideScopedEmptyDividers-simple', () => {
  const container = createElementFromHTML(`<div>
<div class="divider"></div>
<div class="item">a</div>
<div class="divider"></div>
<div class="divider"></div>
<div class="divider"></div>
<div class="item">b</div>
<div class="divider"></div>
</div>`);
  hideScopedEmptyDividers(container);
  expect(container.innerHTML).toEqual(`
<div class="divider hidden"></div>
<div class="item">a</div>
<div class="divider hidden"></div>
<div class="divider hidden"></div>
<div class="divider"></div>
<div class="item">b</div>
<div class="divider hidden"></div>
`);
});

test('hideScopedEmptyDividers-items-all-filtered', () => {
  const container = createElementFromHTML(`<div>
<div class="any"></div>
<div class="divider"></div>
<div class="item filtered">a</div>
<div class="item filtered">b</div>
<div class="divider"></div>
<div class="any"></div>
</div>`);
  hideScopedEmptyDividers(container);
  expect(container.innerHTML).toEqual(`
<div class="any"></div>
<div class="divider hidden"></div>
<div class="item filtered">a</div>
<div class="item filtered">b</div>
<div class="divider"></div>
<div class="any"></div>
`);
});

test('hideScopedEmptyDividers-hide-last', () => {
  const container = createElementFromHTML(`<div>
<div class="item">a</div>
<div class="divider" data-scope="b"></div>
<div class="item tw-hidden" data-scope="b">b</div>
</div>`);
  hideScopedEmptyDividers(container);
  expect(container.innerHTML).toEqual(`
<div class="item">a</div>
<div class="divider hidden" data-scope="b"></div>
<div class="item tw-hidden" data-scope="b">b</div>
`);
});

test('hideScopedEmptyDividers-scoped-items', () => {
  const container = createElementFromHTML(`<div>
<div class="item" data-scope="">a</div>
<div class="divider" data-scope="b"></div>
<div class="item tw-hidden" data-scope="b">b</div>
<div class="divider" data-scope=""></div>
<div class="item" data-scope="">c</div>
</div>`);
  hideScopedEmptyDividers(container);
  expect(container.innerHTML).toEqual(`
<div class="item" data-scope="">a</div>
<div class="divider hidden" data-scope="b"></div>
<div class="item tw-hidden" data-scope="b">b</div>
<div class="divider hidden" data-scope=""></div>
<div class="item" data-scope="">c</div>
`);
});
