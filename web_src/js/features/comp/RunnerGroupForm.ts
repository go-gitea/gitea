import {initDropdown} from '../../modules/dropdown.ts';
import {createElementFromAttrs, queryElems, toggleElem} from '../../utils/dom.ts';
import type {RepoSearchResponse} from './SearchRepoBox.ts';

export function initRunnerGroupForm(form: HTMLFormElement) {
  const [runnerDropdown, repoDropdown] = form.querySelectorAll<HTMLElement>('.ui.dropdown');
  initDropdown(runnerDropdown);
  queryElems<HTMLInputElement>(form, 'input[name=repo_access]', (radio) => {
    radio.addEventListener('change', () => toggleElem(repoDropdown, radio.value === 'selected'));
  });
  initDropdown(repoDropdown, {
    remote: {
      url: (query) => repoDropdown.getAttribute('data-query-url')!.replace('{query}', () => encodeURIComponent(query)),
      items: (data: RepoSearchResponse) => data.data.map(({repository}) => createElementFromAttrs('div', {class: 'item', 'data-value': repository.id}, repository.full_name)),
    },
  });
}
