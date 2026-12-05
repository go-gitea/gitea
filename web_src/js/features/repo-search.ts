import {registerGlobalInitFunc} from '../modules/observer.ts';
import {addDelegatedEventListener} from '../utils/dom.ts';

export function initRepositorySearch() {
  registerGlobalInitFunc('initRepositorySearch', (form: HTMLFormElement) => {
    for (const popup of form.querySelectorAll('.dropdown-popup')) {
      addDelegatedEventListener(popup, 'change', 'input[type="radio"]', () => form.submit());
    }
    const radios = form.querySelectorAll<HTMLInputElement>('input[type="radio"]');
    form.querySelector('.repo-search-filter-reset')!.addEventListener('click', () => {
      for (const radio of radios) radio.checked = false;
      form.submit();
    });
  });
}
