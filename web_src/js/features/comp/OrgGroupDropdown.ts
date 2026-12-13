import {fomanticQuery} from '../../modules/fomantic/base.ts';
import {registerGlobalInitFunc} from '../../modules/observer.ts';
import {htmlEscape} from '../../utils/html.ts';

export type OrgGroupSearchResponse = Array<{id: number; full_path: string}>;

// the organization's top level has id 0 and an empty path
export function orgGroupDropdownResults(response: OrgGroupSearchResponse, topLevelLabel: string) {
  return {
    results: response.map((group) => ({
      name: htmlEscape(group.full_path || topLevelLabel),
      value: String(group.id),
    })),
  };
}

export function initOrgGroupDropdown(el: HTMLElement) {
  const topLevelLabel = el.getAttribute('data-top-level-label') ?? '';
  fomanticQuery(el).dropdown({
    fullTextSearch: true,
    // the search box gets refocused after each pick: a search on focus could reopen the menu, and a forced selection on blur could undo the pick
    showOnFocus: false,
    forceSelection: false,
    apiSettings: {
      url: `${el.getAttribute('data-url')!}&q={query}`,
      cache: false,
      rawResponse: true, // the response is a JSON array, which Fomantic would otherwise copy into an object
      onResponse: (response: OrgGroupSearchResponse) => orgGroupDropdownResults(response, topLevelLabel),
    },
  });
}

export function initCompOrgGroupDropdown() {
  registerGlobalInitFunc('initOrgGroupDropdown', initOrgGroupDropdown);
}
