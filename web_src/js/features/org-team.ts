import {queryElems, toggleElem} from '../utils/dom.ts';
import {registerGlobalInitFunc} from '../modules/observer.ts';

function initOrgTeamSettings(pageContent: HTMLElement) {
  queryElems(pageContent, 'input[name=permission]', (el) => el.addEventListener('change', () => {
    // Change team access mode
    const val = pageContent.querySelector<HTMLInputElement>('input[name=permission]:checked')?.value;
    toggleElem(pageContent.querySelectorAll('.team-units'), val !== 'admin' && val !== 'write');
  }));

  const warning = pageContent.querySelector('.team-repo-access-warning');
  queryElems(pageContent, 'input[name=repo_access]', (el) => el.addEventListener('change', () => {
    const val = pageContent.querySelector<HTMLInputElement>('input[name=repo_access]:checked')!.value;
    toggleElem(pageContent.querySelectorAll('.team-group-scope'), val === 'groups');
    // changing the scope adds or removes repositories of the team, so the owner should know before saving
    if (warning) toggleElem(warning, val !== warning.getAttribute('data-initial-repo-access'));
  }));
}

export function initOrgTeam() {
  registerGlobalInitFunc('initOrgTeamSettings', initOrgTeamSettings);
}
