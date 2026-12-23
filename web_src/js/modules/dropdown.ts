import {ExclusiveFetch} from './fetch.ts';
import {trString} from './i18n.ts';
import {svg} from '../svg.ts';
import {
  createElementFromAttrs,
  createElementFromHTML,
  generateElemId,
  isElemVisible,
  onInputDebounce,
  queryElemChildren,
  queryElems,
} from '../utils/dom.ts';

type DropdownOptions = {
  keepOpen?: boolean, // the caller handles the item clicks and hides the menu itself
  onHide?: () => void,
  onMenuUpdated?: () => void,
  remote?: {
    url: string, // "{query}" is replaced with the search text
    items: (data: any, query: string) => Element[],
  },
};

const dropdowns = new WeakMap<HTMLElement, Dropdown>();

function isItemVisible(item: HTMLElement) {
  return !item.classList.contains('filtered') && isElemVisible(item);
}

function itemValue(item: Element): string {
  return item.getAttribute('data-value') ?? item.textContent.trim();
}

function setItemContent(el: Element, item: Element) {
  const text = item.getAttribute('data-text');
  if (text === null) {
    el.innerHTML = item.innerHTML;
  } else {
    el.textContent = text;
  }
}

export class Dropdown {
  static shown: Dropdown | null = null;
  el: HTMLElement;
  menu: HTMLElement;
  input: HTMLInputElement | HTMLSelectElement | null;
  search: HTMLInputElement | null;
  text: HTMLElement | null;
  focusable: HTMLElement;
  multiple: boolean;
  isComboBox: boolean;
  placeholder: string | null;
  autoDirection: boolean;
  autoLeftward: boolean;
  opts: DropdownOptions = {};
  highlighted: HTMLElement | null = null;
  remoteFetch = new ExclusiveFetch();
  remoteLoadDebounced = onInputDebounce(() => this.loadRemoteItems());

  constructor(el: HTMLElement) {
    this.el = el;
    // some "multiple selection" dropdowns don't have a static menu element in HTML, we need to pre-create it to make it have correct aria attributes
    this.menu = el.querySelector(':scope > .menu') ?? createElementFromAttrs('div', {class: 'menu'});
    if (!this.menu.parentElement) el.append(this.menu);
    this.input = el.querySelector(':scope > input[type="hidden"], :scope > select');
    this.text = el.querySelector(':scope > .text');
    // TODO: multiple selection is only partially supported. Check and test them one by one in the future.
    this.multiple = el.classList.contains('multiple');
    const triggerSearch = el.querySelector<HTMLInputElement>(':scope > input.search') ??
      (el.classList.contains('search') ? el.insertBefore(createElementFromAttrs('input', {class: 'search'}), this.text ?? this.menu) : null);
    this.search = triggerSearch ?? this.menu.querySelector(':scope > .search > input, input.search');
    // the search input or the dropdown itself holds the focus, "aria-activedescendant" points to the highlighted item
    this.focusable = triggerSearch ?? el;
    if (!triggerSearch) el.tabIndex = el.classList.contains('disabled') ? -1 : 0;
    this.placeholder = this.text?.classList.contains('default') ? this.text.innerHTML : null;
    this.autoDirection = !el.matches('.upward, .downward'); // special popup-directions, prevent guessing the popup direction
    this.autoLeftward = !this.menu.classList.contains('left');

    // if there is an input, then it's a combobox, otherwise it's a menu
    this.isComboBox = Boolean(el.querySelector('input, select'));
    this.initAria();
    if (this.input) this.setValue(this.input.value);

    el.addEventListener('click', (e) => this.onClick(e));
    el.addEventListener('keydown', (e) => this.onKeyDown(e));
    el.addEventListener('mousedown', (e) => {
      el.classList.remove('keyboard-nav'); // stands in for ":focus-visible", menu items never receive focus
      // keep the focus on the focusable element, clicking the menu or the text around a search input would move it away
      const target = e.target as Element;
      if ((this.menu.contains(target) || this.focusable !== el) && !target.matches('input, textarea, select')) e.preventDefault();
    });
    el.addEventListener('focusout', (e) => {
      // the active element stays when the page loses focus, then the menu stays too
      if (document.activeElement !== e.target && !el.contains(e.relatedTarget as Node | null)) this.hide();
    });
    this.search?.addEventListener('input', () => this.onSearchInput());
  }

  initAria() {
    this.menu.id ||= generateElemId('_aria_dropdown_menu_');
    this.refreshItems();
    // this role could only be changed after its content is ready, otherwise some browsers+readers (like Chrome+AppleVoice) crash
    if (this.isComboBox) this.menu.setAttribute('role', 'listbox');

    const focusable = this.focusable;
    if (!focusable.hasAttribute('role')) focusable.setAttribute('role', this.isComboBox ? 'combobox' : 'menu');
    if (this.isComboBox) focusable.setAttribute('aria-haspopup', 'listbox');
    focusable.setAttribute('aria-controls', this.menu.id);
    focusable.setAttribute('aria-expanded', 'false');
    // as a combobox, the input should not have autocomplete by default
    if (this.search && !this.search.getAttribute('autocomplete')) this.search.setAttribute('autocomplete', 'off');
    if (this.search && this.search !== focusable) { // a search input in the menu is only shown, and focused, while the menu is open
      this.search.setAttribute('role', 'combobox');
      this.search.setAttribute('aria-controls', this.menu.id);
      this.search.setAttribute('aria-expanded', 'true');
    }

    // a selection dropdown's text is its value, other dropdowns are button-like and named by their visible text
    if (this.el.classList.contains('selection') || focusable.matches('[aria-label], [aria-labelledby]')) return;
    const textElem = this.el.querySelector(':scope > .text, :scope > span');
    if (!textElem) return;
    textElem.id ||= generateElemId('_aria_dropdown_text_');
    focusable.setAttribute('aria-labelledby', textElem.id);
  }

  items(): HTMLElement[] {
    return Array.from(this.menu.querySelectorAll<HTMLElement>('.menu > .item'));
  }

  findItem(value: string) {
    return this.items().find((item) => itemValue(item) === value);
  }

  values(): string[] {
    const value = this.input!.value;
    if (!this.multiple) return [value];
    return value ? value.split(',') : [];
  }

  isShown(): boolean {
    return Dropdown.shown === this;
  }

  show() {
    if (this.isShown() || this.el.classList.contains('disabled')) return;
    Dropdown.shown?.hide();
    Dropdown.shown = this;
    this.el.classList.add('active', 'visible');
    this.menu.classList.add('transition', 'visible');
    this.focusable.setAttribute('aria-expanded', 'true');
    this.el._tippy?.hide(); // hide associated tooltip while dropdown is open
    this.el._tippy?.disable();
    (this.search ?? this.focusable).focus();
    if (this.opts.remote) this.loadRemoteItems();
    this.updateDirection();
    this.updateItems();
  }

  hide() {
    if (!this.isShown()) return;
    Dropdown.shown = null;
    if (this.menu.contains(document.activeElement)) this.focusable.focus({preventScroll: true}); // the search input in the menu is about to be hidden
    this.el.classList.remove('active', 'visible', 'keyboard-nav');
    this.menu.classList.remove('visible');
    if (this.autoDirection) this.el.classList.remove('upward');
    if (this.autoLeftward) this.menu.classList.remove('left'); // ".ui.menu .left.menu" would show it
    this.focusable.setAttribute('aria-expanded', 'false');
    this.highlight(null);
    this.el._tippy?.enable();
    // hide all tippy elements of items, in case some items have tooltip popup
    for (const el of this.menu.querySelectorAll('[data-tooltip-content]')) {
      el._tippy?.clearDelayTimeouts();
      el._tippy?.hide();
    }
    this.remoteLoadDebounced.cancel();
    this.remoteFetch.currentController?.abort();
    if (this.search && this.search.value !== this.search.defaultValue) {
      this.search.value = this.search.defaultValue;
      this.updateItems();
    }
    this.opts.onHide?.();
  }

  // detect whether the menu is outside the viewport, and adjust the position
  updateDirection() {
    if (this.autoDirection) {
      this.el.classList.remove('upward');
      const menuRect = this.menu.getBoundingClientRect();
      if (menuRect.bottom > window.innerHeight && this.el.getBoundingClientRect().top > menuRect.height) this.el.classList.add('upward');
    }
    if (this.autoLeftward) {
      this.menu.classList.remove('left');
      if (this.menu.getBoundingClientRect().right > document.documentElement.clientWidth) this.menu.classList.add('left');
    }
  }

  onClick(e: MouseEvent) {
    const target = e.target as Element;
    if (this.menu.contains(target)) {
      const item = target.closest<HTMLElement>('.menu > .item');
      if (item && this.menu.contains(item)) this.onItemClick(item);
    } else if (target.closest('.ui.label > .delete.icon')) {
      const removed = target.closest('.ui.label')!.getAttribute('data-value');
      this.pickValue(this.values().filter((value) => value !== removed).join(','));
    } else if (target.closest('.remove.icon')) {
      this.pickValue('');
    } else if (this.isShown() && this.focusable === this.el) {
      this.hide();
    } else {
      this.show();
    }
  }

  onItemClick(item: HTMLElement) {
    if (item.classList.contains('disabled')) return;
    const value = itemValue(item);
    if (this.input) this.pickValue(this.multiple ? [...this.values(), value].join(',') : value);
    if (!this.multiple) {
      if (!this.opts.keepOpen) this.hide();
    } else if (this.search?.value) {
      this.search.value = '';
      this.onSearchInput();
    }
  }

  onKeyDown(e: KeyboardEvent) {
    if (e.isComposing || (e.target !== this.el && e.target !== this.search)) return;
    const shown = this.isShown();
    if (e.key === 'Escape' && shown) {
      this.hide();
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      this.el.classList.add('keyboard-nav');
      this.show();
      if (shown || !this.highlighted) this.moveHighlight(e.key === 'ArrowDown' ? 1 : -1);
    } else if (e.key === 'Enter' || (e.key === ' ' && e.target === this.el)) {
      if (!shown) {
        this.show();
      } else if (this.highlighted) {
        this.highlighted.click();
      } else if (e.key === ' ') {
        this.hide();
      }
    } else if (e.key === 'Tab') {
      return this.hide();
    } else if (e.key === 'Backspace' && this.multiple && !this.search?.value) {
      return this.pickValue(this.values().slice(0, -1).join(','));
    } else {
      return;
    }
    e.preventDefault();
  }

  onSearchInput() {
    if (!this.isShown()) return this.show();
    if (this.opts.remote) {
      this.highlight(null); // the items are from the previous query until the new ones are loaded
      this.remoteFetch.currentController?.abort();
      this.remoteLoadDebounced();
    } else {
      this.updateItems();
    }
  }

  async loadRemoteItems() {
    const query = this.search?.value.trim() ?? '';
    const resp = this.remoteFetch.request(this.opts.remote!.url.replace('{query}', () => encodeURIComponent(query)));
    resp.onResponseError(() => this.showMessage(window.config.i18n.error_occurred));
    const items = await resp.fetchJson((data) => this.opts.remote!.items(data, query));
    if (items) this.setItems(items);
  }

  // replace the previously loaded items, the items from the HTML stay
  setItems(items: Element[]) {
    queryElems(this.menu, '[data-item-dynamic]', (el) => el.remove());
    for (const item of items) item.setAttribute('data-item-dynamic', '');
    this.menu.append(...items);
    this.refreshItems();
    this.opts.onMenuUpdated?.();
    this.updateItems();
    if (this.isShown()) this.updateDirection();
  }

  // make the items have correct aria attributes, the elements inside the items should not be focusable either, the focus stays on the dropdown primary element
  refreshItems() {
    for (const item of this.items()) {
      item.id ||= generateElemId('_aria_dropdown_item_');
      item.setAttribute('role', this.isComboBox ? 'option' : 'menuitem');
      item.tabIndex = -1;
      for (const el of item.querySelectorAll<HTMLElement>('a, input, button')) el.tabIndex = -1;
    }
  }

  updateItems() {
    const values = this.input ? this.values() : [];
    const query = this.search?.value.trim().toLowerCase() ?? '';
    const items = this.items();
    for (const item of items) {
      const selected = values.includes(itemValue(item));
      if (this.input) item.classList.toggle('active', selected);
      const text = item.getAttribute('data-text') ?? item.textContent;
      const matched = this.opts.remote || text.toLowerCase().includes(query); // remote items are filtered by the server
      item.classList.toggle('filtered', (this.multiple && selected) || !matched);
    }
    if (this.search === this.focusable) this.text?.classList.toggle('filtered', query !== '');
    hideScopedEmptyDividers(this.menu.querySelector('.scrolling.menu') ?? this.menu);
    if (!this.isShown()) return;
    const visibleItems = items.filter(isItemVisible);
    this.showMessage(visibleItems.length || this.remoteFetch.isInFlight() ? '' : window.config.i18n.no_results_found);
    const navigableItems = visibleItems.filter((item) => !item.classList.contains('disabled'));
    this.highlight(navigableItems.find((item) => item.matches('.active, .selected')) ?? (query ? navigableItems[0] : null) ?? null);
  }

  showMessage(message: string) {
    this.menu.querySelector(':scope > .message')?.remove();
    if (message) this.menu.append(createElementFromAttrs('div', {class: 'message'}, message));
  }

  highlight(item: HTMLElement | null) {
    this.highlighted?.classList.remove('selected');
    this.highlighted = item;
    const keyboardOwner = this.search ?? this.el;
    if (!item) return keyboardOwner.removeAttribute('aria-activedescendant');
    item.classList.add('selected');
    keyboardOwner.setAttribute('aria-activedescendant', item.id);
    item.scrollIntoView({block: 'nearest'});
  }

  moveHighlight(delta: number) {
    const items = this.items().filter((item) => isItemVisible(item) && !item.classList.contains('disabled'));
    if (!items.length) return;
    const index = this.highlighted ? items.indexOf(this.highlighted) : -1;
    const next = index === -1 && delta < 0 ? items.length - 1 : index + delta;
    this.highlight(items[Math.min(Math.max(next, 0), items.length - 1)]);
  }

  pickValue(value: string) {
    if (value === this.input!.value) return;
    this.setValue(value);
    this.input!.dispatchEvent(new Event('change', {bubbles: true}));
  }

  setValue(value: string) {
    this.input!.value = value;
    this.updateItems();
    if (this.multiple) return this.renderLabels();
    if (!this.text) return;
    const item = this.findItem(this.input!.value);
    if (item) {
      this.text.classList.remove('default');
      setItemContent(this.text, item);
    } else if (!this.input!.value && this.placeholder !== null) {
      this.text.classList.add('default');
      this.text.innerHTML = this.placeholder;
    } // else keep the rendered text, the item might be loaded remotely later
  }

  // keep the existing labels, their items might have been replaced by remote items
  renderLabels() {
    const labels = new Map(Array.from(queryElemChildren<HTMLElement>(this.el, '.ui.label'), (label) => [label.getAttribute('data-value')!, label]));
    const anchor = (this.search === this.focusable ? this.search : this.text) ?? this.menu;
    for (const value of this.values()) {
      const label = labels.get(value) ?? this.createLabel(value);
      labels.delete(value);
      anchor.before(label);
      // make the label item and its "delete icon" have correct aria attributes
      label.tabIndex = -1;
      const deleteIcon = label.querySelector('.delete.icon');
      deleteIcon?.setAttribute('aria-hidden', 'false');
      deleteIcon?.setAttribute('role', 'button');
      deleteIcon?.setAttribute('aria-label', trString(window.config.i18n.remove_label_str, label.textContent.trim()));
    }
    for (const label of labels.values()) label.remove();
  }

  createLabel(value: string): HTMLElement {
    const label = createElementFromAttrs('a', {class: 'ui label tw-cursor-default', 'data-value': value}, value);
    const item = this.findItem(value);
    if (item) setItemContent(label, item);
    label.append(createElementFromHTML(svg('octicon-x', 16, 'delete icon')));
    return label;
  }
}

document.addEventListener('pointerdown', (e) => {
  if (Dropdown.shown && !Dropdown.shown.el.contains(e.target as Node)) Dropdown.shown.hide();
});

// '<select class="ui dropdown">' becomes '<div class="ui selection dropdown"><select (hidden)></select><div class="menu">...</div></div>',
// an option with empty value is the placeholder
function convertSelect(select: HTMLSelectElement): HTMLElement {
  const options = Array.from(select.options);
  const placeholder = options[0]?.value === '' ? options.shift()!.text : '';
  const el = createElementFromAttrs('div', {class: select.className},
    createElementFromAttrs('div', {class: 'default text'}, placeholder),
    createElementFromHTML(svg('octicon-triangle-down', 14, 'dropdown icon')),
    createElementFromAttrs('div', {class: 'menu'}, ...options.map((option) => createElementFromAttrs('div', {class: 'item', 'data-value': option.value}, option.text))),
  );
  el.classList.add('selection');
  select.replaceWith(el);
  select.removeAttribute('class');
  el.prepend(select);
  return el;
}

export function initDropdown(el: HTMLElement, opts?: DropdownOptions): Dropdown {
  const hadFocus = el === document.activeElement;
  const dropdown = dropdowns.get(el) ?? new Dropdown(el instanceof HTMLSelectElement ? convertSelect(el) : el);
  dropdowns.set(el, dropdown).set(dropdown.el, dropdown);
  Object.assign(dropdown.opts, opts);
  if (hadFocus) dropdown.focusable.focus(); // converting a focused select drops the focus
  return dropdown;
}

// At the moment, "label dropdown items" use scopes, a sample case is:
// * a-label
// * divider
// * scope/1
// * scope/2
// * divider
// * z-label
// when the "scope/*" are filtered out, we'd like to see "a-label" and "z-label" without the divider.
export function hideScopedEmptyDividers(container: Element) {
  const visibleItems: Element[] = [];
  const curScopeVisibleItems: Element[] = [];
  let curScope: string = '', lastVisibleScope: string = '';
  const isDivider = (item: Element) => item.classList.contains('divider');
  const isScopedDivider = (item: Element) => isDivider(item) && item.hasAttribute('data-scope');
  const hideDivider = (item: Element) => item.classList.add('hidden'); // dropdown has its own classes to hide items
  const showDivider = (item: Element) => item.classList.remove('hidden');
  const isHidden = (item: Element) => item.classList.contains('filtered') || item.classList.contains('tw-hidden');
  const handleScopeSwitch = (itemScope: string) => {
    if (curScopeVisibleItems.length === 1 && isScopedDivider(curScopeVisibleItems[0])) {
      hideDivider(curScopeVisibleItems[0]);
    } else if (curScopeVisibleItems.length) {
      if (isScopedDivider(curScopeVisibleItems[0]) && lastVisibleScope === curScope) {
        hideDivider(curScopeVisibleItems[0]);
        curScopeVisibleItems.shift();
      }
      visibleItems.push(...curScopeVisibleItems);
      lastVisibleScope = curScope;
    }
    curScope = itemScope;
    curScopeVisibleItems.length = 0;
  };

  // reset hidden dividers
  queryElems(container, '.divider', showDivider);

  // hide the scope dividers if the scope items are empty
  for (const item of container.children) {
    const itemScope = item.getAttribute('data-scope') || '';
    if (itemScope !== curScope) {
      handleScopeSwitch(itemScope);
    }
    if (!isHidden(item)) {
      curScopeVisibleItems.push(item);
    }
  }
  handleScopeSwitch('');

  // hide all leading and trailing dividers
  while (visibleItems.length) {
    if (!isDivider(visibleItems[0])) break;
    hideDivider(visibleItems[0]);
    visibleItems.shift();
  }
  while (visibleItems.length) {
    if (!isDivider(visibleItems[visibleItems.length - 1])) break;
    hideDivider(visibleItems[visibleItems.length - 1]);
    visibleItems.pop();
  }
  // hide all duplicate dividers, hide current divider if next sibling is still divider
  // no need to update "visibleItems" array since this is the last loop
  for (let i = 0; i < visibleItems.length - 1; i++) {
    if (!visibleItems[i].matches('.divider')) continue;
    if (visibleItems[i + 1].matches('.divider')) hideDivider(visibleItems[i]);
  }
}
