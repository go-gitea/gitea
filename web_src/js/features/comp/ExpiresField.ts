import dayjs from 'dayjs';
import {toggleElem} from '../../utils/dom.ts';
import type {ManipulateType} from 'dayjs';

export function initExpiresField(el: HTMLElement) {
  const select = el.querySelector('select')!;
  const expiresInput = el.querySelector<HTMLInputElement>('input[name=expires]')!;
  const dateInput = el.querySelector<HTMLInputElement>('input[type=date]')!;
  const preview = el.querySelector('.expires-preview')!;

  const render = () => {
    const isCustom = select.value === 'custom';
    dateInput.required = isCustom;
    toggleElem(dateInput, isCustom);
    toggleElem(preview, Boolean(select.value) && !isCustom);
    preview.querySelector('relative-time')!.setAttribute('datetime', expiresInput.value);
  };

  dateInput.min = dayjs().format('YYYY-MM-DD');
  if (Number(expiresInput.value)) {
    select.value = 'custom';
    dateInput.value = dayjs.unix(Number(expiresInput.value)).format('YYYY-MM-DD');
  }
  render();

  el.addEventListener('change', () => {
    if (select.value !== 'custom') {
      const [amount, unit] = select.value.split('-');
      dateInput.value = amount ? dayjs().add(Number(amount), unit as ManipulateType).format('YYYY-MM-DD') : '';
    }
    expiresInput.value = dateInput.value ? String(dayjs(dateInput.value).endOf('day').unix()) : '';
    render();
  });
}
