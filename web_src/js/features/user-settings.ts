import dayjs from 'dayjs';
import {toggleElem} from '../utils/dom.ts';
import {registerGlobalInitFunc} from '../modules/observer.ts';
import {initDropdown} from '../modules/dropdown.ts';
import type {ManipulateType} from 'dayjs';

export function initAccessTokenExpires(el: HTMLElement) {
  const select = el.querySelector('select')!;
  const dropdown = initDropdown(select);
  const dateInput = el.querySelector<HTMLInputElement>('input[name=expires]')!;
  const preview = el.querySelector('.access-token-expires-preview')!;
  const update = () => {
    const isCustom = select.value === 'custom';
    const isNever = select.value === 'never';
    if (isNever) {
      dateInput.value = '';
    } else if (!isCustom) {
      const [amount, unit] = select.value.split('-');
      const date = dayjs().add(Number(amount), unit as ManipulateType).endOf('day');
      dateInput.value = date.format('YYYY-MM-DD');
      preview.querySelector('relative-time')!.setAttribute('datetime', date.toISOString());
    }
    dateInput.required = isCustom; // the server treats an empty date as "never expires"
    toggleElem(dateInput, isCustom);
    toggleElem(el.querySelector('.help')!, isCustom);
    toggleElem(preview, !isCustom && !isNever);
  };
  if (dateInput.value) dropdown.setValue('custom');
  select.addEventListener('change', update);
  update();
}

export function initUserSettings() {
  registerGlobalInitFunc('initUserSettingsForm', (elForm: HTMLFormElement) => {
    const usernameInput = elForm.querySelector<HTMLInputElement>('input[name=name]')!;
    usernameInput.addEventListener('input', () => {
      const prompt = elForm.querySelector('#name-change-prompt')!;
      const promptRedirect = elForm.querySelector('#name-change-redirect-prompt')!;
      const showPrompt = usernameInput.value.toLowerCase() !== usernameInput.getAttribute('data-name')!.toLowerCase();
      toggleElem(prompt, showPrompt);
      toggleElem(promptRedirect, showPrompt);
    });
  });
  registerGlobalInitFunc('initAccessTokenExpires', initAccessTokenExpires);
}
