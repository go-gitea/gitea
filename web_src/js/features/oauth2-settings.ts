import {toggleElemClass} from '../utils/dom.ts';

export function initOAuth2SettingsDisableCheckbox() {
  for (const el of document.querySelectorAll<HTMLInputElement>('.disable-setting')) {
    el.addEventListener('change', () => {
      toggleElemClass(el.getAttribute('data-target')!, 'disabled', el.checked);
    });
  }
}
