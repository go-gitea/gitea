import dayjs from 'dayjs';
import {initExpiresField} from './ExpiresField.ts';

function setupExpires(expires: string) {
  document.body.innerHTML = `
    <div>
      <input type="hidden" name="expires" value="${expires}">
      <select>
        <option value=""></option>
        <option value="1-month"></option>
        <option value="custom"></option>
      </select>
      <input type="date">
      <span class="expires-preview"><relative-time></relative-time></span>
    </div>`;
  initExpiresField(document.querySelector('div')!);
  const select = document.querySelector('select')!;
  const expiresInput = document.querySelector<HTMLInputElement>('input[name=expires]')!;
  const dateInput = document.querySelector<HTMLInputElement>('input[type=date]')!;
  const change = (el: HTMLInputElement | HTMLSelectElement, value: string) => {
    el.value = value;
    el.dispatchEvent(new Event('change', {bubbles: true}));
  };
  return {select, expiresInput, dateInput, change};
}

test('presets and custom date', () => {
  vi.useFakeTimers({now: new Date(2027, 0, 31, 12)});
  const {select, expiresInput, dateInput, change} = setupExpires('0');
  const endOf = (date: string) => String(dayjs(date).endOf('day').unix());
  expect(select.value).toBe('');

  change(select, '1-month');
  expect(expiresInput.value).toBe(endOf('2027-02-28'));
  expect(document.querySelector('relative-time')!.getAttribute('datetime')).toBe(endOf('2027-02-28'));

  change(select, 'custom');
  expect(dateInput.value).toBe('2027-02-28');
  change(dateInput, '2027-03-04');
  expect(expiresInput.value).toBe(endOf('2027-03-04'));

  change(select, '');
  expect(expiresInput.value).toBe('');
  vi.useRealTimers();
});

test('keeps an existing expiry exact', () => {
  const expires = String(dayjs('2099-01-02T12:34:56').unix());
  const {select, expiresInput, dateInput} = setupExpires(expires);
  expect([select.value, dateInput.value, expiresInput.value]).toEqual(['custom', '2099-01-02', expires]);
});
