import dayjs from 'dayjs';
import {initDropdown} from '../../modules/dropdown.ts';
import {toggleElem} from '../../utils/dom.ts';
import type {ManipulateType} from 'dayjs';

export function initExpiresField(el: HTMLElement) {
  const select = el.querySelector('select')!;
  const dropdown = initDropdown(select);
  const dateInput = el.querySelector<HTMLInputElement>('input[name=expires]')!;
  const preview = el.querySelector('.expires-field-preview')!;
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
