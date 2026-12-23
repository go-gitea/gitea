import dayjs from 'dayjs';
import {initAccessTokenExpires} from './user-settings.ts';

function setupExpires(date: string) {
  document.body.innerHTML = `
    <div>
      <select class="ui selection dropdown">
        <option value="never" selected></option>
        <option value="1-week"></option>
        <option value="1-month"></option>
        <option value="custom"></option>
      </select>
      <input type="date" name="expires" value="${date}">
      <span class="access-token-expires-preview"><relative-time></relative-time></span>
      <p class="help"></p>
    </div>`;
  initAccessTokenExpires(document.querySelector('div')!);
  const select = document.querySelector('select')!;
  const input = document.querySelector('input')!;
  const preview = document.querySelector('.access-token-expires-preview')!;
  const previewDate = () => dayjs(preview.querySelector('relative-time')!.getAttribute('datetime')).format('YYYY-MM-DD HH:mm');
  const isVisible = (el: Element) => !el.classList.contains('tw-hidden');
  const state = () => ({value: input.value, required: input.required, input: isVisible(input), preview: isVisible(preview) ? previewDate() : null});
  const pick = (value: string) => {
    select.value = value;
    select.dispatchEvent(new Event('change'));
    return state();
  };
  return {select, state, pick};
}

test('initAccessTokenExpires', () => {
  vi.useFakeTimers({now: new Date(2027, 0, 31, 12)});
  const {select, state, pick} = setupExpires('');
  expect(select.value).toBe('never');
  expect(state()).toEqual({value: '', required: false, input: false, preview: null});
  expect(pick('1-week')).toEqual({value: '2027-02-07', required: false, input: false, preview: '2027-02-07 23:59'});
  expect(pick('1-month')).toEqual({value: '2027-02-28', required: false, input: false, preview: '2027-02-28 23:59'});
  expect(pick('custom')).toEqual({value: '2027-02-28', required: true, input: true, preview: null});
  expect(pick('never')).toEqual({value: '', required: false, input: false, preview: null});

  const existing = setupExpires('2099-01-02');
  expect(existing.select.value).toBe('custom');
  expect(existing.state()).toEqual({value: '2099-01-02', required: true, input: true, preview: null});
  vi.useRealTimers();
});
