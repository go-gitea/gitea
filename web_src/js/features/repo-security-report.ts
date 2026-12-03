import {registerGlobalInitFunc} from '../modules/observer.ts';
import {toggleElem} from '../utils/dom.ts';
import {attachSearchUserBox} from './comp/SearchUserBox.ts';

export function initRepoSecurityReport() {
  registerGlobalInitFunc('initSecurityReportCloseForm', (form: HTMLFormElement) => {
    const state = form.querySelector<HTMLSelectElement>('select[name="state"]')!;
    const duplicateField = form.querySelector<HTMLElement>('[data-duplicate-field]');
    if (!duplicateField) return;
    const sync = () => toggleElem(duplicateField, state.value === 'duplicate');
    state.addEventListener('change', sync);
    sync();
  });
  registerGlobalInitFunc('initSecurityReportGuestSearch', attachSearchUserBox);
}
