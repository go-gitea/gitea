import {fomanticQuery} from '../../modules/fomantic/base.ts';
import {queryElems, toggleElem} from '../../utils/dom.ts';
import type {RepoSearchResponse} from './SearchRepoBox.ts';

export function initRunnerGroupForm(form: HTMLFormElement) {
  const [runnerDropdown, repoDropdown] = form.querySelectorAll<HTMLElement>('.ui.dropdown');
  fomanticQuery(runnerDropdown).dropdown({preserveHTML: false});
  queryElems<HTMLInputElement>(form, 'input[name=repo_access]', (radio) => {
    radio.addEventListener('change', () => toggleElem(repoDropdown, radio.value === 'selected'));
  });
  fomanticQuery(repoDropdown).dropdown({
    preserveHTML: false,
    apiSettings: {
      url: repoDropdown.getAttribute('data-query-url')!,
      throttle: 500,
      onResponse: (res: RepoSearchResponse) => ({success: true, results: res.data.map((item) => ({value: String(item.repository.id), name: item.repository.full_name}))}),
    },
  });
}
